package acp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/hostmcp"
	"github.com/adrianliechti/wingman-agent/internal/process"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

// Agent is a coding agent that speaks ACP. It is a subprocess, or it runs in
// this process: either way it is on the other end of one connection, and the
// Agent is its client.
type Agent struct {
	workspace *code.Workspace
	def       code.AgentDef
	// login is what the agent asks of a user who has not logged in yet, and
	// title how it names itself.
	login      string
	logins     []code.LoginMethod
	authStatus bool // the agent can tell whether the user is signed in
	title      string

	cmd           *exec.Cmd
	stdin         *acp.ConnectionWriter
	stdout        io.Closer
	conn          *acp.ClientSideConnection
	closeOnce     sync.Once
	transportOnce sync.Once
	processDone   chan struct{}

	serverDone <-chan struct{}
	serverW    io.Closer
	cleanup    func() error
	steer      func(context.Context, acp.SessionId, []acp.ContentBlock, string) error
	steerKey   string

	caps   acp.SessionCapabilities
	bridge *hostmcp.Bridge // only when a host can share tools with this agent

	uiMu          sync.RWMutex
	ui            code.UI
	updateMu      sync.RWMutex
	updateHandler func(string)
	updatePending map[string]bool
	updateRunning bool

	configMu sync.RWMutex
	// The initial preview is advisory. Once a session exists, prefer the
	// options it actually offered. Defaults are the user's next-session choices.
	config          []acp.SessionConfigOption
	previewCommands []acp.AvailableCommand
	modelDefault    string
	effortDefault   string

	mu       sync.Mutex
	sessions map[string]*sessionState
	pending  map[string][]acp.SessionUpdate
}

var (
	_ acp.Client                   = (*Agent)(nil)
	_ code.Agent                   = (*Agent)(nil)
	_ code.HistorySnapshotProvider = (*Agent)(nil)
	_ code.HistoryVersionProvider  = (*Agent)(nil)
	_ code.LoginAgent              = (*Agent)(nil)
	_ code.HostToolBridge          = (*Agent)(nil)
	_ code.HostContextAgent        = (*Agent)(nil)
)

type sessionState struct {
	id acp.SessionId
	// Installed before publication when notices arrived during session setup.
	initialNotices func()

	mu       sync.Mutex
	messages []harness.Message
	// entities finds the message of an agent's message entity in messages.
	entities map[string]int
	// lastKind and lastID name the message the agent last added to, which a
	// chunk without an ID continues.
	lastKind messageKind
	lastID   acp.MessageId
	usage    harness.Usage
	inflight *turn
	loaded   bool
	host     *sessionHost

	// The lists are replaced as a whole and never changed in place.
	config    []acp.SessionConfigOption
	commands  []acp.AvailableCommand
	title     string
	updatedAt time.Time

	toolCallsMu sync.Mutex
	toolCalls   map[acp.ToolCallId]*toolCall
}

func newSessionState(id acp.SessionId) *sessionState {
	return &sessionState{id: id, toolCalls: map[acp.ToolCallId]*toolCall{}}
}

type turn struct {
	ctx       context.Context
	events    chan *event
	done      chan struct{}
	ready     chan struct{}
	markReady func()
	cancel    context.CancelFunc
	updateMu  sync.Mutex
	// A history load reads snapshots of emitted, so its events only say that something changed.
	replay bool
	// A turn the user started shows the input itself, not the agent's echo of it.
	ignoreUserUpdates bool

	mu      sync.Mutex
	emitted []harness.Message
	// entities finds the message of an agent's message entity in emitted.
	entities map[string]int
	// toolTail says that the last message collects tool calls and results.
	toolTail bool
	// retained says that emitted is part of the session's history now.
	retained  bool
	streamErr error
	host      *hostTurn // protected by sessionState.mu
}

// send drops the message once the turn is finished.
func (t *turn) send(msg harness.Message) {
	select {
	case <-t.done:
		return
	case <-t.ctx.Done():
		return
	default:
	}
	select {
	case t.events <- &event{msg: msg}:
	case <-t.done:
	case <-t.ctx.Done():
	default:
		if t.replay {
			return
		}
		t.mu.Lock()
		t.streamErr = errors.New("ACP session update buffer exhausted; the consumer stopped reading")
		t.mu.Unlock()
		t.cancel()
	}
}

// over reports whether the turn takes no more updates. Caller holds t.updateMu.
func (t *turn) over() bool {
	select {
	case <-t.ctx.Done():
		return true
	case <-t.done:
		return true
	default:
	}
	return t.moved()
}

// moved reports whether the turn's messages are the session's by now.
func (t *turn) moved() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.retained
}

// messages copies what the turn has shown. Only the list is copied under the
// lock: its content is never changed in place, so reading a long history does
// not stall the updates that follow.
func (t *turn) messages() []harness.Message {
	t.mu.Lock()
	emitted := slices.Clone(t.emitted)
	t.mu.Unlock()
	return harness.CloneMessages(emitted)
}

// appendTool adds a tool call or its result to the turn and returns what the
// stream shows of it. Calls and results that follow one another share a
// message.
func (t *turn) appendTool(c harness.Content) harness.Message {
	t.mu.Lock()
	if n := len(t.emitted); n > 0 && t.toolTail {
		t.emitted[n-1].Content = append(t.emitted[n-1].Content, c)
	} else {
		t.emitted = append(t.emitted, harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{c}})
	}
	t.toolTail = true
	t.mu.Unlock()
	return harness.Message{Role: harness.RoleAssistant, Content: harness.CloneContent([]harness.Content{c})}
}

// finalizeTurn makes the turn's messages the session's and frees the session
// for the next turn. It waits for an update that is being applied to the turn.
func (s *sessionState) finalizeTurn(t *turn) {
	t.updateMu.Lock()
	defer t.updateMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight == t {
		s.inflight = nil
	}
	s.retainTurn(t)
}

// Caller holds s.mu and t.updateMu. The message entities keep their indexes,
// so later updates can still address the messages of a replay or a response.
func (s *sessionState) retainTurn(t *turn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retained {
		return
	}
	t.retained = true
	if len(t.entities) > 0 {
		if s.entities == nil {
			s.entities = map[string]int{}
		}
		for key, idx := range t.entities {
			s.entities[key] = len(s.messages) + idx
		}
	}
	s.messages = append(s.messages, t.emitted...)
}

// history copies the session's messages. Like a turn's, only the list is
// copied under the lock.
func (s *sessionState) history() []harness.Message {
	s.mu.Lock()
	messages := slices.Clone(s.messages)
	s.mu.Unlock()
	return harness.CloneMessages(messages)
}

type event struct {
	msg  harness.Message
	err  error
	done bool
}

// How far a live turn's consumer may fall behind before the turn fails; an unread turn must not grow without bound.
const turnEventBacklog = 1 << 14

const initTimeout = 30 * time.Second

// New starts the agent def describes as a subprocess and connects to it.
func New(ctx context.Context, ws *code.Workspace, def code.AgentDef) (*Agent, error) {
	if def.Command == "" {
		return nil, fmt.Errorf("agent %q: empty command", def.Name)
	}

	cwd := ws.RootPath
	cmd := exec.Command(def.Command, def.Args...)
	cmd.WaitDelay = 2 * time.Second
	process.Hide(cmd)
	cmd.Dir = cwd
	cmd.Env = os.Environ()
	for k, v := range def.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stderr = io.Discard

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("agent %q: stdin pipe: %w", def.Name, err)
	}
	// Own stdout so Wait can observe process death while the reader drains
	// final frames, even when a subprocess inherited the output pipe.
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("agent %q: stdout pipe: %w", def.Name, err)
	}
	cmd.Stdout = stdoutWriter
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stdoutWriter.Close()
		return nil, fmt.Errorf("agent %q: start: %w", def.Name, err)
	}
	_ = stdoutWriter.Close()

	a := &Agent{
		workspace:   ws,
		def:         def,
		cmd:         cmd,
		stdin:       acp.NewConnectionWriter(stdin, 0),
		stdout:      stdout,
		processDone: make(chan struct{}),
		sessions:    map[string]*sessionState{},
		pending:     map[string][]acp.SessionUpdate{},
	}
	a.attach(stdout)
	go func() {
		_ = cmd.Wait()
		close(a.processDone)
		// The reader may still be draining the last frames the process wrote.
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-a.conn.Done():
		case <-timer.C:
			a.abortTransport()
		}
	}()
	if err := a.connect(ctx); err != nil {
		a.shutdown()
		return nil, fmt.Errorf("agent %q: initialize: %w", def.Name, err)
	}
	return a, nil
}

// NewInProcess connects to an agent that runs in this process. It is served
// over a pipe, so it sees the same client as a subprocess would.
func NewInProcess(ctx context.Context, ws *code.Workspace, def code.AgentDef, agent acp.Agent, cleanup func() error) (*Agent, error) {
	a, err := newPiped(ctx, ws, def, cleanup, func(out io.Writer, in io.Reader) <-chan struct{} {
		return acp.NewAgentConnection(agent, out, in).Done()
	})
	if err != nil {
		return nil, err
	}
	// Prefer the adapter's direct call when available. It can carry our
	// input ID all the way to the backend.
	if s, ok := agent.(interface {
		Steer(context.Context, acp.SessionId, []acp.ContentBlock, string) error
	}); ok {
		a.steer = s.Steer
	}
	return a, nil
}

// newPiped connects to a peer on the other end of a pair of pipes. serve
// starts the peer on its ends and returns what closes when it has stopped.
func newPiped(
	ctx context.Context,
	ws *code.Workspace,
	def code.AgentDef,
	cleanup func() error,
	serve func(out io.Writer, in io.Reader) <-chan struct{},
) (*Agent, error) {
	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()
	serverWriter := acp.NewConnectionWriter(serverW, 0)

	a := &Agent{
		workspace: ws,
		def:       def,
		stdin:     acp.NewConnectionWriter(clientW, 0),
		stdout:    clientR,
		serverW:   serverWriter,
		cleanup:   cleanup,
		sessions:  map[string]*sessionState{},
		pending:   map[string][]acp.SessionUpdate{},
	}
	a.serverDone = serve(serverWriter, serverR)
	a.attach(clientR)
	a.watchWriter(serverWriter)

	if err := a.connect(ctx); err != nil {
		a.shutdown()
		return nil, fmt.Errorf("agent %q: initialize: %w", def.Name, err)
	}
	return a, nil
}

// attach makes the Agent the client of the peer that writes to in.
func (a *Agent) attach(in io.Reader) {
	a.conn = acp.NewClientSideConnection(a, a.stdin, in)
	a.conn.SetLogger(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelWarn})))
	a.watchWriter(a.stdin)
}

// connect negotiates the protocol and keeps what the agent says of itself.
func (a *Agent) connect(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, initTimeout)
	defer cancel()
	// A peer that never answers does not read a cancellation either.
	stop := context.AfterFunc(ctx, a.abortTransport)
	defer stop()

	resp, err := a.conn.Initialize(ctx, acp.InitializeRequest{
		Info: acp.Implementation{Name: "wingman", Title: new("Wingman"), Version: "0.1.0"},
		Capabilities: &acp.ClientCapabilities{
			Elicitation: &acp.ElicitationCapabilities{Form: &acp.Capability{}},
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var request *acp.RequestError
		if errors.As(err, &request) && request.Code == acp.CodeUnsupportedProtocolVersion {
			return fmt.Errorf("the agent does not speak ACP v%d: %w", acp.ProtocolVersionNumber, err)
		}
		return err
	}
	a.caps = *resp.Capabilities.Session
	if a.steerKey = steeringKey(resp); a.steerKey != "" {
		a.steer = a.steerRemote
	}
	a.login = loginHint(resp.AuthMethods)
	for _, method := range resp.AuthMethods {
		if method.Agent != nil {
			a.logins = append(a.logins, code.LoginMethod{ID: string(method.Agent.MethodId), Name: method.Agent.Name})
		}
	}
	a.authStatus = resp.Capabilities.Auth != nil && resp.Capabilities.Auth.Status != nil
	a.title = agentTitle(resp.Info)
	if a.caps.Options != nil {
		// Previewing must not turn a missing login or a slow model
		// catalog into a connection failure. Setup supplies fresh values.
		preview, cancelPreview := context.WithTimeout(ctx, 3*time.Second)
		options, err := a.conn.SessionOptions(preview, acp.SessionOptionsRequest{Cwd: a.workspace.RootPath})
		cancelPreview()
		if err == nil {
			a.refreshConfig(nil, options.ConfigOptions)
			a.previewCommands = options.AvailableCommands
		}
		return ctx.Err()
	}
	return nil
}

func (a *Agent) Name() string               { return a.def.Name }
func (a *Agent) Workspace() *code.Workspace { return a.workspace }

// What a config option selects. An agent names it by the option's category,
// and one that sets none by the option's ID.
const (
	configMode   = string(acp.SessionConfigOptionCategoryMode)
	configModel  = string(acp.SessionConfigOptionCategoryModel)
	configEffort = string(acp.SessionConfigOptionCategoryThoughtLevel)
)

// selectOption returns the first select among options that selects one of kinds.
func selectOption(options []acp.SessionConfigOption, kinds ...string) *acp.SessionConfigOptionSelect {
	for _, option := range options {
		if option.Select == nil {
			continue
		}
		kind := string(option.Select.ConfigId)
		if category := option.Select.Category; category != nil && *category != "" {
			kind = string(*category)
		}
		if slices.Contains(kinds, kind) {
			return option.Select
		}
	}
	return nil
}

func modelOption(options []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
	return selectOption(options, configModel)
}

func effortOption(options []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
	return selectOption(options, configEffort, acp.EffortConfigID)
}

func modeOption(options []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
	return selectOption(options, configMode)
}

// choices returns the values of a select and the one that is set. option may be nil.
func choices(option *acp.SessionConfigOptionSelect) ([]acp.SessionConfigSelectOption, string) {
	if option == nil {
		return nil, ""
	}
	return acp.ConfigValues(option.Options), string(option.CurrentValue)
}

func (s *sessionState) options() []acp.SessionConfigOption {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

// options returns the config of a session, or of no session: what the agent
// last offered one.
func (a *Agent) options(sessionID string) (options []acp.SessionConfigOption, sess *sessionState) {
	if sess := a.session(sessionID); sess != nil {
		return sess.options(), sess
	}
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	return a.config, nil
}

func (a *Agent) Models(sessionID string) ([]model.Model, string) {
	options, sess := a.options(sessionID)
	values, current := choices(modelOption(options))
	models := make([]model.Model, 0, len(values))
	for _, v := range values {
		models = append(models, model.Model{ID: string(v.Value), Name: v.Name, Description: deref(v.Description)})
	}
	if sess == nil {
		a.configMu.RLock()
		current = cmp.Or(a.modelDefault, current)
		a.configMu.RUnlock()
	}
	return models, current
}

func (a *Agent) SetModel(ctx context.Context, sessionID, id string) error {
	if sess := a.session(sessionID); sess != nil {
		return a.setSessionConfig(ctx, sess, modelOption(sess.options()), id)
	}
	a.configMu.Lock()
	a.modelDefault = id
	a.configMu.Unlock()
	return nil
}

func (a *Agent) Effort(sessionID string) (string, []string) {
	options, sess := a.options(sessionID)
	values, current := choices(effortOption(options))
	levels := make([]string, 0, len(values))
	for _, v := range values {
		levels = append(levels, string(v.Value))
	}
	if sess == nil {
		a.configMu.RLock()
		current = cmp.Or(a.effortDefault, current)
		a.configMu.RUnlock()
	}
	return current, levels
}

func (a *Agent) SetEffort(ctx context.Context, sessionID, value string) error {
	if sess := a.session(sessionID); sess != nil {
		return a.setSessionConfig(ctx, sess, effortOption(sess.options()), value)
	}
	a.configMu.Lock()
	a.effortDefault = value
	a.configMu.Unlock()
	return nil
}

// Modes lists the values of the session's mode option.
func (a *Agent) Modes(sessionID string) ([]code.Mode, string) {
	sess := a.session(sessionID)
	if sess == nil {
		return nil, ""
	}
	values, current := choices(modeOption(sess.options()))
	var modes []code.Mode
	for _, v := range values {
		modes = append(modes, code.Mode{ID: string(v.Value), Name: v.Name, Description: deref(v.Description)})
	}
	return modes, current
}

func (a *Agent) SetMode(ctx context.Context, sessionID, modeID string) error {
	sess := a.session(sessionID)
	if sess == nil {
		return errors.ErrUnsupported
	}
	option := modeOption(sess.options())
	if values, _ := choices(option); len(values) == 0 {
		return errors.ErrUnsupported
	}
	return a.setSessionConfig(ctx, sess, option, modeID)
}

// modeID is the session's current mode, or "" for an agent without modes.
func (s *sessionState) modeID() string {
	_, current := choices(modeOption(s.options()))
	return current
}

func (a *Agent) setSessionConfig(ctx context.Context, sess *sessionState, option *acp.SessionConfigOptionSelect, value string) error {
	if option == nil || option.ConfigId == "" {
		return errors.ErrUnsupported
	}
	resp, err := a.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{
		ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: sess.id,
			ConfigId:  option.ConfigId,
			Value:     acp.SessionConfigValueId(value),
		},
	})
	if err != nil {
		return err
	}
	a.refreshConfig(sess, resp.ConfigOptions)
	return nil
}

// refreshConfig stores the options a session offers. A message without the
// list keeps what is stored.
func (a *Agent) refreshConfig(sess *sessionState, options []acp.SessionConfigOption) {
	if options == nil {
		return
	}
	a.configMu.Lock()
	a.config = options
	a.configMu.Unlock()

	if sess != nil {
		sess.mu.Lock()
		sess.config = options
		sess.mu.Unlock()
	}
}

// The model can change the available effort levels. Preserve that order and
// use the IDs the agent advertised, including implementation-specific IDs.
func (a *Agent) initialConfig() []acp.InitialSessionConfigOption {
	if a.caps.Options == nil {
		return nil
	}
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	var initial []acp.InitialSessionConfigOption
	add := func(option *acp.SessionConfigOptionSelect, value string) {
		if option != nil && option.ConfigId != "" && value != "" {
			initial = append(initial, acp.InitialSessionConfigOption{
				ConfigId: option.ConfigId, ValueId: new(acp.SessionConfigValueId(value)),
			})
		}
	}
	add(modelOption(a.config), a.modelDefault)
	add(effortOption(a.config), a.effortDefault)
	return initial
}

// Apply remaining choices after setup for agents without a preview or
// options that only became available once the session was created.
func (a *Agent) applySessionDefaults(ctx context.Context, sess *sessionState) error {
	a.configMu.RLock()
	modelID, effortID := a.modelDefault, a.effortDefault
	a.configMu.RUnlock()

	if option := modelOption(sess.options()); modelID != "" && (option == nil || modelID != string(option.CurrentValue)) {
		if err := a.setSessionConfig(ctx, sess, option, modelID); err != nil {
			return fmt.Errorf("set default model: %w", err)
		}
	}
	// A model has its own effort levels: read them after the model is set.
	if option := effortOption(sess.options()); effortID != "" && (option == nil || effortID != string(option.CurrentValue)) {
		if err := a.setSessionConfig(ctx, sess, option, effortID); err != nil {
			return fmt.Errorf("set default effort: %w", err)
		}
	}
	return nil
}

// ListSessions lists the sessions of the agent's workspace.
func (a *Agent) ListSessions(ctx context.Context) ([]code.SessionInfo, error) {
	cwd := a.workspace.RootPath
	return a.listSessions(ctx, &cwd)
}

// ListsAllSessions reports whether the agent, asked without a folder, lists
// the sessions of every folder. Only agents known to do so are asked: another
// may answer with its own folder's sessions, or with none.
func (a *Agent) ListsAllSessions() bool {
	return a.def.AllFolders
}

// ListAllSessions lists the sessions of every folder, each with its own.
func (a *Agent) ListAllSessions(ctx context.Context) ([]code.SessionInfo, error) {
	return a.listSessions(ctx, nil)
}

func (a *Agent) listSessions(ctx context.Context, cwd *string) ([]code.SessionInfo, error) {
	var cursor *string
	seen := map[string]bool{}
	var out []code.SessionInfo
	for {
		resp, err := a.conn.ListSessions(ctx, acp.ListSessionsRequest{Cwd: cwd, Cursor: cursor})
		if err != nil {
			return nil, a.loginError(err)
		}
		for _, s := range resp.Sessions {
			info := code.SessionInfo{ID: string(s.SessionId), Dir: s.Cwd, Title: deref(s.Title)}
			if s.UpdatedAt != nil {
				if t, err := time.Parse(time.RFC3339, *s.UpdatedAt); err == nil {
					info.UpdatedAt = t
				}
			}
			if local := a.session(info.ID); local != nil {
				local.mu.Lock()
				if local.title != "" {
					info.Title = local.title
				}
				if !local.updatedAt.IsZero() {
					info.UpdatedAt = local.updatedAt
				}
				local.mu.Unlock()
			}
			out = append(out, info)
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			return out, nil
		}
		if seen[*resp.NextCursor] {
			return nil, fmt.Errorf("agent returned repeated session cursor %q", *resp.NextCursor)
		}
		seen[*resp.NextCursor] = true
		cursor = resp.NextCursor
	}
}

func (a *Agent) NewSession(ctx context.Context) (string, error) {
	sess := newSessionState("")
	servers := a.registerHostTools(sess)
	resp, err := a.conn.NewSession(ctx, acp.NewSessionRequest{
		Cwd: a.workspace.RootPath, ConfigOptions: a.initialConfig(), McpServers: servers,
	})
	if err != nil {
		sess.revokeHostTools()
		return "", a.loginError(err)
	}
	if resp.SessionId == "" {
		sess.revokeHostTools()
		return "", errors.New("ACP agent returned an empty session ID")
	}

	id := string(resp.SessionId)
	sess.id = resp.SessionId
	sess.loaded = true
	a.applySetup(sess, resp.ConfigOptions, resp.AvailableCommands)
	a.mu.Lock()
	if a.sessions[id] != nil {
		// A new chat cannot take over the previous chat's callbacks or
		// leave an unreachable MCP registration behind.
		a.mu.Unlock()
		sess.revokeHostTools()
		return "", errors.New("ACP agent reused an open session ID")
	}
	// What the agent reported of the session before the host knew it is
	// newer than its answer.
	a.applyPendingLocked(id, sess)
	a.sessions[id] = sess
	a.mu.Unlock()
	if sess.initialNotices != nil {
		sess.initialNotices()
	}
	if err := a.applySessionDefaults(ctx, sess); err != nil {
		sess.revokeHostTools()
		a.mu.Lock()
		delete(a.sessions, id)
		a.mu.Unlock()
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_, _ = a.conn.CloseSession(closeCtx, acp.CloseSessionRequest{SessionId: sess.id})
		cancel()
		return "", err
	}
	return id, nil
}

// applySetup stores what the answer to session/new or session/resume says of
// the session. The answer's commands replace the ones the host holds.
func (a *Agent) applySetup(sess *sessionState, options []acp.SessionConfigOption, commands []acp.AvailableCommand) {
	a.refreshConfig(sess, options)
	sess.mu.Lock()
	sess.commands = commands
	sess.mu.Unlock()
}

// loginHint is what an agent asks of a user who has not logged in, from the
// first login method it offers: its description, else its name.
func loginHint(methods []acp.AuthMethod) string {
	for _, method := range methods {
		switch {
		case method.Agent != nil:
			return cmp.Or(deref(method.Agent.Description), method.Agent.Name)
		case method.Terminal != nil:
			return cmp.Or(deref(method.Terminal.Description), method.Terminal.Name)
		}
	}
	return ""
}

// agentTitle is how an agent names itself.
func agentTitle(info acp.Implementation) string {
	return cmp.Or(deref(info.Title), info.Name)
}

// loginError tells a user who has not logged in to the agent how to, where
// the agent only answers "authentication required".
func (a *Agent) loginError(err error) error {
	var request *acp.RequestError
	if !errors.As(err, &request) || request.Code != acp.CodeAuthRequired {
		return err
	}
	name := cmp.Or(a.title, a.def.Name, "The agent")
	return &code.LoginError{
		Message: fmt.Sprintf("%s needs you to log in: %s", name, cmp.Or(a.login, err.Error())),
		Methods: a.logins,
		Err:     err,
	}
}

func (a *Agent) MissingLogin(ctx context.Context) ([]code.LoginMethod, error) {
	if !a.authStatus || len(a.logins) == 0 {
		return nil, nil
	}
	status, err := a.conn.AuthStatus(ctx, acp.AuthStatusRequest{})
	if err != nil || status.State != acp.AuthStateUnauthenticated {
		return nil, err
	}
	return a.logins, nil
}

// Login has the agent carry out one of the logins it offers.
func (a *Agent) Login(ctx context.Context, methodID string) error {
	if !slices.ContainsFunc(a.logins, func(m code.LoginMethod) bool { return m.ID == methodID }) {
		return fmt.Errorf("unknown login method %q", methodID)
	}
	_, err := a.conn.Login(ctx, acp.LoginRequest{MethodId: acp.AuthMethodId(methodID)})
	if failed, ok := errors.AsType[*acp.RequestError](err); ok && failed.Code == acp.CodeAuthRequired {
		return errors.New(failed.Message)
	}
	return err
}

// notFound tells a session the agent does not have, which it answers with
// "resource not found", from other failures to load one.
func notFound(err error, id string) error {
	var request *acp.RequestError
	if errors.As(err, &request) && request.Code == acp.CodeResourceNotFound {
		return fmt.Errorf("%w: %s", code.ErrSessionNotFound, id)
	}
	return err
}

func (a *Agent) LoadSession(ctx context.Context, id string) error {
	var ferr error
	for _, err := range a.loadSessionStream(ctx, id, false) {
		if err != nil {
			ferr = err
		}
	}
	return ferr
}

func (a *Agent) LoadSessionStream(ctx context.Context, id string) iter.Seq2[[]harness.Message, error] {
	return a.loadSessionStream(ctx, id, true)
}

// loadSessionStream resumes a session and has the agent replay its history.
// With snapshots it yields the history as it grows, and always the whole of
// it last.
func (a *Agent) loadSessionStream(ctx context.Context, id string, snapshots bool) iter.Seq2[[]harness.Message, error] {
	return func(yield func([]harness.Message, error) bool) {
		a.mu.Lock()
		sess, exists := a.sessions[id]
		if !exists {
			sess = newSessionState(acp.SessionId(id))
			a.applyPendingLocked(id, sess)
			a.sessions[id] = sess
		}
		a.mu.Unlock()

		if sess.initialNotices != nil {
			sess.initialNotices()
		}
		loadCtx, cancel := context.WithCancel(ctx)
		t := &turn{
			ctx:    loadCtx,
			events: make(chan *event, 1),
			done:   make(chan struct{}),
			cancel: cancel,
			replay: true,
		}
		sess.mu.Lock()
		if sess.loaded {
			sess.mu.Unlock()
			cancel()
			yield(sess.history(), nil)
			return
		}
		if sess.inflight != nil {
			sess.mu.Unlock()
			cancel()
			yield(nil, fmt.Errorf("session %s is busy", id))
			return
		}
		sess.inflight = t
		sess.mu.Unlock()

		servers := a.registerHostTools(sess)
		rpcCtx, cancelRPC := context.WithCancel(context.WithoutCancel(loadCtx))
		responseDone := make(chan struct{})
		cleanupDone := a.drainTurn(t, sess.id, responseDone, cancelRPC, false)
		ok := false
		defer func() {
			close(t.done)
			cancel()
			<-cleanupDone
			sess.toolCallsMu.Lock()
			clear(sess.toolCalls)
			sess.toolCallsMu.Unlock()
			if !ok {
				// Revoke before a retry can register another server.
				sess.revokeHostTools()
			}
			sess.mu.Lock()
			if sess.inflight == t {
				sess.inflight = nil
			}
			sess.mu.Unlock()
			if !ok && !exists {
				a.mu.Lock()
				if a.sessions[id] == sess {
					delete(a.sessions, id)
				}
				a.mu.Unlock()
			}
		}()

		loadErrCh := make(chan error, 1)
		go func() {
			defer close(responseDone)
			defer cancelRPC()
			resp, err := a.conn.ResumeSession(rpcCtx, acp.ResumeSessionRequest{
				SessionId:  acp.SessionId(id),
				Cwd:        a.workspace.RootPath,
				McpServers: servers,
				ReplayFrom: &acp.ReplayFrom{Start: &acp.ReplayFromStart{}},
			})
			if err == nil {
				a.applySetup(sess, resp.ConfigOptions, resp.AvailableCommands)
			}
			loadErrCh <- notFound(a.loginError(err), id)
		}()

		for {
			select {
			case <-loadCtx.Done():
				t.mu.Lock()
				err := t.streamErr
				t.mu.Unlock()
				if err == nil {
					err = loadCtx.Err()
				}
				yield(nil, err)
				return
			case err := <-loadErrCh:
				if err != nil {
					yield(nil, err)
					return
				}
				// The replay becomes the session's history before the turn
				// ends, so that what the agent reports next is added to it.
				t.updateMu.Lock()
				sess.mu.Lock()
				sess.inflight = nil
				sess.retainTurn(t)
				sess.loaded = true
				sess.mu.Unlock()
				t.updateMu.Unlock()
				ok = true
				yield(sess.history(), nil)
				return
			case ev := <-t.events:
				if ev.done {
					if ev.err != nil {
						yield(nil, ev.err)
						return
					}
					continue
				}
				if !snapshots {
					continue
				}
				if !yield(t.messages(), nil) {
					return
				}
			}
		}
	}
}

func (a *Agent) SupportsDelete() bool {
	return a.caps.Delete != nil
}

func (a *Agent) DeleteSession(ctx context.Context, id string) error {
	if !a.SupportsDelete() {
		return errors.ErrUnsupported
	}
	_, err := a.conn.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: acp.SessionId(id)})
	if errors.Is(notFound(err, id), code.ErrSessionNotFound) {
		err = nil // Deletion is idempotent when the agent already removed it.
	}
	if err == nil {
		a.mu.Lock()
		sess := a.sessions[id]
		delete(a.sessions, id)
		a.mu.Unlock()
		if sess != nil {
			sess.revokeHostTools()
		}
	}
	return err
}

func (a *Agent) Messages(id string) []harness.Message {
	if sess := a.session(id); sess != nil {
		return sess.history()
	}
	return nil
}

func (a *Agent) HistorySnapshot(id string) code.HistorySnapshot {
	return code.HistorySnapshot{Messages: a.Messages(id)}
}

func (a *Agent) HistoryVersion(id string) code.HistoryVersion {
	return readSession(a, id, func(s *sessionState) code.HistoryVersion {
		return code.HistoryVersion{MessageCount: len(s.messages)}
	})
}

// Commands lists the slash commands the session's agent offers.
func (a *Agent) Commands(id string) []code.Command {
	available := a.previewCommands
	if id != "" {
		available = readSession(a, id, func(s *sessionState) []acp.AvailableCommand { return s.commands })
	}
	var commands []code.Command
	for _, c := range available {
		// A name with white space in it cannot be typed as a command.
		if c.Name == "" || strings.ContainsAny(c.Name, " \t\n\r") {
			continue
		}
		command := code.Command{Name: c.Name, Description: c.Description}
		if c.Input != nil && c.Input.Text != nil {
			command.InputHint = c.Input.Text.Hint
		}
		commands = append(commands, command)
	}
	return commands
}

func (a *Agent) Usage(id string) harness.Usage {
	return readSession(a, id, func(s *sessionState) harness.Usage { return s.usage })
}

// readSession runs fn under the session lock, or returns the zero value when
// the session is unknown.
func readSession[T any](a *Agent, id string, fn func(*sessionState) T) T {
	sess := a.session(id)
	if sess == nil {
		var zero T
		return zero
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return fn(sess)
}

func (a *Agent) session(id string) *sessionState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

func (a *Agent) Send(ctx context.Context, id string, input []harness.Content) (iter.Seq2[harness.Message, error], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(input) == 0 {
		return nil, code.ErrEmptyInput
	}
	// A backend's slash commands can require a single unmodified prompt.
	shareTools := a.bridge != nil && !code.IsAgentCommand(a, id, input[0].Text)
	// The external agent reads attached context with the input.
	input = harness.ContextContent(harness.InputContextFromContext(ctx), harness.CloneContent(input))
	a.mu.Lock()
	sess, ok := a.sessions[id]
	a.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("session %s not found; call NewSession first", id)
	}

	sendCtx, cancel := context.WithCancel(ctx)
	t := &turn{
		ctx:               sendCtx,
		events:            make(chan *event, turnEventBacklog),
		done:              make(chan struct{}),
		cancel:            cancel,
		ignoreUserUpdates: true,
	}
	if a.steer != nil {
		t.ready = make(chan struct{})
		t.markReady = sync.OnceFunc(func() { close(t.ready) })
	}
	inputID := harness.InputIDFromContext(ctx)
	sess.mu.Lock()
	if sess.inflight != nil {
		sess.mu.Unlock()
		cancel()
		return nil, code.ErrTurnInProgress
	}
	sess.inflight = t
	sess.lastKind = ""
	shown := len(sess.messages)
	sess.messages = append(sess.messages, harness.Message{
		Role:    harness.RoleUser,
		InputID: inputID,
		Content: input,
	})
	sess.mu.Unlock()

	// Keep the original request alive through session/cancel. The turn's idle
	// state is the fence after the final notifications for this turn.
	rpcCtx, cancelRPC := context.WithCancel(context.WithoutCancel(sendCtx))
	responseDone := make(chan struct{})
	cleanupDone := a.drainTurn(t, sess.id, responseDone, cancelRPC, true)
	go func() {
		defer cancelRPC()
		prompt := input
		if shareTools {
			prompt = sess.shareHostTools(t, input)
		}
		request := acp.PromptRequest{SessionId: sess.id, Prompt: acp.ContentToBlocks(prompt)}
		if inputID != "" {
			// The agent tells a repeated request from a new prompt by its key.
			request.IdempotencyKey = &inputID
		}
		result, err := a.conn.Prompt(rpcCtx, request, func(messageID acp.MessageId) {
			// The agent's name for the input shown above: an echo that comes
			// after the turn changes that message and adds no second one.
			sess.mu.Lock()
			if sess.entities == nil {
				sess.entities = map[string]int{}
			}
			sess.entities[entityKey(userMessage, messageID)] = shown
			sess.mu.Unlock()
			if t.markReady != nil {
				t.markReady()
			}
		})
		sess.endHostTurn(t)
		var refused *acp.RequestError
		switch {
		case err == nil && result.StopReason == acp.StopReasonCancelled:
			err = context.Canceled
		case err == nil:
			err = stopReasonError(result.StopReason)
		case errors.As(err, &refused) && refused.Code == acp.CodeRequestCancelled:
			// The agent gave the turn up before it took the prompt.
			err = context.Canceled
		default:
			err = a.loginError(err)
		}

		if result.Usage != nil {
			sess.mu.Lock()
			lastInputTokens := sess.usage.LastInputTokens
			contextWindow := sess.usage.ContextWindow
			usage := usageFromACP(result.Usage)
			usage.LastInputTokens = lastInputTokens
			usage.ContextWindow = contextWindow
			sess.usage = usage
			sess.mu.Unlock()
		}
		close(responseDone)
		select {
		case t.events <- &event{done: true, err: err}:
		case <-t.done:
		}
	}()

	return func(yield func(harness.Message, error) bool) {
		defer func() {
			cancel()
			close(t.done)
			<-cleanupDone
			sess.finalizeTurn(t)
		}()
		flushCancelled := func() bool {
			t.updateMu.Lock()
			defer t.updateMu.Unlock()
			for _, msg := range sess.cancelOutstandingToolCalls(a, t) {
				if !yield(msg, nil) {
					return false
				}
			}
			return true
		}
		// Retry waiting input on the stream consumer, in sequence with messages.
		// The ACP reader must stay free to process the steering response.
		ready := t.ready
		for {
			select {
			case <-ready:
				ready = nil
				harness.EmitStreamEvent(ctx, harness.StreamEventReady)
			case <-sendCtx.Done():
				if flushCancelled() {
					t.mu.Lock()
					err := t.streamErr
					t.mu.Unlock()
					if err == nil {
						err = sendCtx.Err()
					}
					yield(harness.Message{}, err)
				}
				return
			case ev := <-t.events:
				if ev.done {
					// A silent turn may finish before the select takes the
					// acceptance signal. Resolve waiting corrections once.
					if ready != nil && ev.err == nil && sendCtx.Err() == nil {
						harness.EmitStreamEvent(ctx, harness.StreamEventReady)
					}
					if !flushCancelled() {
						return
					}
					err := ev.err
					if sendCtx.Err() != nil {
						t.mu.Lock()
						err = t.streamErr
						t.mu.Unlock()
						if err == nil {
							err = sendCtx.Err()
						}
					}
					if err != nil {
						yield(harness.Message{}, err)
					}
					return
				}
				if !yield(ev.msg, nil) {
					return
				}
			}
		}
	}, nil
}

// stopReasonError reports a turn cut short; end_turn and cancelled are the caller's.
func stopReasonError(reason acp.StopReason) error {
	switch reason {
	case acp.StopReasonRefusal:
		return errors.New("the agent refused to continue this turn")
	case acp.StopReasonMaxTokens:
		return errors.New("the agent stopped: output token limit reached")
	case acp.StopReasonMaxTurnRequests:
		return errors.New("the agent stopped: maximum requests per turn reached")
	case acp.StopReasonEndTurn, acp.StopReasonCancelled:
		return nil
	default:
		return fmt.Errorf("agent returned an invalid stop reason %q", reason)
	}
}

func usageFromACP(usage *acp.Usage) harness.Usage {
	if usage == nil {
		return harness.Usage{}
	}
	cacheRead := optionalACPTokenCount(usage.CachedReadTokens)
	cacheCreation := optionalACPTokenCount(usage.CachedWriteTokens)
	reasoning := optionalACPTokenCount(usage.ThoughtTokens)
	return harness.Usage{
		InputTokens:              tokenCount64(usage.InputTokens) + cacheRead + cacheCreation,
		OutputTokens:             tokenCount64(usage.OutputTokens) + reasoning,
		ReasoningTokens:          reasoning,
		CacheReadInputTokens:     cacheRead,
		CacheCreationInputTokens: cacheCreation,
	}
}

func optionalACPTokenCount(value *int64) int64 {
	if value == nil {
		return 0
	}
	return tokenCount64(*value)
}

func tokenCount64(value int64) int64 {
	return int64(max(value, 0))
}

func (a *Agent) cancelPrompt(id acp.SessionId) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = acp.Call(ctx, func() (struct{}, error) {
		return struct{}{}, a.conn.Cancel(ctx, acp.CancelNotification{SessionId: id})
	})
}

func (a *Agent) TurnFeatures(string) code.TurnFeatures {
	return code.TurnFeatures{Steer: a.steer != nil}
}

func steeringKey(resp acp.InitializeResponse) string {
	if ext, ok := resp.Meta[acp.SteeringMetaKey].(acp.Meta); ok && ext["supported"] == true {
		return acp.SteeringMetaKey
	}
	steering, _ := resp.Meta["steering"].(acp.Meta)
	if steering["supported"] != true {
		return ""
	}
	// Older codex-acp versions advertised steering but could start a turn
	// outside the host's prompt lifecycle if the active turn just ended.
	if resp.Info.Name == "@agentclientprotocol/codex-acp" {
		var major, minor int
		_, err := fmt.Sscanf(strings.TrimPrefix(resp.Info.Version, "v"), "%d.%d", &major, &minor)
		if err != nil || major < 2 || major == 2 && minor < 4 {
			return ""
		}
	}
	return "steering"
}

// steerRemote uses the advertised ACP extension. Only the original prompt
// owns the session's idle notification, so leave any new turn to TurnManager.
func (a *Agent) steerRemote(ctx context.Context, id acp.SessionId, prompt []acp.ContentBlock, _ string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result, err := acp.SendRequest[acp.SteeringResponse](a.conn.Connection(), ctx, acp.MethodSessionSteering, acp.PromptRequest{
		SessionId: id, Prompt: prompt,
		Meta: acp.Meta{a.steerKey: acp.Meta{"idleBehavior": "promptRequired"}},
	})
	if err != nil {
		if rpc, ok := errors.AsType[*acp.RequestError](err); ok && rpc.Code == acp.CodeMethodNotFound {
			return code.ErrTurnNotSteerable
		}
		return err
	}
	switch result.Outcome {
	case "injected", "startedNewTurn":
		// Even a peer that ignored idleBehavior has taken the message.
		return nil
	case "promptRequired":
		return code.ErrTurnNotSteerable
	case "failed":
		return errors.New("the ACP agent could not steer the turn")
	default:
		return fmt.Errorf("unknown ACP steering outcome %q", result.Outcome)
	}
}

func (a *Agent) Steer(ctx context.Context, id string, input code.TurnInput) error {
	if a.steer == nil {
		return code.ErrNoActiveTurn
	}
	sess := a.session(id)
	if sess == nil {
		return fmt.Errorf("session %s not found", id)
	}
	sess.mu.Lock()
	t := sess.inflight
	sess.mu.Unlock()
	if t == nil {
		return code.ErrNoActiveTurn
	}
	// A correction may arrive before the prompt has even left our process.
	// Hold it until the peer reports a running turn or acknowledges the prompt.
	if t.ready != nil {
		select {
		case <-t.ready:
		default:
			return code.ErrNoActiveTurn
		}
	}
	input.Content = harness.CloneContent(input.Content)
	if err := a.steer(ctx, sess.id, acp.ContentToBlocks(input.Content), input.ID); err != nil {
		if t.ready != nil && errors.Is(err, code.ErrNoActiveTurn) {
			// The backend already accepted this prompt, so a missing
			// turn now means it ended or is waiting for a plan decision.
			return code.ErrTurnNotSteerable
		}
		return err
	}
	sess.mu.Lock()
	steered := harness.Message{Role: harness.RoleUser, Content: input.Content, InputID: input.ID}
	if sess.inflight == t {
		t.mu.Lock()
		t.emitted = append(t.emitted, steered)
		t.toolTail = false
		t.mu.Unlock()
	} else {
		// The backend accepted the steer at the turn boundary, after our stream
		// finalized. Keep the accepted user input visible without retrying it.
		sess.messages = append(sess.messages, steered)
	}
	sess.mu.Unlock()
	return nil
}

func (a *Agent) Cancel(id string) {
	sess := a.session(id)
	if sess == nil {
		return
	}
	sess.mu.Lock()
	t := sess.inflight
	sess.mu.Unlock()
	if t != nil {
		t.cancel()
	}
}

func (a *Agent) Close() error {
	// An agent that never started has nothing to close.
	if a == nil {
		return nil
	}
	a.shutdown()
	return nil
}

func (a *Agent) shutdown() {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		sessions := make([]*sessionState, 0, len(a.sessions))
		for _, sess := range a.sessions {
			sessions = append(sessions, sess)
			sess.mu.Lock()
			if sess.inflight != nil {
				sess.inflight.cancel()
			}
			sess.mu.Unlock()
		}
		a.mu.Unlock()

		if a.bridge != nil {
			for _, sess := range sessions {
				sess.revokeHostTools()
			}
			a.bridge.Close()
		}
		if a.conn != nil && len(sessions) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			for _, sess := range sessions {
				if ctx.Err() != nil {
					break
				}
				_, _ = acp.Call(ctx, func() (acp.CloseSessionResponse, error) {
					return a.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: sess.id})
				})
			}
		}

		a.abortTransport()

		if a.serverDone != nil {
			select {
			case <-a.serverDone:
			case <-time.After(2 * time.Second):
			}
		}
		if a.serverW != nil {
			_ = a.serverW.Close()
		}
		if a.cleanup != nil {
			_ = a.cleanup()
		}

		if a.cmd == nil || a.cmd.Process == nil {
			return
		}
		select {
		case <-a.processDone:
		case <-time.After(2 * time.Second):
			_ = a.cmd.Process.Kill()
			<-a.processDone
		}
	})
}

func (a *Agent) SetUI(ui code.UI) {
	a.uiMu.Lock()
	a.ui = ui
	a.uiMu.Unlock()
}

func (a *Agent) currentUI() code.UI {
	a.uiMu.RLock()
	defer a.uiMu.RUnlock()
	return a.ui
}

func (a *Agent) SetSessionUpdateHandler(handler func(string)) {
	a.updateMu.Lock()
	a.updateHandler = handler
	a.updateMu.Unlock()
}

func (a *Agent) workspaceRoot() string {
	if a.workspace == nil {
		return ""
	}
	return a.workspace.RootPath
}

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
