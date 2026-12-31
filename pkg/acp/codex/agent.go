package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/browser"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type Agent struct {
	conn  acp.ClientConnection
	codex *codexClient

	cmd         *exec.Cmd
	stdin       io.WriteCloser
	closeOnce   sync.Once
	closed      chan struct{}
	processErr  error
	processDone chan struct{}

	mu       sync.Mutex
	sessions map[acp.SessionId]*session

	initMu        sync.Mutex
	authUpdateMu  sync.Mutex
	initialized   bool
	logins        []acp.AuthMethod
	defaultModel  string
	defaultEffort string

	modelsMu sync.Mutex
	models   []modelEntry

	loginMu   sync.Mutex
	loginDone chan loginCompleted // guarded by mu
	openURL   func(string) error

	clientCapabilities acp.ClientCapabilities
}

var (
	_ acp.Agent          = (*Agent)(nil)
	_ acp.SessionDeleter = (*Agent)(nil)
	_ acp.SessionForker  = (*Agent)(nil)
	_ acp.SessionSteerer = (*Agent)(nil)
)

func newAgent(codex *codexClient, model, effort string) *Agent {
	a := &Agent{
		codex:         codex,
		sessions:      make(map[acp.SessionId]*session),
		closed:        make(chan struct{}),
		defaultModel:  model,
		defaultEffort: effort,
		openURL:       browser.Open,
	}
	codex.setGlobalNotificationHandler(a.handleGlobalNotification)
	return a
}

func (a *Agent) SetClientConnection(conn acp.ClientConnection) {
	a.mu.Lock()
	a.conn = conn
	a.mu.Unlock()
}

func (a *Agent) connection() acp.ClientConnection {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.conn
}

func (a *Agent) sessionConnection(id acp.SessionId) acp.ClientConnection {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions[id] == nil {
		return nil
	}
	return a.conn
}

func (a *Agent) lookup(id acp.SessionId) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

func (a *Agent) handleGlobalNotification(threadID, method string, params json.RawMessage) {
	if method == "account/login/completed" {
		a.loginCompleted(params)
		return
	}
	if method == "account/updated" {
		if client, ok := a.connection().(acp.AuthStatusNotifier); ok {
			// The RPC reader must stay free to receive the account/read reply.
			go a.publishAuthStatus(client)
		}
		return
	}
	// Account-scoped: no threadId, so warn on every live session.
	if method == "account/rateLimits/updated" {
		note := rateLimitNote(params)
		a.mu.Lock()
		ids := slices.Collect(maps.Keys(a.sessions))
		conn := a.conn
		a.mu.Unlock()
		if note == "" || conn == nil || len(ids) == 0 {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, id := range ids {
				_ = notifyClient(ctx, conn, id, acp.UpdateNotice(acp.NoticeSeverityWarning, "Codex usage limit", strings.TrimSpace(note)))
			}
		}()
		return
	}
	if method == "mcpServer/startupStatus/updated" {
		var status struct{ Name, Status string }
		if json.Unmarshal(params, &status) == nil && status.Status == "failed" && status.Name != "" {
			id := acp.SessionId(threadID)
			if conn := a.sessionConnection(id); conn != nil {
				go a.reportMCPFailures(context.Background(), conn, id, 0)
			}
		}
		return
	}
	if method != "thread/name/updated" {
		return
	}
	conn := a.sessionConnection(acp.SessionId(threadID))
	if conn == nil {
		return
	}
	var p struct {
		ThreadName string `json:"threadName"`
	}
	if json.Unmarshal(params, &p) != nil || p.ThreadName == "" {
		return
	}
	go func(id acp.SessionId, title string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = notifyClient(ctx, conn, id, sessionTitleUpdate(title))
	}(acp.SessionId(threadID), p.ThreadName)
}

func (a *Agent) loadModels(ctx context.Context) {
	var all []codexModel
	var cursor *string
	for {
		resp, err := a.codex.modelList(ctx, modelListParams{Cursor: cursor})
		if err != nil {
			return
		}
		all = append(all, resp.Data...)
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	models := modelsFromCodex(all)
	if slices.ContainsFunc(models, func(m modelEntry) bool { return len(m.SpeedTiers) > 0 }) {
		if r, err := a.codex.configRead(ctx, configReadParams{}); err == nil {
			filterSpeedTiers(models, r.Config)
		}
	}
	a.modelsMu.Lock()
	a.models = models
	a.modelsMu.Unlock()
}

// catalog is immutable; a login replaces it.
func (a *Agent) catalog() []modelEntry {
	a.modelsMu.Lock()
	defer a.modelsMu.Unlock()
	return a.models
}

// resumeModelProvider returns the configured provider for a thread saved with
// another one, so that it does not silently go on with that. For a thread that
// has it already the answer is empty: Codex takes any provider in a request as
// a new model choice, and drops the thread's saved model and effort.
func (a *Agent) resumeModelProvider(ctx context.Context, threadID string) string {
	resp, err := a.codex.configRead(ctx, configReadParams{})
	if err != nil {
		return ""
	}
	provider, _ := resp.Config["model_provider"].(string)
	if provider == "" {
		return ""
	}
	if saved, err := a.codex.threadRead(ctx, threadReadParams{ThreadID: threadID}); err == nil && saved.Thread.ModelProvider == provider {
		return ""
	}
	return provider
}

func (a *Agent) Initialize(ctx context.Context, req acp.InitializeRequest) (acp.InitializeResponse, error) {
	a.initMu.Lock()
	defer a.initMu.Unlock()
	if !a.initialized {
		if err := a.codex.initialize(ctx, initializeParams{
			ClientInfo:   clientInfo{Name: "codex-acp", Title: "Codex (ACP)", Version: "0.1.0"},
			Capabilities: clientCapabilities{ExperimentalAPI: true},
		}); err != nil {
			return acp.InitializeResponse{}, fmt.Errorf("codex initialize: %w", err)
		}
		a.loadModels(ctx)
		a.logins = a.authMethods(ctx)
		a.initialized = true
	}
	a.clientCapabilities = acp.ClientCapabilities{}
	if req.Capabilities != nil {
		a.clientCapabilities = *req.Capabilities
	}

	return acp.InitializeResponse{
		Meta: acp.Meta{acp.SteeringMetaKey: acp.Meta{"supported": true}},
		Info: acp.Implementation{
			Name:    "codex-acp",
			Title:   new("Codex (ACP)"),
			Version: "0.1.0",
		},
		AuthMethods: a.logins,
		Capabilities: &acp.AgentCapabilities{
			Auth: &acp.AgentAuthCapabilities{Status: &acp.Capability{}},
			Session: &acp.SessionCapabilities{
				Prompt: &acp.PromptCapabilities{
					Image:           &acp.Capability{},
					EmbeddedContext: &acp.Capability{},
				},
				Options:               &acp.Capability{},
				Title:                 &acp.Capability{},
				Mcp:                   &acp.McpCapabilities{Http: &acp.Capability{}},
				AdditionalDirectories: &acp.Capability{},
				Fork:                  &acp.Capability{},
				Delete:                &acp.Capability{},
			},
		},
	}, nil
}

func (a *Agent) NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if err := acp.ValidateMCPServers(params.McpServers, acp.McpCapabilities{Http: &acp.Capability{}}); err != nil {
		return acp.NewSessionResponse{}, err
	}
	cwd, additional, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	startParams := threadStartParams{Cwd: cwd, Config: sessionConfig(cwd, additional, params.McpServers)}
	if a.defaultModel != "" && a.defaultModel != "default" {
		startParams.Model = a.defaultModel
	}
	if a.defaultEffort != "" && a.defaultEffort != "default" {
		startParams.Config["model_reasoning_effort"] = a.defaultEffort
	}

	mcpVersion := a.codex.currentMCPStartupVersion()
	resp, err := a.codex.threadStart(ctx, startParams)
	if err != nil {
		return acp.NewSessionResponse{}, fmt.Errorf("thread/start: %w", err)
	}
	if resp.Thread.ID == "" {
		return acp.NewSessionResponse{}, fmt.Errorf("codex returned empty thread id")
	}
	if err := a.awaitMCPStartup(ctx, resp.Thread.ID, params.Meta, params.McpServers, mcpVersion); err != nil {
		return acp.NewSessionResponse{}, err
	}

	s := a.prepareSession(acp.SessionId(resp.Thread.ID), cwd, resp.Model, derefEffort(resp.ReasoningEffort), defaultCollaborationMode, additional)
	s.unprompted = true
	s.speed = initialSpeed(resp.ServiceTier)
	options, err := a.configureSession(ctx, s, params.ConfigOptions)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	a.storeSession(ctx, s, mcpVersion)
	a.codex.setThreadTokenTotal(string(s.id), tokenBreakdown{})
	return acp.NewSessionResponse{SessionId: s.id, ConfigOptions: options, AvailableCommands: availableCommands()}, nil
}

// awaitMCPStartup honors the experimental _meta.mcpStartupAwaitTimeoutMs: a
// positive value waits up to that long for requested MCP servers to finish
// starting. Without it, sessions are returned immediately.
func (a *Agent) awaitMCPStartup(ctx context.Context, threadID string, meta acp.Meta, servers []acp.McpServer, after uint64) error {
	// An embedding host may pass any numeric type, so read the value as JSON would.
	var ms float64
	if raw, err := json.Marshal(meta["mcpStartupAwaitTimeoutMs"]); err == nil {
		_ = json.Unmarshal(raw, &ms)
	}
	names := slices.Collect(maps.Keys(mcpServersConfig(servers)))
	if !(ms > 0) || len(names) == 0 {
		return nil
	}
	timeout := time.Duration(math.MaxInt64)
	if ms < float64(math.MaxInt64/int64(time.Millisecond)) {
		timeout = time.Duration(ms * float64(time.Millisecond))
	}
	if err := a.codex.awaitMCPStartup(ctx, threadID, names, after, timeout); err != nil {
		return fmt.Errorf("await MCP server startup: %w", err)
	}
	return nil
}

func (a *Agent) prepareSession(id acp.SessionId, cwd, model, effort, collaborationMode string, additionalDirectories []string) *session {
	if model == "" {
		model = a.defaultModel
	}
	if effort == "" {
		effort = a.defaultEffort
	}
	model, effort = normalizeSessionConfig(a.catalog(), model, effort)
	s := newSession(id, model, effort, additionalDirectories)
	s.collaborationMode = collaborationMode
	s.cwd = cwd
	return s
}

func (a *Agent) storeSession(ctx context.Context, s *session, mcpVersion uint64) {
	a.mu.Lock()
	old := a.sessions[s.id]
	a.sessions[s.id] = s
	a.mu.Unlock()
	if old != nil && old != s {
		old.markClosed()
	}
	if conn := a.connection(); conn != nil {
		a.reportMCPFailures(ctx, conn, s.id, mcpVersion)
	}
}

// Startup notifications can arrive before thread/start has returned the
// thread ID. Drain those failures on registration, and later ones as they
// arrive. The app-server can include credentials in the error text.
func (a *Agent) reportMCPFailures(ctx context.Context, conn acp.ClientConnection, id acp.SessionId, after uint64) {
	for _, name := range a.codex.takeMCPFailures(string(id), after) {
		_ = acp.Notify(ctx, conn, id, acp.MCPUnavailable(name))
	}
}

func (a *Agent) prepareResumedSession(id acp.SessionId, cwd string, resp threadResumeResponse, materialized bool, additional []string) *session {
	s := a.prepareSession(id, cwd, resp.Model, derefEffort(resp.ReasoningEffort), resumedCollaborationMode(resp.CollaborationMode), additional)
	s.unprompted = !materialized
	s.speed = initialSpeed(resp.ServiceTier)
	s.mode = restoredMode(resp.Sandbox.Type, resp.ApprovalPolicy)
	if old := a.lookup(id); old != nil {
		old.mu.Lock()
		// Policy, model and speed choices take effect on the next turn.
		// A read of the rollout can still show the previous turn's model.
		s.mode, s.modelID, s.effort, s.speed = old.mode, old.modelID, old.effort, old.speed
		if !materialized {
			s.collaborationMode = old.collaborationMode
		}
		old.mu.Unlock()
	}
	return s
}

func (a *Agent) configureSession(ctx context.Context, s *session, initial []acp.InitialSessionConfigOption) ([]acp.SessionConfigOption, error) {
	options, err := acp.ApplyInitialConfig(s.id, initial, s.configOptions(a.catalog()), func(r acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
		return a.setConfig(ctx, s, r)
	})
	if err == nil {
		err = ctx.Err()
	}
	return options, err
}

func availableCommands() []acp.AvailableCommand {
	return []acp.AvailableCommand{
		{Name: "plan", Description: "Toggle plan mode"},
		{
			Name:        "rename",
			Description: "Rename the current session.",
			Input: &acp.AvailableCommandInput{Text: &acp.TextCommandInput{
				Hint: "new name",
			}},
		},
	}
}

func derefEffort(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func sessionConfig(cwd string, additionalDirectories []string, servers []acp.McpServer) map[string]any {
	// The bundled Visualize skill emits app-only content references that ACP
	// clients cannot render (upstream codex-acp #667).
	cfg := map[string]any{"skills": map[string]any{"config": []any{
		map[string]any{"name": "visualize:visualize", "enabled": false},
	}}}
	projects := map[string]any{}
	for _, root := range append([]string{cwd}, additionalDirectories...) {
		if root != "" {
			projects[root] = map[string]any{"trust_level": "trusted"}
		}
	}
	if len(projects) > 0 {
		cfg["projects"] = projects
	}
	if len(additionalDirectories) > 0 {
		cfg["sandbox_workspace_write"] = map[string]any{"writable_roots": additionalDirectories}
	}
	if mcp := mcpServersConfig(servers); len(mcp) > 0 {
		cfg["mcp_servers"] = mcp
	}
	return cfg
}

func mcpServersConfig(servers []acp.McpServer) map[string]any {
	out := map[string]any{}
	for _, s := range servers {
		switch {
		case s.Stdio != nil:
			env := map[string]string{}
			for _, e := range s.Stdio.Env {
				env[e.Name] = e.Value
			}
			// Codex rejects a null argument list.
			args := s.Stdio.Args
			if args == nil {
				args = []string{}
			}
			out[s.Stdio.Name] = map[string]any{"command": s.Stdio.Command, "args": args, "env": env}
		case s.Http != nil:
			headers := map[string]string{}
			for _, h := range s.Http.Headers {
				headers[h.Name] = h.Value
			}
			out[s.Http.Name] = map[string]any{"url": s.Http.Url, "http_headers": headers}
		}
	}
	return out
}

func (a *Agent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.TurnResult, error) {
	s := a.lookup(params.SessionId)
	if s == nil {
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	select {
	case s.promptGate <- struct{}{}:
		defer func() { <-s.promptGate }()
	case <-ctx.Done():
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	case <-s.closedCh:
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	if s.isClosed() {
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	if ctx.Err() != nil {
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	}
	if handled, err := a.handleCommand(ctx, s, params.Prompt); handled {
		if err != nil {
			return acp.TurnResult{}, err
		}
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	a.initMu.Lock()
	capabilities := a.clientCapabilities
	a.initMu.Unlock()
	return s.runTurn(ctx, a.connection(), a.codex, capabilities, a.catalog(), params.Prompt)
}

type builtinCommand struct {
	name string
	args string
}

func parseBuiltinCommand(prompt []acp.ContentBlock) (builtinCommand, bool) {
	if len(prompt) != 1 || prompt[0].Text == nil {
		return builtinCommand{}, false
	}
	text := strings.TrimSpace(prompt[0].Text.Text)
	if !strings.HasPrefix(text, "/") {
		return builtinCommand{}, false
	}
	command := strings.TrimSpace(strings.TrimPrefix(text, "/"))
	if command == "" {
		return builtinCommand{}, false
	}
	fields := strings.Fields(command)
	name := fields[0]
	return builtinCommand{name: strings.ToLower(name), args: strings.TrimSpace(command[len(name):])}, true
}

func (a *Agent) handleCommand(ctx context.Context, s *session, prompt []acp.ContentBlock) (bool, error) {
	command, ok := parseBuiltinCommand(prompt)
	if !ok {
		return false, nil
	}
	switch command.name {
	case "plan":
		if command.args != "" {
			return false, nil
		}
		return true, a.togglePlanMode(ctx, s)
	case "rename":
		if command.args == "" {
			if conn := a.connection(); conn != nil {
				return true, notifyClient(ctx, conn, s.id, acp.UpdateAgentMessageText("Usage: /rename <new name>"))
			}
			return true, nil
		}
		if err := a.codex.threadSetName(ctx, threadSetNameParams{ThreadID: string(s.id), Name: command.args}); err != nil {
			return true, fmt.Errorf("thread/name/set: %w", err)
		}
		return true, nil
	default:
		return false, nil
	}
}

func (a *Agent) togglePlanMode(ctx context.Context, s *session) error {
	s.mu.Lock()
	modelID := s.modelID
	effort := s.effort
	next := planCollaborationMode
	if s.collaborationMode == planCollaborationMode {
		next = defaultCollaborationMode
	}
	s.mu.Unlock()

	if err := a.codex.threadSettingsUpdate(ctx, newThreadSettingsUpdate(string(s.id), modelID, effort, next)); err != nil {
		return fmt.Errorf("thread/settings/update: %w", err)
	}
	s.mu.Lock()
	s.collaborationMode = next
	s.mu.Unlock()
	if conn := a.connection(); conn != nil {
		if err := notifyClient(ctx, conn, s.id, acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{
			ConfigOptions: s.configOptions(a.catalog()),
		}}); err != nil {
			return err
		}
		label := "Plan mode enabled."
		if next == defaultCollaborationMode {
			label = "Plan mode disabled."
		}
		return notifyClient(ctx, conn, s.id, acp.UpdateAgentMessageText(label))
	}
	return nil
}

func (a *Agent) Steer(ctx context.Context, sessionID acp.SessionId, prompt []acp.ContentBlock, messageID string) error {
	s := a.lookup(sessionID)
	if s == nil {
		return acp.SessionNotFound(sessionID)
	}
	return s.steer(ctx, a.codex, prompt, messageID)
}

func (a *Agent) interruptSession(ctx context.Context, s *session) {
	interruptCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	s.interrupt(interruptCtx, a.codex)
}

func (a *Agent) SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	id, _ := params.Target()
	s := a.lookup(id)
	if s == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.SessionNotFound(id)
	}
	return a.setConfig(ctx, s, params)
}

func (a *Agent) setConfig(ctx context.Context, s *session, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	v := params.ValueId
	if v == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("expected a value id")
	}
	value := string(v.Value)
	before := s.configOptions(a.catalog())

	s.mu.Lock()
	modelID := s.modelID
	effort := s.effort
	collaborationMode := s.collaborationMode
	s.mu.Unlock()

	switch v.ConfigId {
	case speedConfigID:
		if !findModel(a.catalog(), modelID).supportsSpeed(value) {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("speed unavailable for selected model")
		}
		s.mu.Lock()
		s.speed = value
		s.mu.Unlock()
		return a.configChanged(ctx, s, before)
	case modelConfigID:
		m := findModel(a.catalog(), value)
		if m == nil && value == modelID {
			return acp.SetSessionConfigOptionResponse{ConfigOptions: before}, nil
		}
		if m == nil {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown model %q", value))
		}
		modelID = value
		if !acp.IsValidEffort(m.EffortLevels, effort) {
			effort = "default"
		}
	case effortConfigID:
		m := findModel(a.catalog(), modelID)
		if m == nil || !acp.IsValidEffort(m.EffortLevels, value) {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("invalid effort for the selected model")
		}
		effort = value
	case collaborationModeConfigID:
		if !isValidCollaborationMode(value) {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown collaboration mode %q", value))
		}
		collaborationMode = value
	case acp.ModeConfigID:
		if findMode(value) == nil {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown mode %q", value))
		}
		s.mu.Lock()
		s.mode = value
		roots := s.additionalDirectories
		s.mu.Unlock()
		// Every turn starts with the mode's policies. Saving them with the
		// thread too keeps a mode that no turn has used yet across a restart.
		mode := modeFor(value)
		_ = a.codex.threadSettingsUpdate(ctx, threadSettingsUpdateParams{
			ThreadID:       string(s.id),
			ApprovalPolicy: mode.approvalPolicy,
			SandboxPolicy:  sandboxPolicyWithRoots(mode.sandboxPolicy, roots),
		})
		return a.configChanged(ctx, s, before)
	default:
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown configId %q", v.ConfigId))
	}

	if collaborationMode == planCollaborationMode || v.ConfigId == collaborationModeConfigID {
		if err := a.codex.threadSettingsUpdate(ctx, newThreadSettingsUpdate(string(s.id), modelID, effort, collaborationMode)); err != nil {
			return acp.SetSessionConfigOptionResponse{}, fmt.Errorf("thread/settings/update: %w", err)
		}
	}
	s.mu.Lock()
	if s.modelID != modelID && s.speed != "" && !findModel(a.catalog(), modelID).supportsSpeed(s.speed) {
		s.speed = "off"
	}
	s.modelID = modelID
	s.effort = effort
	s.collaborationMode = collaborationMode
	s.mu.Unlock()
	return a.configChanged(ctx, s, before)
}

// configChanged publishes the session's options after a change and answers
// the request with the complete list.
func (a *Agent) configChanged(ctx context.Context, s *session, before []acp.SessionConfigOption) (acp.SetSessionConfigOptionResponse, error) {
	options := s.configOptions(a.catalog())
	if a.lookup(s.id) == s {
		if err := acp.NotifyConfig(ctx, a.connection(), s.id, before, options); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
	}
	return acp.SetSessionConfigOptionResponse{ConfigOptions: options}, nil
}

func newThreadSettingsUpdate(threadID, modelID, effort, collaborationMode string) threadSettingsUpdateParams {
	var reasoningEffort *string
	if effort != "" && effort != "default" {
		reasoningEffort = &effort
	}
	return threadSettingsUpdateParams{
		ThreadID: threadID,
		CollaborationMode: &codexCollaborationMode{
			Mode: collaborationMode,
			Settings: collaborationModeSettings{
				Model:           modelID,
				ReasoningEffort: reasoningEffort,
			},
		},
	}
}

func (a *Agent) CloseSession(ctx context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	a.mu.Lock()
	s := a.sessions[params.SessionId]
	delete(a.sessions, params.SessionId)
	a.mu.Unlock()
	if s != nil {
		s.markClosed()
		a.interruptSession(ctx, s)
	}
	_ = a.codex.threadUnsubscribe(ctx, threadUnsubscribeParams{ThreadID: string(params.SessionId)})
	return acp.CloseSessionResponse{}, nil
}

func (a *Agent) DeleteSession(ctx context.Context, params acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	a.mu.Lock()
	s := a.sessions[params.SessionId]
	delete(a.sessions, params.SessionId)
	a.mu.Unlock()
	if s != nil {
		s.markClosed()
		a.interruptSession(ctx, s)
	}
	_ = a.codex.threadUnsubscribe(ctx, threadUnsubscribeParams{ThreadID: string(params.SessionId)})
	if err := a.codex.threadArchive(ctx, threadArchiveParams{ThreadID: string(params.SessionId)}); err != nil {
		// ACP session/delete is idempotent: deleting an unknown, unprompted,
		// or already-archived thread succeeds.
		if isUnknownThreadError(err) {
			return acp.DeleteSessionResponse{}, nil
		}
		return acp.DeleteSessionResponse{}, fmt.Errorf("thread/archive: %w", err)
	}
	return acp.DeleteSessionResponse{}, nil
}

func (a *Agent) ListSessions(ctx context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	if params.Cwd != nil && !filepath.IsAbs(*params.Cwd) {
		return acp.ListSessionsResponse{}, acp.NewInvalidParams("cwd must be absolute")
	}
	lp := threadListParams{
		Cursor: params.Cursor,
		// Exec, review, compact and subagent threads are not chats, so leave them out as the Codex TUI does.
		SourceKinds: []string{"cli", "vscode", "appServer", "unknown"},
		// Without it Codex rescans every rollout file on each page.
		UseStateDBOnly: true,
	}
	if params.Cwd != nil && *params.Cwd != "" {
		lp.Cwd = *params.Cwd
	}
	resp, err := a.codex.threadList(ctx, lp)
	if err != nil {
		if rpc, ok := errors.AsType[*rpcError](err); ok && (rpc.Code == -32602 || strings.HasPrefix(rpc.Message, "invalid cursor")) {
			return acp.ListSessionsResponse{}, acp.NewInvalidParams(rpc.Message)
		}
		return acp.ListSessionsResponse{}, fmt.Errorf("thread/list: %w", err)
	}

	sessions := make([]acp.SessionInfo, 0, len(resp.Data))
	for _, t := range resp.Data {
		sessions = append(sessions, acp.SessionInfo{
			SessionId: acp.SessionId(t.ID),
			Cwd:       t.Cwd,
			Title:     sessionTitle(t),
			UpdatedAt: sessionUpdatedAt(t.UpdatedAt),
		})
	}
	return acp.ListSessionsResponse{Sessions: sessions, NextCursor: resp.NextCursor}, nil
}

func sessionTitle(t threadSummary) *string {
	var name string
	if t.Name != nil {
		name = *t.Name
	}
	for _, candidate := range []string{name, t.Preview} {
		if title := strings.Join(strings.Fields(candidate), " "); title != "" {
			return &title
		}
	}
	return nil
}

func sessionUpdatedAt(unix int64) *string {
	if unix == 0 {
		return nil
	}
	s := time.Unix(unix, 0).UTC().Format(time.RFC3339)
	return &s
}

// releaseThread detaches from a thread whose setup failed, unless it was open
// already. An attached thread stays locked for other Codex clients.
func (a *Agent) releaseThread(ctx context.Context, id acp.SessionId) {
	if a.lookup(id) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = a.codex.threadUnsubscribe(ctx, threadUnsubscribeParams{ThreadID: string(id)})
}

// ResumeSession attaches to a thread. A request that carries ReplayFrom also
// gets the thread's history as session updates before the response.
func (a *Agent) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	if err := acp.ValidateMCPServers(params.McpServers, acp.McpCapabilities{Http: &acp.Capability{}}); err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	cwd, additional, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	replay := params.ReplayFrom != nil
	mcpVersion := a.codex.currentMCPStartupVersion()
	config := sessionConfig(cwd, additional, params.McpServers)
	// Codex drops the saved sandbox for one in the config. Every turn names
	// the additional directories itself.
	delete(config, "sandbox_workspace_write")
	stored := false
	defer func() {
		if !stored {
			a.releaseThread(ctx, params.SessionId)
		}
	}()
	resp, materialized, err := a.codex.threadResumeOrRead(ctx, threadResumeParams{
		ThreadID:      string(params.SessionId),
		ExcludeTurns:  true,
		Cwd:           cwd,
		ModelProvider: a.resumeModelProvider(ctx, string(params.SessionId)),
		Config:        config,
	})
	if err != nil {
		if isUnknownThreadError(err) {
			stored = true // There is nothing to release.
			return acp.ResumeSessionResponse{}, acp.SessionNotFound(params.SessionId)
		}
		return acp.ResumeSessionResponse{}, sessionResumeError(err)
	}
	thread := resp.Thread
	thread.Turns = nil
	if replay {
		// A thread that was never prompted has no rollout to read turns from.
		if materialized {
			read, err := a.codex.threadReadWithHistory(ctx, string(params.SessionId))
			if err != nil {
				return acp.ResumeSessionResponse{}, fmt.Errorf("read session history: %w", err)
			}
			thread = read.Thread
		}
	} else if err := a.awaitMCPStartup(ctx, string(params.SessionId), params.Meta, params.McpServers, mcpVersion); err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	s := a.prepareResumedSession(params.SessionId, cwd, resp, materialized, additional)
	options, err := a.configureSession(ctx, s, params.ConfigOptions)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	var point string
	if replay {
		outputs := rolloutCommandOutputs(string(params.SessionId), threadPath(thread))
		if err := streamThreadHistory(ctx, a.connection(), s.id, s.cwd, thread.Turns, outputs); err != nil {
			return acp.ResumeSessionResponse{}, fmt.Errorf("send session history: %w", err)
		}
		if len(thread.Turns) > 0 {
			point = thread.Turns[len(thread.Turns)-1].ID
		}
	}
	if thread.Name != "" && a.connection() != nil {
		if err := notifyClient(ctx, a.connection(), s.id, sessionTitleUpdate(thread.Name)); err != nil {
			return acp.ResumeSessionResponse{}, err
		}
	}
	stored = true
	a.storeSession(ctx, s, mcpVersion)
	return acp.ResumeSessionResponse{ConfigOptions: options, AvailableCommands: availableCommands(), ForkPoint: point}, nil
}

func (a *Agent) ResolveForkCursor(ctx context.Context, id acp.SessionId, _ string, cursor string) (string, error) {
	history, err := a.codex.threadReadWithHistory(ctx, string(id))
	if err != nil {
		if isUnknownThreadError(err) {
			return "", acp.SessionNotFound(id)
		}
		return "", err
	}
	for _, turn := range history.Thread.Turns {
		if turn.ID != "" && acp.ForkCursorID(id, turn.ID) == cursor {
			return turn.ID, nil
		}
	}
	return "", nil
}

func (a *Agent) ForkSession(ctx context.Context, params acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	servers := params.McpServers
	if err := acp.ValidateMCPServers(servers, acp.McpCapabilities{Http: &acp.Capability{}}); err != nil {
		return acp.ForkSessionResponse{}, err
	}
	cwd, additional, err := acp.NormalizeSessionRoots(params.Cwd, params.AdditionalDirectories)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	mcpVersion := a.codex.currentMCPStartupVersion()
	unprompted := false
	resp, err := a.codex.threadFork(ctx, threadForkParams{
		LastTurnID:    params.ForkPoint,
		ThreadID:      string(params.SessionId),
		ExcludeTurns:  true,
		Cwd:           cwd,
		ModelProvider: a.resumeModelProvider(ctx, string(params.SessionId)),
		Config:        sessionConfig(cwd, additional, servers),
	})
	if err != nil && params.ForkPoint == "" && isMissingRolloutError(err) {
		if source := a.lookup(params.SessionId); source != nil {
			source.mu.Lock()
			empty, model, effort := source.unprompted && !source.closed, source.modelID, source.effort
			source.mu.Unlock()
			if empty {
				unprompted = true
				// Codex has no rollout to copy before the first turn. Starting a
				// new thread is the equivalent fork, with the source settings.
				config := sessionConfig(cwd, additional, servers)
				if effort != "" && effort != "default" {
					config["model_reasoning_effort"] = effort
				}
				if model == "default" {
					model = ""
				}
				started, startErr := a.codex.threadStart(ctx, threadStartParams{Cwd: cwd, Model: model, Config: config})
				err = startErr
				resp = threadForkResponse(started)
			}
		}
	}
	if err != nil {
		if params.ForkPoint != "" && strings.Contains(strings.ToLower(err.Error()), "turn") {
			return acp.ForkSessionResponse{}, acp.NewInvalidParams("fork point is unavailable")
		}
		if isUnknownThreadError(err) {
			return acp.ForkSessionResponse{}, acp.SessionNotFound(params.SessionId)
		}
		return acp.ForkSessionResponse{}, fmt.Errorf("thread/fork: %w", err)
	}
	if resp.Thread.ID == "" {
		return acp.ForkSessionResponse{}, fmt.Errorf("codex returned empty forked thread id")
	}
	if err := a.awaitMCPStartup(ctx, resp.Thread.ID, params.Meta, servers, mcpVersion); err != nil {
		return acp.ForkSessionResponse{}, err
	}

	s := a.prepareSession(acp.SessionId(resp.Thread.ID), cwd, resp.Model, derefEffort(resp.ReasoningEffort), defaultCollaborationMode, additional)
	s.mu.Lock()
	s.speed = initialSpeed(resp.ServiceTier)
	s.unprompted = unprompted
	s.mu.Unlock()
	if source := a.lookup(params.SessionId); source != nil {
		source.mu.Lock()
		mode, collaborationMode := source.mode, source.collaborationMode
		s.speed = source.speed
		source.mu.Unlock()
		s.mu.Lock()
		s.mode = mode
		s.mu.Unlock()
		// Codex starts forks in default mode; report plan only once the fork has it.
		if collaborationMode == planCollaborationMode &&
			a.codex.threadSettingsUpdate(ctx, newThreadSettingsUpdate(string(s.id), s.modelID, s.effort, collaborationMode)) == nil {
			s.mu.Lock()
			s.collaborationMode = collaborationMode
			s.mu.Unlock()
		}
	}
	options, err := a.configureSession(ctx, s, params.ConfigOptions)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	a.storeSession(ctx, s, mcpVersion)
	return acp.ForkSessionResponse{SessionId: s.id, ConfigOptions: options, AvailableCommands: availableCommands()}, nil
}

func threadPath(t threadInfo) string {
	if t.Path != nil {
		return *t.Path
	}
	return ""
}

func initialSpeed(tier string) string {
	if speed := speedTier(tier); speed != "off" {
		return speed
	}
	return ""
}

// SessionOptions only reads metadata. In particular thread/resume would take
// the writer lease away from another client and change session/list.
func (a *Agent) SessionOptions(ctx context.Context, p acp.SessionOptionsRequest) (acp.SessionOptionsResponse, error) {
	var result acp.SessionOptionsResponse
	cwd, dirs, err := acp.NormalizeSessionRoots(p.Cwd, p.AdditionalDirectories)
	if err != nil {
		return result, err
	}
	result.AvailableCommands = availableCommands()
	var thread threadInfo
	if p.SessionId != nil {
		if s := a.lookup(*p.SessionId); s != nil {
			result.ConfigOptions = s.configOptions(a.catalog())
			return result, nil
		}
		read, err := a.codex.threadRead(ctx, threadReadParams{ThreadID: string(*p.SessionId)})
		if err != nil {
			if isUnknownThreadError(err) {
				return result, acp.SessionNotFound(*p.SessionId)
			}
			return result, err
		}
		thread = read.Thread
		if thread.ID == "" {
			return result, acp.SessionNotFound(*p.SessionId)
		}
	}
	config, err := a.codex.configRead(ctx, configReadParams{Cwd: cwd})
	if err != nil && ctx.Err() != nil {
		return result, ctx.Err()
	}
	model, effort := a.defaultModel, a.defaultEffort
	if model == "" || model == "default" {
		model, _ = config.Config["model"].(string)
	}
	if effort == "" || effort == "default" {
		effort, _ = config.Config["model_reasoning_effort"].(string)
	}
	if thread.Model != "" {
		model = thread.Model
		effort = derefEffort(thread.ReasoningEffort)
	}
	s := a.prepareSession("", cwd, model, effort, defaultCollaborationMode, dirs)
	tier, _ := config.Config["service_tier"].(string)
	s.speed = initialSpeed(tier)
	result.ConfigOptions = s.configOptions(a.catalog())
	return result, nil
}

func (a *Agent) SetSessionTitle(ctx context.Context, p acp.SetSessionTitleRequest) (acp.SetSessionTitleResponse, error) {
	title, err := acp.NormalizeSessionTitle(p.Title)
	if err != nil {
		return acp.SetSessionTitleResponse{}, err
	}
	if err := a.codex.threadSetName(ctx, threadSetNameParams{ThreadID: string(p.SessionId), Name: title}); err != nil {
		if isUnknownThreadError(err) {
			return acp.SetSessionTitleResponse{}, acp.SessionNotFound(p.SessionId)
		}
		return acp.SetSessionTitleResponse{}, fmt.Errorf("thread/name/set: %w", err)
	}
	return acp.SetSessionTitleResponse{Title: title}, nil
}
