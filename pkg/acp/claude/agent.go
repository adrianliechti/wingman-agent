package claude

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	claudecli "github.com/adrianliechti/wingman-agent/pkg/external/claude"
)

func binPath() string {
	return claudecli.BinPath()
}

type Options struct {
	Model string

	Effort string

	Cwd string
	Env []string

	Path string
	Args []string

	Stderr io.Writer
}

type Agent struct {
	conn acp.ClientConnection

	mu              sync.Mutex
	sessions        map[acp.SessionId]*session
	formElicitation bool

	defaultModel  string
	defaultEffort string
	defaultCwd    string
	env           []string
	path          string
	args          []string
	stderr        io.Writer

	modelsMu     sync.Mutex
	modelsLoaded bool
	models       []ModelEntry
	commands     []acp.AvailableCommand
}

var (
	_ acp.Agent          = (*Agent)(nil)
	_ acp.SessionDeleter = (*Agent)(nil)
	_ acp.SessionForker  = (*Agent)(nil)
)

func New(opts Options) *Agent {
	model := opts.Model
	if model == "" {
		model = "default"
	}
	path := opts.Path
	if path == "" {
		path = binPath()
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	args := opts.Args
	if args == nil {
		args = claudecli.BuildArgs(nil)
	}
	return &Agent{
		sessions:      make(map[acp.SessionId]*session),
		defaultModel:  model,
		defaultEffort: opts.Effort,
		defaultCwd:    opts.Cwd,
		env:           opts.Env,
		path:          path,
		args:          slices.Clone(args),
		stderr:        stderr,
	}
}

func (a *Agent) SetClientConnection(conn acp.ClientConnection) { a.conn = conn }

func (a *Agent) Close() error {
	a.mu.Lock()
	sessions := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		sessions = append(sessions, s)
	}
	a.sessions = make(map[acp.SessionId]*session)
	a.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
	return nil
}

func (a *Agent) supportsFormElicitation() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.formElicitation
}

func (a *Agent) lookup(id acp.SessionId) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

func (a *Agent) ensureModels(ctx context.Context) {
	a.modelsMu.Lock()
	defer a.modelsMu.Unlock()
	if a.modelsLoaded {
		return
	}
	models, commands, err := a.fetchModels(ctx)
	if err != nil {
		return
	}
	a.models = models
	a.commands = commands
	a.modelsLoaded = true
}

func (a *Agent) sendAvailableCommands(s *session) {
	if s == nil {
		return
	}
	a.modelsMu.Lock()
	cmds := a.commands
	a.modelsMu.Unlock()
	if len(cmds) == 0 {
		return
	}

	go func() {
		// Model discovery can finish just before a session is closed or replaced.
		// Do not publish its deferred command list to a stale session ID.
		if a.lookup(s.id) != s || a.conn == nil {
			return
		}
		_ = a.conn.SessionUpdate(context.Background(), acp.SessionNotification{
			SessionId: s.id,
			Update:    acp.UpdateAvailableCommands(cmds),
		})
	}()
}

// mcpCapabilities lists the MCP transports the CLI is handed besides stdio.
func mcpCapabilities() acp.McpCapabilities {
	return acp.McpCapabilities{Http: &acp.Capability{}}
}

func (a *Agent) Initialize(_ context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error) {
	a.mu.Lock()
	a.formElicitation = params.Capabilities != nil && params.Capabilities.Elicitation != nil && params.Capabilities.Elicitation.Form != nil
	a.mu.Unlock()

	title := "Claude (ACP)"
	mcp := mcpCapabilities()
	return acp.InitializeResponse{
		Info: acp.Implementation{
			Name:    "claude-acp",
			Title:   &title,
			Version: "0.1.0",
		},
		Capabilities: &acp.AgentCapabilities{
			Session: &acp.SessionCapabilities{
				Prompt: &acp.PromptCapabilities{
					Image:           &acp.Capability{},
					EmbeddedContext: &acp.Capability{},
				},
				Mcp:                   &mcp,
				AdditionalDirectories: &acp.Capability{},
				Fork:                  &acp.Capability{},
				Delete:                &acp.Capability{},
			},
		},
	}, nil
}

func (a *Agent) Login(context.Context, acp.LoginRequest) (acp.LoginResponse, error) {
	return acp.LoginResponse{}, nil
}

func (a *Agent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (a *Agent) NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if err := acp.ValidateMCPServers(params.McpServers, mcpCapabilities()); err != nil {
		return acp.NewSessionResponse{}, err
	}
	cwd, additional, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	a.ensureModels(ctx)
	id := acp.SessionId(uuid.NewString())
	modelID, effort := normalizeSessionConfig(a.models, a.defaultModel, a.defaultEffort)
	s := a.newSession(id, cwd, modelID, effort, additional)
	s.mcpServers = params.McpServers
	s.allowBypass = a.bypassAllowed(cwd, params.Meta)
	a.storeSession(s)
	a.sendAvailableCommands(s)

	return acp.NewSessionResponse{
		SessionId:     id,
		ConfigOptions: s.configOptions(a.models),
	}, nil
}

func (a *Agent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.TurnResult, error) {
	s := a.lookup(params.SessionId)
	if s == nil {
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	if err := s.promptMu.Lock(ctx); err != nil {
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	}
	defer s.promptMu.Unlock()
	// A prompt that raced session/close ends like one the close cancelled.
	if s.isClosed() {
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	}
	if ctx.Err() != nil {
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	}
	stop, usage, err := s.runTurn(ctx, params.Prompt)
	if err != nil {
		return acp.TurnResult{}, err
	}
	return acp.TurnResult{StopReason: stop, Usage: usage}, nil
}

func (a *Agent) SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (response acp.SetSessionConfigOptionResponse, err error) {
	if params.ValueId == nil {
		return acp.SetSessionConfigOptionResponse{}, fmt.Errorf("only value-id config options supported")
	}
	v := params.ValueId
	s := a.lookup(v.SessionId)
	if s == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.SessionNotFound(v.SessionId)
	}
	value := string(v.Value)

	s.mu.Lock()
	before := s.configOptionsLocked(a.models)
	defer func() {
		s.mu.Unlock()
		if err == nil && a.lookup(s.id) == s {
			err = acp.NotifyConfig(ctx, a.conn, s.id, before, response.ConfigOptions)
		}
	}()
	switch v.ConfigId {
	case modelConfigID:
		m := resolveModel(a.models, value)
		if m == nil && value != s.modelID {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown model %q", value))
		}
		if m != nil {
			s.modelID = m.ID
		}
		s.modelOverride = true
		if m != nil && !acp.IsValidEffort(m.EffortLevels, s.effort) {
			s.effort = "default"
		}
	case effortConfigID:
		m := findModel(a.models, s.modelID)
		if m == nil || !acp.IsValidEffort(m.EffortLevels, value) {
			return acp.SetSessionConfigOptionResponse{}, fmt.Errorf("effort %q invalid for model %s", value, s.modelID)
		}
		s.effort = value
	case acp.ModeConfigID:
		if findMode(value) == nil {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown mode %q", value))
		}
		if value == bypassModeID && !s.allowBypass {
			return acp.SetSessionConfigOptionResponse{}, fmt.Errorf("mode %q is not available in this session", value)
		}
		s.setModeLocked(value)
	default:
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown configId %q", v.ConfigId))
	}
	return acp.SetSessionConfigOptionResponse{
		ConfigOptions: s.configOptionsLocked(a.models),
	}, nil
}

func (a *Agent) CloseSession(_ context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	a.mu.Lock()
	s := a.sessions[params.SessionId]
	delete(a.sessions, params.SessionId)
	a.mu.Unlock()
	if s != nil {
		s.close()
	}
	return acp.CloseSessionResponse{}, nil
}

func (a *Agent) DeleteSession(_ context.Context, params acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	a.mu.Lock()
	s := a.sessions[params.SessionId]
	delete(a.sessions, params.SessionId)
	a.mu.Unlock()
	if s != nil {
		s.close()
	}
	if err := deleteProjectSession(params.SessionId, a.env); err != nil {
		return acp.DeleteSessionResponse{}, err
	}
	return acp.DeleteSessionResponse{}, nil
}

func (a *Agent) ListSessions(_ context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	if params.Cursor != nil {
		return acp.ListSessionsResponse{}, acp.NewInvalidParams("unknown session list cursor")
	}
	if params.Cwd != nil && !filepath.IsAbs(*params.Cwd) {
		return acp.ListSessionsResponse{}, acp.NewInvalidParams("cwd must be absolute")
	}
	cwd := ""
	if params.Cwd != nil {
		cwd = *params.Cwd
	}
	sessions, err := listProjectSessions(cwd, a.env)
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}
	return acp.ListSessionsResponse{Sessions: sessions}, nil
}

// ResumeSession makes a stored session active again. With ReplayFrom it
// first replays the session's transcript to the client.
func (a *Agent) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	if err := acp.ValidateMCPServers(params.McpServers, mcpCapabilities()); err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	cwd, additional, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	src, err := a.resumeSourceFor(cwd, params.SessionId)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	a.ensureModels(ctx)
	s := a.adoptSession(params.SessionId, cwd, additional, params.McpServers, params.Meta, src)
	if params.ReplayFrom != nil && src.from != "" {
		if err := replayHistory(ctx, a.conn, params.SessionId, cwd, src.from, a.env); err != nil {
			return acp.ResumeSessionResponse{}, fmt.Errorf("replay history: %w", err)
		}
	}
	a.sendAvailableCommands(s)
	return acp.ResumeSessionResponse{
		ConfigOptions: s.configOptions(a.models),
	}, nil
}

func (a *Agent) ForkSession(_ context.Context, params acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	servers := params.McpServers
	if err := acp.ValidateMCPServers(servers, mcpCapabilities()); err != nil {
		return acp.ForkSessionResponse{}, err
	}
	cwd, additional, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	newID := acp.SessionId(uuid.NewString())
	s := a.adoptSession(newID, cwd, additional, servers, params.Meta, resumeSource{from: string(params.SessionId), fork: true})
	a.sendAvailableCommands(s)

	return acp.ForkSessionResponse{
		SessionId:     newID,
		ConfigOptions: s.configOptions(a.models),
	}, nil
}

type resumeSource struct {
	from string
	fork bool
	live *session
}

func (a *Agent) resumeSourceFor(cwd string, id acp.SessionId) (resumeSource, error) {
	src := resumeSource{from: string(id)}
	if live := a.lookup(id); live != nil {
		live.mu.Lock()
		if !live.started {
			src = resumeSource{from: live.resumeFrom, fork: live.forkOnResume, live: live}
		}
		live.mu.Unlock()
	}
	// Claude Code writes a session's own transcript only at its first prompt,
	// so a session never prompted has none to resume.
	if src.from == string(id) && !sessionExists(cwd, id, a.env) {
		return resumeSource{}, acp.SessionNotFound(id)
	}
	return src, nil
}

func (a *Agent) adoptSession(id acp.SessionId, cwd string, additionalDirs []string, mcpServers []acp.McpServer, meta map[string]any, src resumeSource) *session {
	modelID, effort := normalizeSessionConfig(a.models, a.defaultModel, a.defaultEffort)
	s := a.newSession(id, cwd, modelID, effort, additionalDirs)
	resumeFrom := src.from
	if resumeFrom != "" && (a.defaultModel == "" || a.defaultModel == "default") {
		if live := scanSessionModel(transcriptPath(cwd, resumeFrom, a.env)); live != "" {
			if m := resolveResumedModel(a.models, live); m != nil {
				s.modelID = m.ID
			} else {
				s.modelID = live
			}
			s.modelOverride = false
		}
	}
	s.modelID, s.effort = normalizeSessionConfig(a.models, s.modelID, s.effort)
	s.mcpServers = mcpServers
	s.allowBypass = a.bypassAllowed(cwd, meta)
	s.resumeFrom = resumeFrom
	s.forkOnResume = src.fork
	if src.live != nil {
		s.inheritConfig(src.live)
	}
	a.storeSession(s)
	return s
}

func (a *Agent) bypassAllowed(cwd string, meta map[string]any) bool {
	claudeCode, _ := meta["claudeCode"].(map[string]any)
	options, _ := claudeCode["options"].(map[string]any)
	if allow, ok := options["allowDangerouslySkipPermissions"].(bool); ok && !allow {
		return false
	}
	return !bypassDisabledBySettings(cwd, a.env)
}

func (a *Agent) storeSession(s *session) {
	a.mu.Lock()
	old := a.sessions[s.id]
	a.sessions[s.id] = s
	a.mu.Unlock()
	if old != nil && old != s {
		old.close()
	}
}
