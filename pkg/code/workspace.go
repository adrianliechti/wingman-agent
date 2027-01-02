package code

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-git/go-git/v6"
	"go.yaml.in/yaml/v4"

	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	lsptool "github.com/adrianliechti/wingman-agent/pkg/harness/tool/lsp"
	mcptool "github.com/adrianliechti/wingman-agent/pkg/harness/tool/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/language"
	"github.com/adrianliechti/wingman-agent/pkg/lsp"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/plugin"
	"github.com/adrianliechti/wingman-agent/pkg/skill"
	"github.com/adrianliechti/wingman-agent/pkg/text"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

const memoryMaxBytes = 25 * 1024

type UI interface {
	Elicit(ctx context.Context, req tool.ElicitRequest) (tool.ElicitResult, error)
	Confirm(ctx context.Context, message string) (bool, error)
}

// Notice is a live session advisory, displayed separately from model messages.
type Notice struct {
	Severity string
	Message  string
}

func (n Notice) String() string {
	switch n.Severity {
	case "warning":
		return "Warning: " + n.Message
	case "error":
		return "Error: " + n.Message
	default:
		return n.Message
	}
}

type sessionCtxKey struct{}

func WithSessionID(ctx context.Context, sid string) context.Context {
	return context.WithValue(ctx, sessionCtxKey{}, sid)
}

func SessionIDFromContext(ctx context.Context) string {
	sid, _ := ctx.Value(sessionCtxKey{}).(string)
	return sid
}

type Workspace struct {
	// Root confines tool operations to the workspace directory. Its System
	// also holds the user's configuration, temporary files and project state.
	Root        *vfs.Root
	stateDir    string
	RootPath    string
	MemoryPath  string
	ScratchPath string

	Plugins []plugin.Plugin

	MCP *mcp.Manager

	language *language.Service
	Changes  *changes.Manager

	warmupOnce sync.Once

	mu               sync.RWMutex
	closed           bool
	warmed           bool
	mcpToolsByServer map[string][]tool.Tool
	mcpApproval      *tool.Elicitation
	mcpReloadMu      sync.Mutex
	mcpEnablement    mcpEnablements
	mcpChanged       func()
	lspTools         []tool.Tool

	mcpCatalogOnce    sync.Once
	mcpCatalogGate    chan struct{}
	mcpTrustDecisions map[string]bool
	hookTrust         *trustFile
	mcpRefreshCancel  context.CancelFunc

	// LSP calls may include server startup and network round-trips. Keep their
	// lifetime lock separate from workspace state so close does not block
	// unrelated workspace readers.
	lspLifeMu sync.RWMutex

	memoryMu          sync.Mutex
	memoryCache       string
	memoryFingerprint string

	skillsMu      sync.RWMutex
	skillsRefresh sync.Mutex
	baseSkills    []skill.Skill
	skills        []skill.Skill
	skillsPrompt  string
}

// NewWorkspace opens a project and its associated state on one filesystem.
func NewWorkspace(fsys vfs.System, workDir string) (_ *Workspace, err error) {
	workDir, err = vfs.Abs(fsys, workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	root, err := vfs.OpenRoot(fsys, workDir)
	if err != nil {
		return nil, fmt.Errorf("open workspace root: %w", err)
	}
	w := &Workspace{Root: root, RootPath: workDir, stateDir: projectStateDir(fsys, workDir)}
	defer func() {
		if err != nil {
			w.Close()
		}
	}()

	w.ScratchPath, err = vfs.MkdirTemp(fsys, "", "wingman-")
	if err != nil {
		return nil, fmt.Errorf("create scratch directory: %w", err)
	}
	bundled, _, err := loadBundledSkills(fsys)
	if err != nil {
		return nil, fmt.Errorf("load bundled skills: %w", err)
	}

	w.MemoryPath = filepath.Join(w.stateDir, "memory")
	if err := vfs.MkdirAll(fsys, w.MemoryPath, 0700); err != nil {
		return nil, fmt.Errorf("create memory directory: %w", err)
	}
	// Sessions hold prompts, file contents and command output. Protect older
	// installations that created the projects directory with broader access.
	out := hostenv.Diagnostics(fsys)
	if err := fsys.Chmod(filepath.Dir(w.stateDir), 0700); err != nil {
		fmt.Fprintf(out, "warning: keep sessions private: %v\n", err)
	}

	plugins, diagnostics := plugin.DiscoverIn(fsys, workDir, filepath.Join(w.stateDir, "plugin-data"), personalPluginDataDir(fsys))
	for _, diagnostic := range diagnostics {
		fmt.Fprintf(out, "plugin: %s\n", diagnostic)
	}
	w.Plugins = plugins
	w.MCP = w.loadMCP()
	if err := w.applyMCPEnablement(w.MCP); err != nil {
		fmt.Fprintf(out, "mcp: %v\n", err)
	}
	w.baseSkills = skill.Merge(bundled, plugin.Skills(plugins))
	loader := skill.Loader{System: fsys, Diagnostics: out}
	personal, _ := loader.Personal()
	w.setSkills(personal, loader.Project(workDir))
	w.reportShadowedPluginSkills()
	return w, nil
}

// SkillsPrompt returns the model-visible catalog from the latest refresh.
func (w *Workspace) SkillsPrompt() string {
	w.skillsMu.RLock()
	defer w.skillsMu.RUnlock()
	return w.skillsPrompt
}

// Skills returns a stable snapshot of the current skill catalog.
func (w *Workspace) Skills() []skill.Skill {
	return cloneSkills(w.skillSnapshot())
}

// Published catalogs are immutable. Only expose copies outside the workspace.
func (w *Workspace) skillSnapshot() []skill.Skill {
	w.skillsMu.RLock()
	defer w.skillsMu.RUnlock()
	return w.skills
}

func cloneSkills(skills []skill.Skill) []skill.Skill {
	result := slices.Clone(skills)
	for i := range result {
		result[i].Metadata = maps.Clone(result[i].Metadata)
		result[i].AllowedTools = slices.Clone(result[i].AllowedTools)
		result[i].Arguments = slices.Clone(result[i].Arguments)
	}
	return result
}

// RefreshSkills rediscovers personal and project Agent Skills and atomically
// replaces the catalog when its metadata or precedence changed. Plugin skills
// stay fixed because reloading a plugin also affects hooks, MCP, and permissions.
func (w *Workspace) RefreshSkills() bool {
	w.skillsRefresh.Lock()
	defer w.skillsRefresh.Unlock()

	loader := skill.Loader{System: w.System()}
	personal, err := loader.Personal()
	if err != nil {
		return false
	}
	return w.setSkills(personal, loader.Project(w.RootPath))
}

// The catalog and its prompt are published together. Readers can continue
// using the previous immutable slice while a refresh scans the filesystem.
func (w *Workspace) setSkills(personal, project []skill.Skill) bool {
	next := skill.Merge(skill.Merge(w.baseSkills, personal), project)
	if reflect.DeepEqual(w.skillSnapshot(), next) {
		return false
	}
	prompt := skill.Loader{System: w.System()}.FormatForPrompt(next)
	w.skillsMu.Lock()
	w.skills, w.skillsPrompt = next, prompt
	w.skillsMu.Unlock()
	return true
}

// loadMCP layers the project and global configs over the servers plugins
// contribute, then drops entries that duplicate an endpoint already configured
// so its tools are not offered twice.
func (w *Workspace) loadMCP() *mcp.Manager {
	servers, trustRequired, err := w.loadMCPServers()
	if err != nil {
		fmt.Fprintf(hostenv.Diagnostics(w.System()), "mcp: %v\n", err)
	}
	manager := mcp.NewManagerIn(w.System(), &mcp.Config{Servers: servers})
	manager.TrustRequired = trustRequired
	manager.Dir = w.RootPath
	return manager
}

// loadMCPServers returns every server it could read along with the errors of
// the files it could not.
func (w *Workspace) loadMCPServers() (map[string]mcp.ServerConfig, map[string]string, error) {
	servers, diagnostics := plugin.Servers(w.Plugins)
	for _, diagnostic := range diagnostics {
		fmt.Fprintf(hostenv.Diagnostics(w.System()), "plugin: %s\n", diagnostic)
	}

	// Load each file on its own so one broken config does not hide the other.
	projectConfig := projectMCPConfigPath(w.RootPath)
	configs := map[string]mcp.ServerConfig{}
	trustRequired := map[string]string{}
	var errs []error
	for _, path := range []string{globalMCPConfigPath(w.System()), projectConfig} {
		if path == "" {
			continue
		}
		cfg, err := mcp.LoadConfigIn(w.System(), path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
			continue
		}
		maps.Copy(configs, cfg.Servers)
		if path == projectConfig {
			for name := range cfg.Servers {
				trustRequired[name] = projectConfig
			}
		}
	}

	configured := slices.Sorted(maps.Keys(configs))

	for _, name := range slices.Sorted(maps.Keys(servers)) {
		if _, ok := configs[name]; ok {
			fmt.Fprintf(hostenv.Diagnostics(w.System()), "plugin: MCP server %q is shadowed by your own configuration\n", name)
			continue
		}

		configs[name] = servers[name]
		trustRequired[name] = "plugin configuration at " + servers[name].Dir
	}

	for _, note := range mcp.Dedup(configs, configured) {
		fmt.Fprintf(hostenv.Diagnostics(w.System()), "mcp: %s\n", note)
	}

	return configs, trustRequired, errors.Join(errs...)
}

func (w *Workspace) reportShadowedPluginSkills() {
	skills := w.skills
	for i := range skills {
		if skills[i].Plugin == "" {
			continue
		}

		if winner := skill.FindSkill(skills[i].Name, skills); winner != &skills[i] {
			fmt.Fprintf(hostenv.Diagnostics(w.System()), "plugin: skill %q is shadowed; invoke it as /%s\n", skills[i].Name, skills[i].Qualified())
		}
	}
}

// WarmUp starts no language server: each starts when a file it handles is first queried or edited.
func (w *Workspace) WarmUp() {
	w.warmupOnce.Do(func() {
		var changesManager *changes.Manager
		if w.IsGitRepo() {
			changesManager = changes.New(w.System(), w.RootPath)
		}

		var languageService *language.Service
		var lspTools []tool.Tool
		if hostenv.CanExecute(w.System()) {
			servers, diagnostics := plugin.LanguageServers(w.Plugins, w.RootPath)
			for _, diagnostic := range diagnostics {
				fmt.Fprintf(hostenv.Diagnostics(w.System()), "plugin: %s\n", diagnostic)
			}
			languageService = language.New(w.RootPath, servers...)
			lspTools = w.protectLSPTools(lsptool.NewTools(languageService))
		}

		w.lspLifeMu.Lock()
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			w.lspLifeMu.Unlock()
			if languageService != nil {
				languageService.Close()
			}
			if changesManager != nil {
				changesManager.Close()
			}
			return
		}
		w.Changes = changesManager
		w.language = languageService
		w.lspTools = lspTools
		w.warmed = true
		w.mu.Unlock()
		w.lspLifeMu.Unlock()
	})
}

// SetMCPApproval must run before InitMCP: tools capture the approver when listed.
func (w *Workspace) SetMCPApproval(elicit *tool.Elicitation) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.mcpApproval = elicit
}

func (w *Workspace) InitMCP(ctx context.Context, ui ...UI) error {
	w.mu.RLock()
	manager := w.MCP
	closed := w.closed
	approval := w.mcpApproval
	w.mu.RUnlock()
	if manager == nil || closed {
		return nil
	}

	if err := w.lockMCPCatalog(ctx); err != nil {
		return err
	}
	defer w.unlockMCPCatalog()
	w.startMCPToolRefreshes(manager)
	var confirm UI
	if len(ui) > 0 {
		confirm = ui[0]
	}
	connectErr := manager.Connect(ctx, func(ctx context.Context, name string, server mcp.ServerConfig) error {
		return w.approveMCP(ctx, manager, confirm, name, server)
	})
	w.mu.RLock()
	closed = w.closed
	w.mu.RUnlock()
	if closed {
		// Close already closed the sessions it saw; Connect may have added more.
		manager.Close()
		return connectErr
	}

	// A server that hangs can use up the caller's time. The others still get
	// to list their tools, which has a limit of its own.
	listCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, func() {
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			cancel()
		}
	})()
	names := slices.Sorted(maps.Keys(manager.Sessions()))
	listed, listErrs := make([][]tool.Tool, len(names)), make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() { listed[i], listErrs[i] = mcptool.ToolsForServer(listCtx, manager, name, approval) })
	}
	wg.Wait()

	toolsByServer := make(map[string][]tool.Tool)
	toolsErrs := []error{connectErr}
	for i, name := range names {
		if err := listErrs[i]; err != nil {
			toolsErrs = append(toolsErrs, mcp.Redact(fmt.Errorf("list MCP tools from %s: %w", name, err)))
			continue
		}
		toolsByServer[name] = listed[i]
	}

	w.mu.Lock()
	if !w.closed {
		w.mcpToolsByServer = toolsByServer
	}
	w.mu.Unlock()
	w.notifyMCPChanged()
	return errors.Join(toolsErrs...)
}

// MCP initialization can wait for another session's approval dialog. Waiting
// callers must remain cancellable without cancelling the dialog's owner.
func (w *Workspace) lockMCPCatalog(ctx context.Context) error {
	w.mcpCatalogOnce.Do(func() { w.mcpCatalogGate = make(chan struct{}, 1) })
	select {
	case w.mcpCatalogGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			w.unlockMCPCatalog()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Workspace) unlockMCPCatalog() { <-w.mcpCatalogGate }

func (w *Workspace) startMCPToolRefreshes(manager *mcp.Manager) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.mcpRefreshCancel != nil {
		w.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.mcpRefreshCancel = cancel
	manager.SetToolListChangedHandler(func(serverName string) {
		w.scheduleMCPToolRefresh(ctx, manager, serverName)
	})
	w.mu.Unlock()
}

func (w *Workspace) scheduleMCPToolRefresh(ctx context.Context, manager *mcp.Manager, serverName string) {
	if ctx == nil {
		return
	}
	go w.refreshMCPServerTools(ctx, manager, serverName)
}

func (w *Workspace) refreshMCPServerTools(ctx context.Context, manager *mcp.Manager, serverName string) {
	if err := w.lockMCPCatalog(ctx); err != nil {
		return
	}
	defer w.unlockMCPCatalog()

	if manager.Session(serverName) == nil {
		return
	}
	w.mu.RLock()
	approval := w.mcpApproval
	w.mu.RUnlock()

	tools, err := mcptool.ToolsForServer(ctx, manager, serverName, approval)
	if err != nil {
		if ctx.Err() == nil {
			fmt.Fprintf(hostenv.Diagnostics(w.System()), "warning: failed to refresh tools from MCP server %s: %v\n", serverName, err)
		}
		return
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.mcpToolsByServer == nil {
		w.mcpToolsByServer = make(map[string][]tool.Tool)
	}
	w.mcpToolsByServer[serverName] = tools
	w.mu.Unlock()
	w.notifyMCPChanged()
}

func flattenMCPTools(byServer map[string][]tool.Tool) []tool.Tool {
	var tools []tool.Tool
	for _, serverName := range slices.Sorted(maps.Keys(byServer)) {
		tools = append(tools, byServer[serverName]...)
	}
	return tools
}

func (w *Workspace) Close() {
	w.lspLifeMu.Lock()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		w.lspLifeMu.Unlock()
		return
	}
	w.closed = true
	mcpManager := w.MCP
	languageService := w.language
	changesManager := w.Changes
	root := w.Root
	scratchPath := w.ScratchPath
	mcpRefreshCancel := w.mcpRefreshCancel
	w.MCP = nil
	w.language = nil
	w.Changes = nil
	w.mcpToolsByServer = nil
	w.mcpRefreshCancel = nil
	w.mcpChanged = nil
	w.lspTools = nil
	w.mu.Unlock()
	if mcpManager != nil {
		mcpManager.SetToolListChangedHandler(nil)
		mcpManager.SetStatusChangedHandler(nil)
	}
	if mcpRefreshCancel != nil {
		mcpRefreshCancel()
	}
	if languageService != nil {
		languageService.Close()
	}
	w.lspLifeMu.Unlock()

	if mcpManager != nil {
		mcpManager.Close()
	}
	if changesManager != nil {
		changesManager.Close()
	}
	if scratchPath != "" {
		vfs.RemoveAll(w.System(), scratchPath)
	}
	if root != nil {
		root.Close()
	}
}

// System is the filesystem that holds the workspace.
func (w *Workspace) System() vfs.System {
	if w.Root == nil {
		return vfs.Host
	}
	return w.Root.System()
}

func (w *Workspace) IsGitRepo() bool { return isGitRepo(w.System(), w.RootPath) }

func (w *Workspace) SyncProjectMode() {
	w.mu.RLock()
	available := !w.closed && w.warmed
	w.mu.RUnlock()
	if !available {
		return
	}

	var nextChanges *changes.Manager
	if w.IsGitRepo() {
		nextChanges = changes.New(w.System(), w.RootPath)
	}

	w.mu.Lock()
	if w.closed || !w.warmed {
		w.mu.Unlock()
		if nextChanges != nil {
			nextChanges.Close()
		}
		return
	}
	previousChanges := w.Changes
	w.Changes = nextChanges
	w.mu.Unlock()
	if previousChanges != nil {
		previousChanges.Close()
	}
}

// LanguageService returns the service published by WarmUp, or nil after Close.
func (w *Workspace) LanguageService() *language.Service {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.language
}

const editDiagnosticConcurrency = 8

// WithLanguageSync keeps language servers current with the files tools change and adds their diagnostics to edit results.
func (w *Workspace) WithLanguageSync(tools []tool.Tool) []tool.Tool {
	wrapped := slices.Clone(tools)
	for i := range wrapped {
		name, execute := wrapped[i].Name, wrapped[i].Execute
		if execute == nil {
			continue
		}
		wrapped[i].Execute = func(ctx context.Context, args map[string]any) (tool.Result, error) {
			out, err := execute(ctx, args)
			changes, _ := tool.ResultFileChanges(out.Metadata)
			if len(changes) == 0 {
				return out, err
			}
			service := w.LanguageService()
			if service == nil {
				return out, err
			}
			if service.Running() {
				service.FilesChanged(ctx, w.languageFileChanges(changes))
			}
			if err == nil && name == "edit" {
				if note := w.editDiagnostics(ctx, service, changes, tool.MaxInlineResultBytes-len(out.Content.Text())-2); note != "" {
					out.Content.AppendText("\n\n" + note)
				}
			}
			return out, err
		}
	}
	return wrapped
}

// Each file may wait for its server, so the files of a batched edit are checked together.
func (w *Workspace) editDiagnostics(ctx context.Context, service *language.Service, changes []tool.FileChange, budget int) string {
	files, _ := tool.NetFileChanges(changes)
	files = slices.DeleteFunc(files, func(change tool.FileChange) bool {
		return !change.AfterExists || change.AfterRef != nil
	})
	ctx, cancel := context.WithTimeout(ctx, language.EditDiagnosticsWait)
	defer cancel()
	return collectEditDiagnostics(ctx, files, budget, func(change tool.FileChange) string {
		path := change.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(w.RootPath, path)
		}
		return service.EditDiagnostics(ctx, path, change.After)
	})
}

// Preserve edit order and bound both parallel requests and buffered reports.
func collectEditDiagnostics(ctx context.Context, files []tool.FileChange, budget int, check func(tool.FileChange) string) string {
	const omitted = "\n[Additional diagnostics omitted]"
	if budget < len(omitted) {
		return ""
	}
	var out strings.Builder
	for batch := range slices.Chunk(files, editDiagnosticConcurrency) {
		if ctx.Err() != nil {
			out.WriteString(omitted)
			break
		}
		notes := make([]string, len(batch))
		var wg sync.WaitGroup
		for i, change := range batch {
			wg.Go(func() { notes[i] = check(change) })
		}
		wg.Wait()
		for _, note := range notes {
			if note == "" {
				continue
			}
			if out.Len() > 0 {
				note = "\n\n" + note
			}
			remaining := budget - out.Len() - len(omitted)
			if len(note) > remaining {
				out.WriteString(text.HeadLines(note, remaining))
				out.WriteString(omitted)
				return out.String()
			}
			out.WriteString(note)
		}
	}
	return out.String()
}

func (w *Workspace) languageFileChanges(changes []tool.FileChange) []lsp.FileChange {
	absolute := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(w.RootPath, path)
	}
	var events []lsp.FileChange
	for _, change := range changes {
		if change.MovedFrom != "" {
			events = append(events, lsp.FileChange{Path: absolute(change.MovedFrom), Type: lsp.FileChangeTypeDeleted})
		}
		kind := lsp.FileChangeTypeChanged
		switch {
		case !change.AfterExists:
			kind = lsp.FileChangeTypeDeleted
		case !change.BeforeExists || change.MovedFrom != "":
			kind = lsp.FileChangeTypeCreated
		}
		events = append(events, lsp.FileChange{Path: absolute(change.Path), Type: kind})
	}
	return events
}

func (w *Workspace) protectLSPTools(tools []tool.Tool) []tool.Tool {
	protected := append([]tool.Tool(nil), tools...)
	for i := range protected {
		execute := protected[i].Execute
		if execute == nil {
			continue
		}
		protected[i].Execute = func(ctx context.Context, args map[string]any) (tool.Result, error) {
			w.lspLifeMu.RLock()
			defer w.lspLifeMu.RUnlock()
			return execute(ctx, args)
		}
	}
	return protected
}

func (w *Workspace) Diffs(ctx context.Context) ([]changes.FileDiff, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return nil, nil
	}
	return w.Changes.Diffs(ctx)
}

// DiffsIfChanged checks for changes and loads their diffs in one Git scan.
func (w *Workspace) DiffsIfChanged(ctx context.Context, previous uint64) ([]changes.FileDiff, uint64, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return nil, 0, nil
	}
	return w.Changes.DiffsIfChanged(ctx, previous)
}

func (w *Workspace) DiffsLayer(ctx context.Context, layer changes.DiffLayer) ([]changes.FileDiff, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return nil, changes.ErrNotGitRepository
	}
	return w.Changes.DiffsLayer(ctx, layer)
}

func (w *Workspace) DiffsLayerIfChanged(ctx context.Context, layer changes.DiffLayer, previous uint64) ([]changes.FileDiff, uint64, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return nil, 0, changes.ErrNotGitRepository
	}
	return w.Changes.DiffsLayerIfChanged(ctx, layer, previous)
}

func (w *Workspace) Diff(ctx context.Context, path string, layer changes.DiffLayer) (changes.FileDiff, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return changes.FileDiff{}, errors.New("change tracking is not available")
	}
	return w.Changes.Diff(ctx, path, layer)
}

func (w *Workspace) RevertChange(ctx context.Context, path string) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return errors.New("change tracking is not available")
	}
	return w.Changes.Revert(ctx, path)
}

func (w *Workspace) GitInit() error {
	if w.IsGitRepo() {
		return errors.New("workspace is already a Git repository")
	}
	if err := removeDanglingGitPointer(w.System(), w.RootPath); err != nil {
		return err
	}
	repo, err := changes.CreateRepository(w.System(), w.RootPath)
	if err != nil {
		return fmt.Errorf("initialize Git repository: %w", err)
	}
	_ = repo.Close()
	w.SyncProjectMode()
	return nil
}

func removeDanglingGitPointer(fsys vfs.System, dir string) error {
	path := filepath.Join(dir, git.GitDirName)
	info, err := fsys.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect .git: %w", err)
	}
	if info.IsDir() {
		return nil
	}
	data, err := vfs.ReadFile(fsys, path)
	if err != nil {
		return fmt.Errorf("workspace contains an unusable .git file: %w", err)
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return errors.New("workspace contains a .git file that is not a Git repository; remove it and try again")
	}
	target = strings.TrimSpace(target)
	if !vfs.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	if _, err := fsys.Stat(target); err == nil {
		return errors.New("workspace .git file points to an existing external Git directory; remove it manually to reinitialize")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect external Git directory: %w", err)
	}
	if err := fsys.Remove(path); err != nil {
		return fmt.Errorf("remove stale .git file: %w", err)
	}
	return nil
}

func (w *Workspace) GitStatus(ctx context.Context) (changes.GitStatus, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return changes.GitStatus{}, changes.ErrNotGitRepository
	}
	return w.Changes.GitStatus(ctx)
}

func (w *Workspace) GitBranches(ctx context.Context, refresh bool) ([]changes.GitBranch, string, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return nil, "", changes.ErrNotGitRepository
	}
	return w.Changes.Branches(ctx, refresh)
}

func (w *Workspace) GitHistory(ctx context.Context) ([]changes.GitCommit, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return nil, changes.ErrNotGitRepository
	}
	return w.Changes.History(ctx)
}

func (w *Workspace) GitHistoryLimit(ctx context.Context, limit int) ([]changes.GitCommit, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return nil, changes.ErrNotGitRepository
	}
	return w.Changes.HistoryLimit(ctx, limit)
}

func (w *Workspace) GitCompare(ctx context.Context, base, head string, mergeBase bool) (changes.CompareResult, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return changes.CompareResult{}, changes.ErrNotGitRepository
	}
	return w.Changes.Compare(ctx, base, head, mergeBase)
}

func (w *Workspace) GitCreateBranch(ctx context.Context, name string) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return changes.ErrNotGitRepository
	}
	return w.Changes.CreateBranch(ctx, name)
}

func (w *Workspace) GitCheckoutBranch(ctx context.Context, name, remote string) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return changes.ErrNotGitRepository
	}
	return w.Changes.CheckoutBranch(ctx, name, remote)
}

func (w *Workspace) GitStage(ctx context.Context, paths []string) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return changes.ErrNotGitRepository
	}
	return w.Changes.Stage(ctx, paths)
}

func (w *Workspace) GitUnstage(ctx context.Context, paths []string) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return changes.ErrNotGitRepository
	}
	return w.Changes.Unstage(ctx, paths)
}

func (w *Workspace) GitCommit(ctx context.Context, message string) (string, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return "", changes.ErrNotGitRepository
	}
	return w.Changes.Commit(ctx, message)
}

func (w *Workspace) GitPull(ctx context.Context) (string, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return "", changes.ErrNotGitRepository
	}
	return w.Changes.Pull(ctx)
}

func (w *Workspace) GitPush(ctx context.Context) (string, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return "", changes.ErrNotGitRepository
	}
	return w.Changes.Push(ctx)
}

func (w *Workspace) MemoryContent() string {
	w.memoryMu.Lock()
	defer w.memoryMu.Unlock()

	files := listMemoryFiles(w.System(), w.MemoryPath)

	var fp strings.Builder
	for _, f := range files {
		fmt.Fprintf(&fp, "%s\x00%d\n", f.name, f.mtime.UnixNano())
	}
	if fp.String() == w.memoryFingerprint {
		return w.memoryCache
	}

	var index strings.Builder
	const warning = "\n\n> WARNING: memory index truncated. Use glob to list all memory files."
	for _, f := range files {
		line := fmt.Sprintf("- [%s](%s)", memoryTitle(f.name), f.name)
		if hook := extractMemoryHook(w.System(), filepath.Join(w.MemoryPath, f.name)); hook != "" {
			line += " — " + hook
		}
		if index.Len()+len(line)+1 > memoryMaxBytes-len(warning) {
			index.WriteString(warning)
			break
		}
		if index.Len() > 0 {
			index.WriteByte('\n')
		}
		index.WriteString(line)
	}

	w.memoryCache = index.String()
	w.memoryFingerprint = fp.String()
	return w.memoryCache
}

type memoryFile struct {
	name  string
	mtime time.Time
}

func listMemoryFiles(fsys vfs.System, dir string) []memoryFile {
	entries, err := vfs.ReadDir(fsys, dir)
	if err != nil {
		return nil
	}

	var files []memoryFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, memoryFile{name: e.Name(), mtime: info.ModTime()})
	}

	slices.SortFunc(files, func(a, b memoryFile) int {
		if c := b.mtime.Compare(a.mtime); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	return files
}

func memoryTitle(name string) string {
	title := strings.TrimSuffix(name, filepath.Ext(name))
	title = strings.NewReplacer("_", " ", "-", " ").Replace(title)
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return name
	}
	runes := []rune(title)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func extractMemoryHook(fsys vfs.System, path string) string {
	data, err := vfs.ReadFile(fsys, path)
	if err != nil {
		return ""
	}
	text := string(data)

	if fmBody, body, ok := splitFrontmatter(text); ok {
		var fm struct {
			Description string `yaml:"description"`
		}
		if err := yaml.Load([]byte(fmBody), &fm); err == nil {
			if d, _, _ := strings.Cut(strings.TrimSpace(fm.Description), "\n"); d != "" {
				return strings.TrimSpace(d)
			}
		}
		text = body
	}

	for line := range strings.SplitSeq(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		}
	}
	return ""
}

func splitFrontmatter(text string) (fm, body string, ok bool) {
	rest, found := strings.CutPrefix(text, "---\n")
	if !found {
		rest, found = strings.CutPrefix(text, "---\r\n")
	}
	if !found {
		return "", "", false
	}
	// The leading newline lets an empty block close on its first line.
	before, after, ok := strings.Cut("\n"+rest, "\n---")
	if !ok {
		return "", "", false
	}
	body = strings.TrimLeft(after, "\r\n")
	return strings.TrimPrefix(before, "\n"), body, true
}

func (w *Workspace) ManagedTools() (mcpTools, lspTools []tool.Tool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	// A listing that began before a server was stopped or removed may still
	// have stored its tools.
	offered := maps.Clone(w.mcpToolsByServer)
	maps.DeleteFunc(offered, func(name string, _ []tool.Tool) bool { return w.MCP != nil && !w.MCP.Offers(name) })
	mcpTools = flattenMCPTools(offered)
	lspTools = append([]tool.Tool(nil), w.lspTools...)
	return
}

func (w *Workspace) HasChanges() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.Changes != nil
}

func (w *Workspace) ChangesFingerprint(ctx context.Context) uint64 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.Changes == nil {
		return 0
	}
	return w.Changes.Fingerprint(ctx)
}

func isGitRepo(fsys vfs.System, dir string) bool {
	repo, err := changes.OpenRepository(fsys, dir)
	if err != nil {
		return false
	}
	defer repo.Close()
	_, err = repo.Worktree()
	return err == nil
}

// CallMCPTool runs a tool on an already-connected MCP server for mcp_tool hooks.
func (w *Workspace) CallMCPTool(ctx context.Context, server, name string, input map[string]any) (string, error) {
	w.mu.RLock()
	manager := w.MCP
	w.mu.RUnlock()
	if manager == nil {
		return "", errors.New("MCP is not available in this workspace")
	}
	return mcptool.CallText(ctx, manager, server, name, input)
}
