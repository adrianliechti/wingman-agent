// Package antigravity bridges Antigravity's ACP v1 server, `agy acp`, to ACP v2.
package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type Options struct {
	Path string
	// Args are passed to Path and name the acp subcommand: `acp` by default.
	Args []string
	Env  []string

	Stderr io.Writer
}

type Agent struct {
	conn acp.ClientConnection
	opts Options

	startMu sync.Mutex
	proc    *process

	mu       sync.Mutex
	sessions map[acp.SessionId]*session
}

type session struct {
	// replay is the resume request's context while Antigravity replays the
	// history: the connection takes only updates sent with it as history.
	replay context.Context
	config []acp.SessionConfigOption
}

type process struct {
	cmd   *exec.Cmd
	stdin io.Closer
	conn  *acp.Connection
}

var (
	_ acp.Agent         = (*Agent)(nil)
	_ acp.SessionForker = (*Agent)(nil)
)

var mcpCapabilities = acp.McpCapabilities{Stdio: &acp.Capability{}, Http: &acp.Capability{}}

func New(opts Options) *Agent {
	if opts.Path == "" {
		opts.Path = "agy"
	}
	if len(opts.Args) == 0 {
		opts.Args = []string{"acp"}
	}
	return &Agent{opts: opts, sessions: map[acp.SessionId]*session{}}
}

func (a *Agent) SetClientConnection(conn acp.ClientConnection) { a.conn = conn }

func (a *Agent) Close() error {
	a.startMu.Lock()
	p := a.proc
	a.proc = nil
	a.startMu.Unlock()
	if p != nil {
		p.stop()
	}
	return nil
}

func (a *Agent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	mcp := mcpCapabilities
	return acp.InitializeResponse{
		Info: acp.Implementation{
			Name:    "antigravity-acp",
			Title:   new("Antigravity (ACP)"),
			Version: "0.1.0",
		},
		Capabilities: &acp.AgentCapabilities{
			Session: &acp.SessionCapabilities{
				Prompt: &acp.PromptCapabilities{
					Image:           &acp.Capability{},
					Audio:           &acp.Capability{},
					EmbeddedContext: &acp.Capability{},
				},
				Mcp:                   &mcp,
				AdditionalDirectories: &acp.Capability{},
				Fork:                  &acp.Capability{},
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

type v1SetupRequest struct {
	SessionID             acp.SessionId `json:"sessionId,omitempty"`
	Cwd                   string        `json:"cwd"`
	AdditionalDirectories []string      `json:"additionalDirectories,omitempty"`
	McpServers            []v1McpServer `json:"mcpServers"`
}

func setupRequest(id acp.SessionId, cwd string, directories []string, servers []acp.McpServer) (v1SetupRequest, error) {
	cwd, directories, err := acp.NormalizeSessionRoots(cwd, directories)
	if err != nil {
		return v1SetupRequest{}, err
	}
	if err := acp.ValidateMCPServers(servers, mcpCapabilities); err != nil {
		return v1SetupRequest{}, err
	}
	return v1SetupRequest{SessionID: id, Cwd: cwd, AdditionalDirectories: directories, McpServers: mcpServers(servers)}, nil
}

func (a *Agent) NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	req, err := setupRequest("", params.Cwd, params.AdditionalDirectories, params.McpServers)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	resp, err := call[v1Session](ctx, a, "session/new", req)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	config := a.open(resp.SessionID, resp.ConfigOptions)
	return acp.NewSessionResponse{SessionId: resp.SessionID, ConfigOptions: config}, nil
}

// ResumeSession uses session/load, which replays the history, only when asked to.
func (a *Agent) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	req, err := setupRequest(params.SessionId, params.Cwd, params.AdditionalDirectories, params.McpServers)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	method := "session/resume"
	if params.ReplayFrom != nil {
		method = "session/load"
		a.mu.Lock()
		a.sessions[params.SessionId] = &session{replay: ctx}
		a.mu.Unlock()
	}
	resp, err := call[v1Session](ctx, a, method, req)
	if err != nil {
		a.mu.Lock()
		delete(a.sessions, params.SessionId)
		a.mu.Unlock()
		return acp.ResumeSessionResponse{}, err
	}
	return acp.ResumeSessionResponse{ConfigOptions: a.open(params.SessionId, resp.ConfigOptions)}, nil
}

func (a *Agent) ForkSession(ctx context.Context, params acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	if params.CursorId != nil {
		return acp.ForkSessionResponse{}, acp.NewInvalidParams("antigravity forks whole sessions; cursorId is not supported")
	}
	req, err := setupRequest(params.SessionId, params.Cwd, params.AdditionalDirectories, params.McpServers)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	resp, err := call[v1Session](ctx, a, "session/fork", req)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	config := a.open(resp.SessionID, resp.ConfigOptions)
	return acp.ForkSessionResponse{SessionId: resp.SessionID, ConfigOptions: config}, nil
}

func (a *Agent) open(id acp.SessionId, options []v1ConfigOption) []acp.SessionConfigOption {
	config := configOptions(options)
	a.mu.Lock()
	a.sessions[id] = &session{config: config}
	a.mu.Unlock()
	return config
}

func (a *Agent) CloseSession(ctx context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	a.mu.Lock()
	_, ok := a.sessions[params.SessionId]
	delete(a.sessions, params.SessionId)
	a.mu.Unlock()
	if !ok {
		return acp.CloseSessionResponse{}, nil
	}
	_, err := call[json.RawMessage](ctx, a, "session/close", map[string]any{"sessionId": params.SessionId})
	return acp.CloseSessionResponse{}, err
}

func (a *Agent) ListSessions(ctx context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	if params.Cwd != nil && !filepath.IsAbs(*params.Cwd) {
		return acp.ListSessionsResponse{}, acp.NewInvalidParams("cwd must be absolute")
	}
	resp, err := call[acp.ListSessionsResponse](ctx, a, "session/list", params)
	// Antigravity 1.5.30 lists the sessions of every directory.
	resp.Sessions = slices.DeleteFunc(nonNil(resp.Sessions), func(s acp.SessionInfo) bool {
		return params.Cwd != nil && filepath.Clean(s.Cwd) != filepath.Clean(*params.Cwd)
	})
	return resp, err
}

func (a *Agent) SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	var id acp.SessionId
	var configID acp.SessionConfigId
	var value any
	switch {
	case params.ValueId != nil:
		id, configID, value = params.ValueId.SessionId, params.ValueId.ConfigId, params.ValueId.Value
	case params.Boolean != nil:
		id, configID, value = params.Boolean.SessionId, params.Boolean.ConfigId, params.Boolean.Value
	default:
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("unsupported config option value")
	}
	resp, err := call[struct {
		ConfigOptions []v1ConfigOption `json:"configOptions"`
	}](ctx, a, "session/set_config_option", map[string]any{"sessionId": id, "configId": configID, "value": value})
	if err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	config := configOptions(resp.ConfigOptions)
	a.mu.Lock()
	var before []acp.SessionConfigOption
	if s := a.sessions[id]; s != nil {
		before, s.config = s.config, config
	}
	a.mu.Unlock()
	if err := acp.NotifyConfig(ctx, a.conn, id, before, config); err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	return acp.SetSessionConfigOptionResponse{ConfigOptions: config}, nil
}

// Prompt turns a cancelled ctx into session/cancel and waits for the turn to end.
func (a *Agent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.TurnResult, error) {
	a.mu.Lock()
	_, ok := a.sessions[params.SessionId]
	a.mu.Unlock()
	if !ok {
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	p, err := a.process(ctx)
	if err != nil {
		return acp.TurnResult{}, err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = p.conn.SendNotification(context.Background(), "session/cancel", map[string]any{"sessionId": params.SessionId})
	})
	defer stop()

	resp, err := acp.SendRequest[struct {
		StopReason acp.StopReason `json:"stopReason"`
		Usage      *v1Usage       `json:"usage"`
	}](p.conn, context.WithoutCancel(ctx), "session/prompt", map[string]any{"sessionId": params.SessionId, "prompt": params.Prompt})
	if ctx.Err() != nil {
		return acp.TurnResult{StopReason: acp.StopReasonCancelled, Usage: usage(resp.Usage)}, nil
	}
	if err != nil {
		return acp.TurnResult{}, err
	}
	return acp.TurnResult{StopReason: resp.StopReason, Usage: usage(resp.Usage)}, nil
}

func call[T any](ctx context.Context, a *Agent, method string, params any) (T, error) {
	p, err := a.process(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	return acp.SendRequest[T](p.conn, ctx, method, params)
}

// process starts Antigravity again after it exited; its sessions stay on disk.
func (a *Agent) process(ctx context.Context) (*process, error) {
	a.startMu.Lock()
	defer a.startMu.Unlock()
	if a.proc != nil {
		select {
		case <-a.proc.conn.Done():
		default:
			return a.proc, nil
		}
		a.proc.stop()
		a.proc = nil
	}

	cmd := exec.Command(a.opts.Path, a.opts.Args...)
	cmd.Env = a.opts.Env
	cmd.Stderr = a.opts.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start antigravity: %w", err)
	}
	p := &process{cmd: cmd, stdin: stdin, conn: acp.NewConnection(a.handle, stdin, stdout)}

	resp, err := acp.SendRequest[struct {
		ProtocolVersion int `json:"protocolVersion"`
	}](p.conn, ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]string{"name": "wingman", "version": "0.1.0"},
	})
	if err == nil && resp.ProtocolVersion != 1 {
		err = fmt.Errorf("antigravity answered with ACP version %d, want 1", resp.ProtocolVersion)
	}
	if err != nil {
		p.stop()
		return nil, fmt.Errorf("initialize antigravity: %w", err)
	}
	a.proc = p
	return p, nil
}

func (p *process) stop() {
	_ = p.stdin.Close()
	exited := make(chan struct{})
	go func() {
		_ = p.cmd.Wait()
		close(exited)
	}()
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-exited
	}
}

// handle serves Antigravity, which is offered no file system or terminal.
func (a *Agent) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "session/update":
		var n struct {
			SessionID acp.SessionId `json:"sessionId"`
			Update    v1Update      `json:"update"`
		}
		if err := json.Unmarshal(params, &n); err != nil {
			return nil, acp.NewInvalidParams(err.Error())
		}
		update, replay, ok := a.translate(n.SessionID, n.Update)
		if !ok {
			return nil, nil
		}
		if replay != nil {
			ctx = replay
		}
		return nil, acp.Notify(ctx, a.conn, n.SessionID, update)

	case "session/request_permission":
		return a.requestPermission(ctx, params)
	}
	return nil, acp.NewMethodNotFound(method)
}

func (a *Agent) translate(id acp.SessionId, u v1Update) (acp.SessionUpdate, context.Context, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil {
		s = &session{}
	}
	switch u.SessionUpdate {
	case "user_message_chunk":
		// The connection reports the prompts of live turns itself.
		if s.replay == nil {
			return acp.SessionUpdate{}, nil, false
		}
	case "current_mode_update":
		s.config = withMode(s.config, u.CurrentModeID)
		return acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{ConfigOptions: s.config}}, nil, true
	}
	update, ok := sessionUpdate(id, u)
	if ok && update.ConfigOptionUpdate != nil {
		s.config = update.ConfigOptionUpdate.ConfigOptions
	}
	return update, s.replay, ok
}

func (a *Agent) requestPermission(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID acp.SessionId          `json:"sessionId"`
		ToolCall  v1Update               `json:"toolCall"`
		Options   []acp.PermissionOption `json:"options"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, acp.NewInvalidParams(err.Error())
	}
	call := toolCallUpdate(req.ToolCall)
	title := "Allow this tool call?"
	if t, ok := call.Title.Value(); ok {
		title = t
	}
	type outcome struct {
		Outcome  string                 `json:"outcome"`
		OptionID acp.PermissionOptionId `json:"optionId,omitempty"`
	}
	resp, err := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
		SessionId: req.SessionID,
		Title:     title,
		Subject:   acp.ToolCallSubject(call),
		Options:   req.Options,
	})
	if err != nil || resp.Outcome.Selected == nil {
		return map[string]any{"outcome": outcome{Outcome: "cancelled"}}, nil
	}
	return map[string]any{"outcome": outcome{Outcome: "selected", OptionID: resp.Outcome.Selected.OptionId}}, nil
}
