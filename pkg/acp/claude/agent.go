package claude

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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

	// ExternalAuth says that Env carries the credentials, so that the CLI's
	// own login does not apply.
	ExternalAuth bool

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
	externalAuth  bool

	loginMu      sync.Mutex
	titleMu      sync.Mutex
	modelsMu     sync.Mutex
	modelsLoaded bool
	models       []ModelEntry
	commands     []acp.AvailableCommand
}

var (
	_ acp.Agent              = (*Agent)(nil)
	_ acp.AuthStatusProvider = (*Agent)(nil)
	_ acp.SessionDeleter     = (*Agent)(nil)
	_ acp.SessionForker      = (*Agent)(nil)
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
		externalAuth:  opts.ExternalAuth,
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

// Both slices are immutable once the CLI has answered. Discovery may
// fail and be retried by another request.
func (a *Agent) catalog() ([]ModelEntry, []acp.AvailableCommand) {
	a.modelsMu.Lock()
	defer a.modelsMu.Unlock()
	return a.models, a.commands
}

func (a *Agent) SessionOptions(ctx context.Context, params acp.SessionOptionsRequest) (acp.SessionOptionsResponse, error) {
	cwd, dirs, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.SessionOptionsResponse{}, err
	}
	var src resumeSource
	if params.SessionId != nil {
		src, err = a.resumeSourceFor(cwd, *params.SessionId)
		if err != nil {
			return acp.SessionOptionsResponse{}, err
		}
	}
	a.ensureModels(ctx)
	models, commands := a.catalog()
	// This is a configuration snapshot only. Do not register a live
	// session, start its CLI or touch its transcript.
	s := a.prepareSession("", cwd, dirs, nil, params.Meta, src)
	return acp.SessionOptionsResponse{ConfigOptions: s.configOptions(models), AvailableCommands: commands}, ctx.Err()
}

// mcpCapabilities lists the MCP transports the CLI is handed besides stdio.
func mcpCapabilities() acp.McpCapabilities {
	return acp.McpCapabilities{Http: &acp.Capability{}}
}

func (a *Agent) Initialize(_ context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error) {
	a.mu.Lock()
	a.formElicitation = params.Capabilities != nil && params.Capabilities.Elicitation != nil && params.Capabilities.Elicitation.Form != nil
	a.mu.Unlock()

	title := "Claude Code (ACP)"
	mcp := mcpCapabilities()
	return acp.InitializeResponse{
		Info: acp.Implementation{
			Name:    "claude-acp",
			Title:   &title,
			Version: "0.1.0",
		},
		AuthMethods: a.authMethods(),
		Capabilities: &acp.AgentCapabilities{
			Auth: &acp.AgentAuthCapabilities{Status: &acp.Capability{}},
			Session: &acp.SessionCapabilities{
				Prompt: &acp.PromptCapabilities{
					Image:           &acp.Capability{},
					EmbeddedContext: &acp.Capability{},
				},
				Mcp:                   &mcp,
				Options:               &acp.Capability{},
				Title:                 &acp.Capability{},
				AdditionalDirectories: &acp.Capability{},
				Fork:                  &acp.Capability{},
				Delete:                &acp.Capability{},
			},
		},
	}, nil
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
	s := a.prepareSession(id, cwd, additional, params.McpServers, params.Meta, resumeSource{})
	options, commands, err := a.configureSession(ctx, s, params.ConfigOptions)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	a.storeSession(s)
	return acp.NewSessionResponse{SessionId: id, ConfigOptions: options, AvailableCommands: commands}, nil
}

var clearCommand = regexp.MustCompile(`^/(clear|reset|new)(\s|$)`)

// typedClear returns the name typed for the CLI's /clear. The CLI goes on in
// a new transcript then, while the session ID still names the old one, so the
// cleared conversation would be back after a restart. A user's own command of
// that name, which is in the list, runs instead of the CLI's.
func (a *Agent) typedClear(prompt []acp.ContentBlock) string {
	if len(prompt) == 0 || prompt[len(prompt)-1].Text == nil {
		return ""
	}
	match := clearCommand.FindStringSubmatch(prompt[len(prompt)-1].Text.Text)
	if match == nil {
		return ""
	}
	_, commands := a.catalog()
	if slices.ContainsFunc(commands, func(c acp.AvailableCommand) bool { return c.Name == match[1] }) {
		return ""
	}
	return match[1]
}

func (a *Agent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.TurnResult, error) {
	s := a.lookup(params.SessionId)
	if s == nil {
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	if name := a.typedClear(params.Prompt); name != "" {
		return acp.TurnResult{}, acp.NewRequestError(acp.CodeInvalidRequest, "/"+name+" would start a new conversation that this session cannot follow. Start a new session to clear the context.", nil)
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
	return s.runTurn(ctx, params.Prompt)
}

func (a *Agent) configureSession(ctx context.Context, s *session, initial []acp.InitialSessionConfigOption) ([]acp.SessionConfigOption, []acp.AvailableCommand, error) {
	models, commands := a.catalog()
	options, err := acp.ApplyInitialConfig(s.id, initial, s.configOptions(models), func(request acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
		return s.setConfig(models, request)
	})
	if err == nil {
		err = ctx.Err()
	}
	return options, commands, err
}

func (a *Agent) SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	id, _ := params.Target()
	s := a.lookup(id)
	if s == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.SessionNotFound(id)
	}
	models, _ := a.catalog()
	before := s.configOptions(models)
	response, err := s.setConfig(models, params)
	if err == nil && a.lookup(id) == s {
		err = acp.NotifyConfig(ctx, a.conn, id, before, response.ConfigOptions)
	}
	return response, err
}

func (s *session) setConfig(models []ModelEntry, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if toggle := params.Boolean; toggle != nil && toggle.ConfigId == "fast" {
		m := findModel(models, s.modelID)
		if m == nil || !m.SupportsFastMode || !canConfigureFastMode(s.agent.args) {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("fast mode unavailable")
		}
		s.fastMode = new(toggle.Value)
		return acp.SetSessionConfigOptionResponse{ConfigOptions: s.configOptionsLocked(models)}, nil
	}
	v := params.ValueId
	if v == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("expected a value id")
	}
	value := string(v.Value)
	switch v.ConfigId {
	case modelConfigID:
		m := resolveModel(models, value)
		if m == nil && value != s.modelID {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown model %q", value))
		}
		if m != nil {
			s.modelID = m.ID
			if !m.SupportsFastMode {
				s.fastMode = nil
			}
		}
		s.modelOverride = true
		if m != nil && !acp.IsValidEffort(m.EffortLevels, s.effort) {
			s.effort = "default"
		}
	case effortConfigID:
		m := findModel(models, s.modelID)
		if m == nil || !acp.IsValidEffort(m.EffortLevels, value) {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("invalid effort for the selected model")
		}
		s.effort = value
	case acp.ModeConfigID:
		if findMode(value) == nil {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown mode %q", value))
		}
		if value == bypassModeID && !s.allowBypass {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("mode is not available in this session")
		}
		s.setModeLocked(value)
	default:
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown configId %q", v.ConfigId))
	}
	return acp.SetSessionConfigOptionResponse{
		ConfigOptions: s.configOptionsLocked(models),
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
	s := a.prepareSession(params.SessionId, cwd, additional, params.McpServers, params.Meta, src)
	options, commands, err := a.configureSession(ctx, s, params.ConfigOptions)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	if params.ReplayFrom != nil && src.from != "" {
		if err := replayHistory(ctx, a.conn, params.SessionId, cwd, src.from, a.env, src.at); err != nil {
			return acp.ResumeSessionResponse{}, fmt.Errorf("replay history: %w", err)
		}
	}
	if a.conn != nil && !src.fork {
		if title, _ := scanSessionMetadata(transcriptPath(cwd, string(s.id), a.env)); title != "" {
			s.lastTitle = title
			if err := acp.Notify(ctx, a.conn, s.id, acp.SessionUpdate{SessionInfoUpdate: &acp.SessionInfoUpdate{Title: acp.PatchSet(title)}}); err != nil {
				return acp.ResumeSessionResponse{}, err
			}
		}
	}
	a.storeSession(s)
	var point string
	if params.ReplayFrom != nil && !src.fork {
		point, _ = transcriptEnd(ctx, transcriptPath(cwd, src.from, a.env))
	}
	return acp.ResumeSessionResponse{ConfigOptions: options, AvailableCommands: commands, ForkPoint: point}, nil
}

func (a *Agent) ForkSession(ctx context.Context, params acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	servers := params.McpServers
	if err := acp.ValidateMCPServers(servers, mcpCapabilities()); err != nil {
		return acp.ForkSessionResponse{}, err
	}
	cwd, additional, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	src, err := a.resumeSourceFor(cwd, params.SessionId)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	if src.from != "" && !src.fork {
		path := transcriptPath(cwd, src.from, a.env)
		if params.ForkPoint != "" {
			src.at = params.ForkPoint
			if !hasMessage(ctx, path, src.at) {
				return acp.ForkSessionResponse{}, acp.NewInvalidParams("fork point no longer exists")
			}
		} else {
			src.at, err = transcriptEnd(ctx, path)
		}
		if err != nil {
			return acp.ForkSessionResponse{}, err
		}
		src.fork = true
	}
	a.ensureModels(ctx)
	newID := acp.SessionId(uuid.NewString())
	s := a.prepareSession(newID, cwd, additional, servers, params.Meta, src)
	options, commands, err := a.configureSession(ctx, s, params.ConfigOptions)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	a.storeSession(s)
	return acp.ForkSessionResponse{SessionId: newID, ConfigOptions: options, AvailableCommands: commands}, nil
}

type resumeSource struct {
	from string
	at   string
	fork bool
	live *session
}

func (a *Agent) resumeSourceFor(cwd string, id acp.SessionId) (resumeSource, error) {
	src := resumeSource{from: string(id)}
	if live := a.lookup(id); live != nil {
		live.mu.Lock()
		src.live = live
		if !live.started {
			src = resumeSource{from: live.resumeFrom, at: live.resumeAt, fork: live.forkOnResume, live: live}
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

func (a *Agent) prepareSession(id acp.SessionId, cwd string, additionalDirs []string, mcpServers []acp.McpServer, meta map[string]any, src resumeSource) *session {
	models, _ := a.catalog()
	modelID, effort := normalizeSessionConfig(models, a.defaultModel, a.defaultEffort)
	s := a.newSession(id, cwd, modelID, effort, additionalDirs)
	resumeFrom := src.from
	if resumeFrom != "" && (a.defaultModel == "" || a.defaultModel == "default") {
		if live := scanSessionModel(transcriptPath(cwd, resumeFrom, a.env)); live != "" {
			if m := resolveResumedModel(models, live); m != nil {
				s.modelID = m.ID
			} else {
				s.modelID = live
			}
			s.modelOverride = false
		}
	}
	s.modelID, s.effort = normalizeSessionConfig(models, s.modelID, s.effort)
	s.mcpServers = mcpServers
	s.allowBypass = a.bypassAllowed(cwd, meta)
	s.resumeFrom = resumeFrom
	s.resumeAt = src.at
	s.forkOnResume = src.fork
	if src.live != nil {
		s.inheritConfig(src.live)
	}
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
