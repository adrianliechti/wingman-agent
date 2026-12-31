// Package v1 serves a coding agent that speaks ACP v1, such as `copilot --acp`,
// as an ACP v2 agent. It runs the agent as a subprocess and is its client.
package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	subprocess "github.com/adrianliechti/wingman-agent/internal/process"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type Options struct {
	// Name is what errors call the agent, and its name if it gives none.
	Name string
	Path string
	Args []string
	Dir  string
	Env  []string

	Stderr io.Writer

	// AssumeCapabilities takes an agent that does not say what it can do with
	// sessions, as older versions of Antigravity, to be able to do everything.
	AssumeCapabilities bool
}

type Agent struct {
	conn acp.ClientConnection
	opts Options

	startMu sync.Mutex
	proc    *process
	workers map[*process]struct{} // processes with a session's private MCP configuration

	mu       sync.Mutex
	sessions map[acp.SessionId]*session
}

type session struct {
	// proc has the session open; an agent that was started again has not.
	proc  *process
	setup setupParams
	// replay is the resume request's context while the agent replays the
	// history: the connection takes only updates sent with it as history.
	replay context.Context
	// reopening leaves out a history that nobody asked for.
	reopening bool
	config    []acp.SessionConfigOption
	// mode is the option made of an agent's session modes, for an agent
	// without a config option for them.
	mode *acp.SessionConfigOption
}

type process struct {
	cmd   *exec.Cmd
	stdin io.Closer
	conn  *acp.Connection
	init  initializeResult
	turns atomic.Int32
}

var (
	_ acp.Agent         = (*Agent)(nil)
	_ acp.SessionForker = (*Agent)(nil)
)

func New(opts Options) *Agent {
	if opts.Name == "" {
		opts.Name = "agent"
	}
	return &Agent{opts: opts, sessions: map[acp.SessionId]*session{}}
}

func (a *Agent) SetClientConnection(conn acp.ClientConnection) { a.conn = conn }

func (a *Agent) Close() error {
	a.startMu.Lock()
	p, workers := a.proc, a.workers
	a.proc = nil
	a.workers = nil
	a.startMu.Unlock()
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(worker.stop)
	}
	if p != nil {
		p.stop()
	}
	wg.Wait()
	return nil
}

func (a *Agent) Initialize(ctx context.Context, _ acp.InitializeRequest) (acp.InitializeResponse, error) {
	p, err := a.process(ctx)
	if err != nil {
		return acp.InitializeResponse{}, err
	}
	return p.init.offer(a.opts.Name), nil
}

func (a *Agent) Login(ctx context.Context, params acp.LoginRequest) (acp.LoginResponse, error) {
	p, err := a.process(ctx)
	if err != nil {
		return acp.LoginResponse{}, err
	}
	_, err = acp.SendRequest[json.RawMessage](p.conn, ctx, "authenticate", map[string]any{"methodId": params.MethodId})
	return acp.LoginResponse{}, err
}

// AuthStatus reads the login from how the agent answered a request that needs
// one, as v1 has no request for it. label names the account.
func AuthStatus(err error, label string) acp.AuthStatusResponse {
	if err == nil {
		return acp.AuthStatusResponse{
			State:    acp.AuthStateAuthenticated,
			Accounts: []acp.AuthAccount{{Label: label, Active: new(true)}},
		}
	}
	if refused, ok := errors.AsType[*acp.RequestError](err); ok && refused.Code == acp.CodeAuthRequired {
		return acp.AuthStatusResponse{State: acp.AuthStateUnauthenticated}
	}
	return acp.AuthStatusResponse{State: acp.AuthStateUnknown}
}

func (a *Agent) Logout(ctx context.Context, _ acp.LogoutRequest) (acp.LogoutResponse, error) {
	p, err := a.process(ctx)
	if err != nil {
		return acp.LogoutResponse{}, err
	}
	if p.init.Capabilities.Auth.Logout == nil {
		return acp.LogoutResponse{}, acp.NewMethodNotFound(acp.MethodAuthLogout)
	}
	_, err = acp.SendRequest[json.RawMessage](p.conn, ctx, "logout", map[string]any{})
	return acp.LogoutResponse{}, err
}

// setupParams is what a request that opens a session says of it.
type setupParams struct {
	SessionID             acp.SessionId `json:"sessionId,omitempty"`
	Cwd                   string        `json:"cwd"`
	AdditionalDirectories []string      `json:"additionalDirectories,omitempty"`
	McpServers            []v1McpServer `json:"mcpServers"`
}

func (a *Agent) setup(p *process, id acp.SessionId, cwd string, directories []string, servers []acp.McpServer) (setupParams, error) {
	cwd, directories, err := acp.NormalizeSessionRoots(cwd, directories)
	if err != nil {
		return setupParams{}, err
	}
	if err := acp.ValidateMCPServers(servers, *p.init.offer(a.opts.Name).Capabilities.Session.Mcp); err != nil {
		return setupParams{}, err
	}
	return setupParams{SessionID: id, Cwd: cwd, AdditionalDirectories: directories, McpServers: mcpServers(servers)}, nil
}

// openSession sends a request that opens a session and returns the process that
// has it. An agent that wants a login may have read it only when it started, as
// Copilot does: where the user makes the login in a terminal, the agent is
// started again and the request runs once more.
func (a *Agent) openSession(ctx context.Context, p *process, method string, params setupParams) (v1Session, *process, error) {
	// OpenCode registers MCP servers by name for the whole process. Another
	// chat in the same directory would replace the first chat's credentials.
	// Keep listing and authentication on the shared process.
	name := a.opts.Name
	if info := p.init.Info; info != nil && info.Name != "" {
		name = info.Name
	}
	if len(params.McpServers) > 0 && strings.EqualFold(name, "opencode") {
		worker, err := a.startWorker(ctx, p)
		if err != nil {
			return v1Session{}, nil, err
		}
		resp, err := acp.SendRequest[v1Session](worker.conn, ctx, method, params)
		if err != nil {
			a.releaseWorker(worker)
		}
		return resp, worker, err
	}
	resp, err := acp.SendRequest[v1Session](p.conn, ctx, method, params)
	refused, ok := errors.AsType[*acp.RequestError](err)
	if !ok || refused.Code != acp.CodeAuthRequired || !slices.ContainsFunc(p.init.AuthMethods, v1AuthMethod.inTerminal) || !a.stopIdle(p) {
		return resp, p, err
	}
	next, err := a.process(ctx)
	if err != nil {
		return resp, p, err
	}
	resp, err = acp.SendRequest[v1Session](next.conn, ctx, method, params)
	return resp, next, err
}

func (a *Agent) startWorker(ctx context.Context, parent *process) (*process, error) {
	p, err := a.spawn(ctx)
	if err != nil {
		return nil, err
	}
	a.startMu.Lock()
	if a.proc != parent { // closed or restarted during startup
		a.startMu.Unlock()
		p.stop()
		return nil, io.ErrClosedPipe
	}
	if a.workers == nil {
		a.workers = make(map[*process]struct{})
	}
	a.workers[p] = struct{}{}
	a.startMu.Unlock()
	return p, nil
}

func (a *Agent) releaseWorker(p *process) {
	a.startMu.Lock()
	_, owned := a.workers[p]
	delete(a.workers, p)
	a.startMu.Unlock()
	if owned {
		p.stop()
	}
}

// Restart has the next request start the agent again, unless a turn runs.
func (a *Agent) Restart() {
	a.startMu.Lock()
	p := a.proc
	a.startMu.Unlock()
	if p != nil {
		a.stopIdle(p)
	}
}

// stopIdle stops p unless it runs a turn, and reports whether it did or another
// request had stopped it already.
func (a *Agent) stopIdle(p *process) bool {
	a.startMu.Lock()
	defer a.startMu.Unlock()
	if a.proc != p {
		return true
	}
	if p.turns.Load() > 0 {
		return false
	}
	a.proc = nil
	p.stop()
	return true
}

func (a *Agent) NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	p, err := a.process(ctx)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	setup, err := a.setup(p, "", params.Cwd, params.AdditionalDirectories, params.McpServers)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	resp, p, err := a.openSession(ctx, p, "session/new", setup)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	setup.SessionID = resp.SessionID
	return acp.NewSessionResponse{SessionId: resp.SessionID, ConfigOptions: a.opened(p, setup, resp)}, nil
}

func (a *Agent) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	p, err := a.process(ctx)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	setup, err := a.setup(p, params.SessionId, params.Cwd, params.AdditionalDirectories, params.McpServers)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	config, _, err := a.reopen(ctx, p, setup, params.ReplayFrom != nil)
	return acp.ResumeSessionResponse{ConfigOptions: config}, err
}

// reopen opens a saved session. In v1, session/load always replays the
// history and session/resume, which not every agent has, never does.
func (a *Agent) reopen(ctx context.Context, p *process, setup setupParams, replay bool) ([]acp.SessionConfigOption, *process, error) {
	method := "session/load"
	next := &session{proc: p, setup: setup}
	if replay {
		next.replay = ctx
	} else if p.init.Capabilities.Session.Resume != nil {
		method = "session/resume"
	} else {
		next.reopening = true
	}
	if method == "session/load" && !p.init.Capabilities.LoadSession {
		return nil, nil, acp.NewMethodNotFound(acp.MethodSessionResume)
	}
	a.mu.Lock()
	previous := a.sessions[setup.SessionID]
	a.sessions[setup.SessionID] = next
	a.mu.Unlock()
	resp, p, err := a.openSession(ctx, p, method, setup)
	if err != nil {
		a.mu.Lock()
		if previous != nil {
			a.sessions[setup.SessionID] = previous
		} else {
			delete(a.sessions, setup.SessionID)
		}
		a.mu.Unlock()
		return nil, nil, err
	}
	if previous != nil && previous.proc != p {
		a.releaseWorker(previous.proc)
	}
	return a.opened(p, setup, resp), p, nil
}

// open returns the process that has the session open. It opens the session
// again, with the settings it had, after the agent had to be started again.
func (a *Agent) open(ctx context.Context, id acp.SessionId) (*process, error) {
	a.mu.Lock()
	s := a.sessions[id]
	var before []acp.SessionConfigOption
	if s != nil {
		before = s.config
	}
	a.mu.Unlock()
	if s == nil {
		return nil, acp.SessionNotFound(id)
	}
	a.startMu.Lock()
	_, private := a.workers[s.proc]
	a.startMu.Unlock()
	if private {
		select {
		case <-s.proc.conn.Done():
			a.releaseWorker(s.proc)
		default:
			return s.proc, nil
		}
	}
	p, err := a.process(ctx)
	if err != nil || s.proc == p {
		return p, err
	}
	config, p, err := a.reopen(ctx, p, s.setup, false)
	if err != nil {
		return nil, err
	}
	// The client learns of settings that cannot be restored.
	if err := acp.NotifyConfig(ctx, a.conn, id, before, config); err != nil {
		return nil, err
	}
	return p, a.restore(ctx, id, before, config)
}

func (a *Agent) restore(ctx context.Context, id acp.SessionId, before, now []acp.SessionConfigOption) error {
	for _, old := range before {
		if old.Select == nil || !slices.ContainsFunc(now, func(o acp.SessionConfigOption) bool {
			return o.Select != nil && o.Select.ConfigId == old.Select.ConfigId && o.Select.CurrentValue != old.Select.CurrentValue
		}) {
			continue
		}
		resp, err := a.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: id, ConfigId: old.Select.ConfigId, Value: old.Select.CurrentValue,
		}})
		if err != nil {
			return fmt.Errorf("restore %s after the agent exited: %w", old.Select.Name, err)
		}
		now = resp.ConfigOptions
	}
	return nil
}

func (a *Agent) ForkSession(ctx context.Context, params acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	if params.CursorId != nil {
		return acp.ForkSessionResponse{}, acp.NewInvalidParams(a.opts.Name + " forks whole sessions; cursorId is not supported")
	}
	p, err := a.process(ctx)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	setup, err := a.setup(p, params.SessionId, params.Cwd, params.AdditionalDirectories, params.McpServers)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	resp, p, err := a.openSession(ctx, p, "session/fork", setup)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	setup.SessionID = resp.SessionID
	return acp.ForkSessionResponse{SessionId: resp.SessionID, ConfigOptions: a.opened(p, setup, resp)}, nil
}

func (a *Agent) opened(p *process, setup setupParams, resp v1Session) []acp.SessionConfigOption {
	s := &session{proc: p, setup: setup, mode: resp.modeOption()}
	s.config = s.withModes(configOptions(resp.ConfigOptions))
	a.mu.Lock()
	a.sessions[setup.SessionID] = s
	a.mu.Unlock()
	return s.config
}

// withModes adds the option made of the agent's session modes, if any.
func (s *session) withModes(config []acp.SessionConfigOption) []acp.SessionConfigOption {
	if s.mode == nil {
		return config
	}
	return append(config, *s.mode)
}

func (a *Agent) CloseSession(ctx context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	a.mu.Lock()
	s := a.sessions[params.SessionId]
	delete(a.sessions, params.SessionId)
	a.mu.Unlock()
	if s == nil {
		return acp.CloseSessionResponse{}, nil
	}
	defer a.releaseWorker(s.proc)
	if s.proc.init.Capabilities.Session.Close == nil {
		return acp.CloseSessionResponse{}, nil
	}
	select {
	case <-s.proc.conn.Done():
		return acp.CloseSessionResponse{}, nil
	default:
	}
	_, err := acp.SendRequest[json.RawMessage](s.proc.conn, ctx, "session/close", map[string]any{"sessionId": params.SessionId})
	return acp.CloseSessionResponse{}, err
}

func (a *Agent) ListSessions(ctx context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	if params.Cwd != nil && !filepath.IsAbs(*params.Cwd) {
		return acp.ListSessionsResponse{}, acp.NewInvalidParams("cwd must be absolute")
	}
	p, err := a.process(ctx)
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}
	if p.init.Capabilities.Session.List == nil {
		return acp.ListSessionsResponse{Sessions: []acp.SessionInfo{}}, nil
	}
	resp, err := acp.SendRequest[acp.ListSessionsResponse](p.conn, ctx, "session/list", params)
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
	p, err := a.open(ctx, id)
	if err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	a.mu.Lock()
	s := a.sessions[id]
	if s == nil {
		a.mu.Unlock()
		return acp.SetSessionConfigOptionResponse{}, acp.SessionNotFound(id)
	}
	before, modes := s.config, s.mode != nil && configID == acp.ModeConfigID
	a.mu.Unlock()
	var config []acp.SessionConfigOption
	if modes {
		if _, err := acp.SendRequest[json.RawMessage](p.conn, ctx, "session/set_mode", map[string]any{"sessionId": id, "modeId": value}); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
		a.mu.Lock()
		config = s.setMode(params.ValueId.Value)
		a.mu.Unlock()
	} else {
		resp, err := acp.SendRequest[v1Session](p.conn, ctx, "session/set_config_option", map[string]any{"sessionId": id, "configId": configID, "value": value})
		if err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
		a.mu.Lock()
		config = s.withModes(configOptions(resp.ConfigOptions))
		s.config = config
		a.mu.Unlock()
	}
	if err := acp.NotifyConfig(ctx, a.conn, id, before, config); err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	return acp.SetSessionConfigOptionResponse{ConfigOptions: config}, nil
}

// Prompt turns a cancelled ctx into session/cancel and waits for the turn to end.
func (a *Agent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.TurnResult, error) {
	p, err := a.open(ctx, params.SessionId)
	if err != nil {
		return acp.TurnResult{}, err
	}
	p.turns.Add(1)
	defer p.turns.Add(-1)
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

// process starts the agent again after it exited; its sessions stay on disk.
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

	p, err := a.spawn(ctx)
	if err == nil {
		a.proc = p
	}
	return p, err
}

func (a *Agent) spawn(ctx context.Context) (*process, error) {
	cmd := exec.Command(a.opts.Path, a.opts.Args...)
	cmd.WaitDelay = 2 * time.Second
	subprocess.Hide(cmd)
	cmd.Dir = a.opts.Dir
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
		return nil, fmt.Errorf("start %s: %w", a.opts.Name, err)
	}
	p := &process{cmd: cmd, stdin: stdin, conn: acp.NewConnection(a.handle, stdin, stdout)}

	p.init, err = acp.SendRequest[initializeResult](p.conn, ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]string{"name": "wingman", "version": "0.1.0"},
	})
	if err == nil && p.init.ProtocolVersion != 1 {
		err = fmt.Errorf("ACP v1 is required, agent selected version %d", p.init.ProtocolVersion)
	}
	if err != nil {
		p.stop()
		return nil, fmt.Errorf("initialize %s: %w", a.opts.Name, err)
	}
	if a.opts.AssumeCapabilities {
		p.init.assumeCapabilities()
	}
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

// handle serves the agent, which is offered no file system or terminal.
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
		return acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{ConfigOptions: s.setMode(acp.SessionConfigValueId(u.CurrentModeID))}}, nil, true
	}
	update, ok := sessionUpdate(id, u)
	if ok && update.ConfigOptionUpdate != nil {
		s.config = s.withModes(update.ConfigOptionUpdate.ConfigOptions)
		update.ConfigOptionUpdate.ConfigOptions = s.config
	}
	if s.reopening && update.AvailableCommandsUpdate == nil && update.ConfigOptionUpdate == nil && update.SessionInfoUpdate == nil {
		return acp.SessionUpdate{}, nil, false
	}
	return update, s.replay, ok
}

// setMode notes the mode the agent is in now. Caller holds a.mu.
func (s *session) setMode(id acp.SessionConfigValueId) []acp.SessionConfigOption {
	s.config = withMode(s.config, string(id))
	if s.mode != nil {
		s.mode = &withMode([]acp.SessionConfigOption{*s.mode}, string(id))[0]
	}
	return s.config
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
