package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/adrianliechti/wingman-agent/internal/sandboxpolicy"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook/external"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/elicitation"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/fs"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/schedule"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/subagent"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/adrianliechti/wingman-agent/pkg/worktree"
)

type sessionLock struct {
	token chan struct{}
	refs  int // Holder and waiters; protected by Agent.mu.
}

// Recovery, saving and deletion serialize per session. The channel allows a
// caller to cancel its wait; the map entry lives only while callers use it.
func (a *Agent) lockSession(ctx context.Context, id string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	lock := a.sessionLocks[id]
	if lock == nil {
		lock = &sessionLock{token: make(chan struct{}, 1)}
		if a.sessionLocks == nil {
			a.sessionLocks = make(map[string]*sessionLock)
		}
		a.sessionLocks[id] = lock
	}
	lock.refs++
	a.mu.Unlock()
	release := func() {
		a.mu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(a.sessionLocks, id)
		}
		a.mu.Unlock()
	}
	select {
	case lock.token <- struct{}{}:
		unlock := func() {
			<-lock.token
			release()
		}
		if err := ctx.Err(); err != nil {
			unlock()
			return nil, err
		}
		return unlock, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}

// sessionResources owns the tools' dependencies. Its zero value is safe to
// close, so incomplete construction follows the same cleanup path.
type sessionResources struct {
	hooks       *external.Async
	tasks       *task.Registry
	execManager *shell.ExecManager
	fsys        vfs.System
	tempDir     string
}

var _ io.Closer = (*sessionResources)(nil)

// open allocates the resources shared by the foreground agent and its children.
// Close also handles partial initialization.
func (r *sessionResources) open(fsys vfs.System, artifactDir string) error {
	privateTemp, err := vfs.MkdirTemp(fsys, "", "wingman-session-")
	if err != nil {
		return fmt.Errorf("create private session temp: %w", err)
	}
	// Use the sandbox's spelling everywhere (macOS /var is /private/var; Windows junctions/short names).
	privateTemp = sandboxpolicy.CanonicalIn(fsys, privateTemp)
	r.fsys = fsys
	r.tempDir = privateTemp
	r.tasks, err = task.NewFileRegistryIn(fsys, filepath.Join(artifactDir, "tasks.json"))
	if err != nil {
		return fmt.Errorf("restore background tasks: %w", err)
	}
	r.execManager = shell.NewExecManager(func(e shell.ExecExit) {
		r.tasks.Publish(execExitEvent(e))
	})
	r.execManager.OnOutput(func(e shell.ExecOutput) {
		r.tasks.Publish(execOutputEvent(e))
	})
	return nil
}

func (r *sessionResources) Close() error {
	r.hooks.Close()
	// Children share execution sessions, so cancel them before closing exec.
	r.tasks.Close()
	if r.execManager != nil {
		r.execManager.CloseAndWait()
	}
	if r.tempDir != "" {
		if err := vfs.RemoveAll(r.fsys, r.tempDir); err != nil {
			return fmt.Errorf("remove session temporary files: %w", err)
		}
	}
	return nil
}

func (a *Agent) buildSession(id string) (*sessionState, error) {
	if a.cfg.Interpreter != nil && !vfs.SameSystem(a.workspace.System(), a.cfg.System()) {
		return nil, errors.New("shell interpreter and workspace must use the same filesystem")
	}
	journal, err := a.store.OpenJournal(id)
	if err != nil {
		return nil, err
	}
	s := &sessionState{
		id:      id,
		parent:  a,
		harness: &harness.Agent{Config: a.cfg.Clone(), Recorder: journal},
	}
	s.harness.Resources = &s.resources
	s.configureHarness()
	// Restoring subagent tools derives child configs immediately, so hooks
	// must be complete before constructing the catalog.
	s.configureHooks()
	if err := s.configureTools(); err != nil {
		return nil, errors.Join(err, s.resources.Close())
	}
	return s, nil
}

// configureHarness binds the session's live host policy before tools capture it.
func (s *sessionState) configureHarness() {
	a, sessionCfg := s.parent, s.harness.Config
	s.harness.CacheKey = s.id
	sessionCfg.Tools = s.sessionTools
	sessionCfg.PinTools = true
	sessionCfg.FilterTools = s.filterTools
	s.harness.PrepareTurn = s.prepareTurn
	sessionCfg.Instructions = s.baseInstructions
	sessionCfg.ContextInstructions = s.contextInstructions
	sessionCfg.ContextSections = s.contextSections
	sessionCfg.PermissionMode = s.permissionMode
	if policy := reviewExtraPolicy(a.workspace.System()); policy != "" {
		sessionCfg.ReviewExtraPolicy = policy
	}
	sessionCfg.Model = func() string {
		option, _ := a.roleModel(s, "")
		return option.ID
	}
	sessionCfg.Effort = func() string {
		return a.effortFor(s)
	}
	sessionCfg.RoleModel = func(role string) (harness.ModelOption, bool) {
		return a.roleModel(s, role)
	}
}

// configureTools fills the session's resources before publishing its tools.
// buildSession closes the resource owner if setup fails.
func (s *sessionState) configureTools() error {
	a, sessionCfg := s.parent, s.harness.Config
	ws, elicit := a.workspace, a.prompts
	if !a.cfg.DisableShell && !a.cfg.DisableSandbox && a.cfg.Interpreter == nil {
		if err := shell.CheckSandbox(ws.RootPath); err != nil {
			return fmt.Errorf("sandbox unavailable (WINGMAN_SANDBOX=off explicitly disables isolation): %w", err)
		}
	}

	artifactDir, err := a.store.ArtifactDir(s.id)
	if err != nil {
		return err
	}
	fsys := ws.System()
	if err := s.resources.open(fsys, artifactDir); err != nil {
		return err
	}
	s.freshness = fs.NewFreshness(ws.Root)
	s.git.start(fsys, ws.RootPath)
	s.schedules = schedule.NewFileStoreIn(fsys, filepath.Join(artifactDir, "schedules"))

	privateTemp := s.resources.tempDir
	writable := append([]string{ws.MemoryPath}, linkedGitRoots(fsys, ws.RootPath)...)
	shellOpts := a.cfg.shellOptions(privateTemp, writable)
	if ws.MemoryPath != "" {
		s.fileWriteRoots = append(s.fileWriteRoots, ws.MemoryPath)
	}
	s.fileWriteRoots = append(s.fileWriteRoots, privateTemp)
	s.scriptOptions = &schedule.Options{WorkDir: ws.RootPath, Disabled: a.cfg.DisableShell, Elicitation: elicit, Shell: shellOpts}

	tools := fs.Tools(ws.Root, &fs.Options{
		AllowedReadRoots:  s.fileReadRoots,
		AllowedWriteRoots: s.fileWriteRoots,
		Freshness:         s.freshness,
	})
	if !a.cfg.DisableShell {
		execTools := func(opts *shell.Options) []tool.Tool {
			tools := shell.ExecTools(s.resources.execManager, ws.RootPath, elicit, opts)
			return s.git.wrap(fs.WrapWithWorkspaceSnapshot(ws.Root, tools))
		}
		tools = append(tools, execTools(shellOpts)...)
		// Notifications go to the session's agent, not to one it launched.
		childOpts := *shellOpts
		childOpts.NoOutputWatch = true
		s.childExecTools = ws.WithLanguageSync(execTools(&childOpts))
	}
	tools = ws.WithLanguageSync(tools)
	tools = append(tools, schedule.Tools(s.schedules, s.scriptOptions)...)
	tools = append(tools, elicitation.Tools(elicit)...)
	tools = append(tools, s.chatTools()...)
	subagentCfg := sessionCfg.Clone()
	subagentCfg.Tools = s.subagentTools
	subagentCfg.FilterTools = s.subagentFilterTools
	options := subagent.Options{
		SharedContext:  s.subagentContext,
		Tasks:          s.resources.tasks,
		Custom:         subagent.DiscoverIn(fsys, ws.RootPath),
		ParentMessages: s.harness.MessagesSnapshot,
	}
	// Checkouts lie outside the workspace, on the filesystem of the computer.
	if vfs.IsHost(fsys) && worktree.Available(ws.RootPath) {
		options.Isolate = s.isolate
		tools = append(tools, ws.WithLanguageSync([]tool.Tool{s.applyTool()})...)
	}
	s.tools = append(tools, subagent.ToolsWithOptions(subagentCfg, options)...)
	return nil
}
