package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/rogpeppe/go-internal/lockedfile"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

// AgentConnection serves an Agent to one client over ACP v2.
type AgentConnection struct {
	agent Agent
	rpc   *Connection
	ctx   context.Context

	mu           sync.Mutex
	sessions     map[SessionId]*agentSession
	capabilities SessionCapabilities
	authReady    <-chan struct{}
	agentName    string
	authMethods  []AuthMethod
	initialized  bool
	initializing bool
	used         bool

	// previousPrompt is closed once the previous prompt or steering
	// request has taken its place in its session's queue. Only the reading
	// goroutine touches it.
	previousPrompt <-chan struct{}
}

// sessionView is the state that a replay can replace. Keep the previous
// view until the marker so a failed replay cannot corrupt live updates.
type sessionView struct {
	info             SessionInfoUpdate
	config           []SessionConfigOption
	commands         []AvailableCommand
	lastConfig       []byte
	reportedEntities map[string]bool
	lastAnchor       CursorAnchor
	latestCursor     string
	cursors          map[string]forkCursor
	toolStatuses     map[ToolCallId]ToolCallStatus
	lastKind         string
	lastMessage      MessageId
}

type agentSession struct {
	sessionView
	draft                                 bool // no turn yet, may be absent from the backend's index
	ready, closed                         bool
	restoring, replaying, inactiveRestore bool
	closing                               chan struct{}
	closeErr                              error
	workspace                             []byte
	cwd                                   string
	replayMessage                         int
	replaySequence                        uint64
	afterReplay                           []SessionUpdate
	receipts                              map[string]MessageId
	ctx                                   context.Context
	cancel                                context.CancelFunc
	requests                              sync.WaitGroup
	settings                              PromptGate
	tokens                                *TokenCounts
	setup                                 <-chan struct{}
	deferred                              []SessionUpdate
	forking                               int
	turn                                  *agentTurn
	pending                               []*agentTurn
	keyed                                 map[string]*agentTurn
	interactions                          int
	cancelledThrough                      uint64
	closedThrough                         uint64
}

type agentTurn struct {
	interactions   sync.WaitGroup
	lastSteer      <-chan struct{}
	start          chan struct{}
	accept         func(string)
	ctx            context.Context
	cancel         context.CancelFunc
	accepted       chan struct{}
	done           chan struct{}
	mu             sync.Mutex
	sealed         bool
	messageID      MessageId
	sequence       uint64
	acknowledged   <-chan struct{}
	result         TurnResult
	err            error
	reportedTokens bool // guarded by AgentConnection.mu
}

// promptOrder keeps prompts in the order they arrived although their
// handlers run concurrently.
type promptOrder struct {
	previous   <-chan struct{}
	registered func()
}

type promptOrderKey struct{}

// NewAgentConnection serves agent to the client that writes to in and reads
// from out.
func NewAgentConnection(agent Agent, out io.Writer, in io.Reader) *AgentConnection {
	ctx, cancel := context.WithCancel(context.Background())
	c := &AgentConnection{agent: agent, ctx: ctx, sessions: map[SessionId]*agentSession{}}
	c.rpc = newConnection(out, in)
	c.rpc.handler = c.dispatch
	c.rpc.accept = c.accept
	agent.SetClientConnection(c)
	c.rpc.start()
	go func() { <-c.rpc.Done(); cancel() }()
	return c
}

func (c *AgentConnection) Done() <-chan struct{} { return c.rpc.Done() }

func (c *AgentConnection) SetLogger(logger *slog.Logger) { c.rpc.SetLogger(logger) }

func (c *AgentConnection) accept(ctx context.Context, method string) context.Context {
	if method != MethodSessionPrompt && method != MethodSessionSteering || Arrival(ctx) == 0 {
		return ctx
	}
	registered := make(chan struct{})
	done := sync.OnceFunc(func() { close(registered) })
	// A request that is cancelled while it waits for earlier notifications is
	// answered without its handler, so it never takes a place. Its context
	// ends then, and the prompts after it must not wait for it.
	stop := context.AfterFunc(ctx, done)
	order := &promptOrder{previous: c.previousPrompt, registered: func() { stop(); done() }}
	c.previousPrompt = registered
	return context.WithValue(ctx, promptOrderKey{}, order)
}

func (c *AgentConnection) dispatch(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if order, ok := ctx.Value(promptOrderKey{}).(*promptOrder); ok {
		if order.previous != nil {
			select {
			case <-order.previous:
			case <-c.ctx.Done():
				return nil, c.ctx.Err()
			}
		}
		defer order.registered()
	}
	// Methods that return a result must never be invoked as notifications:
	// a malformed frame must not create or delete a session.
	if d, ok := ctx.Value(deliveryKey{}).(*delivery); ok && (!strings.HasPrefix(method, "_") || method == MethodSessionSteering) {
		if d.notification != 0 && method != MethodSessionCancel {
			return nil, nil
		}
		if d.notification == 0 && method == MethodSessionCancel {
			return nil, NewMethodNotFound(method)
		}
	}
	return c.handle(ctx, method, raw)
}

func registerPrompt(ctx context.Context) {
	if order, ok := ctx.Value(promptOrderKey{}).(*promptOrder); ok {
		order.registered()
	}
}

func decodeRequest[T any](raw json.RawMessage) (T, error) {
	var p T
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	if err := decodeParams(raw, &p); err != nil {
		return p, NewInvalidParams(map[string]any{"error": err.Error()})
	}
	return p, nil
}

// decodeParams decodes the params of a request. A _meta that is not an
// object counts as left out.
func decodeParams[T any](raw json.RawMessage, p *T) error {
	err := json.Unmarshal(raw, p)
	if err == nil {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return err
	}
	if meta := bytes.TrimSpace(fields["_meta"]); len(meta) == 0 || meta[0] == '{' {
		return err
	}
	delete(fields, "_meta")
	cleaned, marshalErr := json.Marshal(fields)
	if marshalErr != nil {
		return err
	}
	*p = *new(T)
	return json.Unmarshal(cleaned, p)
}

func callRequest[P, R any](ctx context.Context, raw json.RawMessage, call func(context.Context, P) (R, error)) (R, error) {
	request, err := decodeRequest[P](raw)
	if err != nil {
		var zero R
		return zero, err
	}
	return call(ctx, request)
}

func (c *AgentConnection) handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	c.mu.Lock()
	initialized := c.initialized && !c.initializing
	if initialized && method != MethodInitialize {
		c.used = true
	}
	c.mu.Unlock()
	if method != MethodInitialize && !initialized {
		return nil, &RequestError{Code: CodeInvalidRequest, Message: "Initialize the connection first"}
	}
	switch method {
	case MethodInitialize:
		return c.initialize(ctx, raw)
	case MethodSessionOptions:
		return c.sessionOptions(ctx, raw)
	case MethodSessionSetTitle:
		return c.setTitle(ctx, raw)
	case MethodSessionNew, MethodSessionResume, MethodSessionFork:
		if method == MethodSessionFork && c.capabilities.Fork == nil {
			return nil, NewMethodNotFound(method)
		}
		return c.setup(ctx, method, raw)
	case MethodSessionPrompt, MethodSessionSteering:
		steerer, ok := c.agent.(SessionSteerer)
		if method == MethodSessionSteering && !ok {
			registerPrompt(ctx)
			return c.extension(ctx, method, raw)
		}
		p, err := decodeRequest[PromptRequest](raw)
		if err != nil {
			return nil, err
		}
		if p.SessionId == "" {
			return nil, NewInvalidParams("sessionId is required")
		}
		if len(p.Prompt) == 0 {
			return nil, NewInvalidParams(map[string]any{"reason": "prompt must not be empty"})
		}
		prompt := c.capabilities.Prompt
		for _, block := range p.Prompt {
			if block.Text == nil && block.Image == nil && block.Resource == nil && block.ResourceLink == nil {
				return nil, NewInvalidParams(map[string]any{"reason": "unsupported prompt content"})
			}
			if block.Image != nil && (prompt == nil || prompt.Image == nil) || block.Resource != nil && (prompt == nil || prompt.EmbeddedContext == nil) {
				return nil, NewInvalidParams(map[string]any{"reason": "prompt content was not advertised"})
			}
		}
		if method == MethodSessionSteering {
			return c.steer(ctx, steerer, p)
		}
		var key string
		if p.IdempotencyKey != nil {
			key = *p.IdempotencyKey
			if key == "" || utf8.RuneCountInString(key) > 255 {
				return nil, NewInvalidParams("idempotencyKey must contain 1 to 255 characters")
			}
		}
		return c.prompt(ctx, p, key)
	case MethodSessionCancel:
		p, err := decodeRequest[CancelNotification](raw)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		s := c.sessions[p.SessionId]
		if s == nil || !s.ready || s.closed {
			return nil, nil
		}
		s.cancelledThrough = max(s.cancelledThrough, Arrival(ctx))
		for _, pending := range s.pending {
			if pending.sequence <= s.cancelledThrough {
				pending.cancel()
			}
		}
		if s.turn != nil && s.turn.sequence <= s.cancelledThrough {
			s.turn.cancel()
		}
		return nil, nil
	case MethodSessionClose:
		p, err := decodeRequest[CloseSessionRequest](raw)
		if err != nil {
			return nil, err
		}
		if p.SessionId == "" {
			return nil, NewInvalidParams("sessionId is required")
		}
		return CloseSessionResponse{}, c.closeSession(ctx, p.SessionId, nil)
	case MethodSessionList:
		return callRequest(ctx, raw, c.listSessions)
	case MethodSessionDelete:
		p, err := decodeRequest[DeleteSessionRequest](raw)
		if err != nil {
			return nil, err
		}
		deleter, ok := c.agent.(SessionDeleter)
		if !ok || c.capabilities.Delete == nil {
			return nil, NewMethodNotFound(method)
		}
		if p.SessionId == "" {
			return nil, NewInvalidParams("sessionId is required")
		}
		err = c.closeSession(ctx, p.SessionId, func() error { _, err := deleter.DeleteSession(ctx, p); return err })
		return DeleteSessionResponse{}, err
	case MethodSessionSetConfigOption:
		return c.setConfig(ctx, raw)
	case MethodAuthLogin:
		p, err := decodeRequest[LoginRequest](raw)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(c.authMethods, func(m AuthMethod) bool {
			// The user makes a terminal login outside the connection.
			return m.Terminal == nil && m.ID() == p.MethodId
		}) {
			return nil, NewInvalidParams(fmt.Sprintf("unknown login method %q", p.MethodId))
		}
		response, err := c.agent.Login(ctx, p)
		if _, ok := errors.AsType[*RequestError](err); err != nil && !ok && ctx.Err() == nil {
			err = NewRequestError(CodeAuthRequired, err.Error(), nil)
		}
		return response, err
	case MethodAuthLogout:
		return callRequest(ctx, raw, c.agent.Logout)
	case MethodAuthStatus:
		provider, ok := c.agent.(AuthStatusProvider)
		if !ok || c.authReady == nil {
			return nil, NewMethodNotFound(method)
		}
		return callRequest(ctx, raw, provider.AuthStatus)
	default:
		return c.extension(ctx, method, raw)
	}
}

func (c *AgentConnection) extension(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if strings.HasPrefix(method, "_") {
		if agent, ok := c.agent.(ExtensionMethodHandler); ok {
			return agent.HandleExtensionMethod(ctx, method, raw)
		}
	}
	return nil, NewMethodNotFound(method)
}

func (c *AgentConnection) initialize(ctx context.Context, raw json.RawMessage) (any, error) {
	c.mu.Lock()
	if c.used || c.initializing {
		c.mu.Unlock()
		return nil, &RequestError{Code: CodeInvalidRequest, Message: "Connection is already initialized"}
	}
	c.initializing = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.initializing = false
		c.mu.Unlock()
	}()
	var version struct {
		ProtocolVersion *uint16 `json:"protocolVersion"`
	}
	if err := json.Unmarshal(raw, &version); err != nil || version.ProtocolVersion == nil {
		return nil, NewInvalidParams(nil)
	}
	requested := ProtocolVersion(*version.ProtocolVersion)
	if requested < ProtocolVersionNumber {
		return nil, NewRequestError(CodeUnsupportedProtocolVersion, "Unsupported protocol version", UnsupportedProtocolVersionErrorData{
			Requested: requested, Supported: []ProtocolVersion{ProtocolVersionNumber},
		})
	}
	// A client that offers a later version gets this one back and decides
	// whether to go on, so only this version's shape is enforced.
	var p InitializeRequest
	if err := decodeParams(raw, &p); err != nil && requested == ProtocolVersionNumber {
		return nil, NewInvalidParams(nil)
	}
	if requested == ProtocolVersionNumber && (p.Info.Name == "" || p.Info.Version == "") {
		return nil, NewInvalidParams(map[string]any{"reason": "info.name and info.version are required"})
	}
	p.ProtocolVersion = ProtocolVersionNumber
	if p.Capabilities == nil {
		p.Capabilities = &ClientCapabilities{}
	}
	response, err := c.agent.Initialize(ctx, p)
	if err != nil {
		return nil, err
	}
	response.ProtocolVersion = ProtocolVersionNumber
	if response.Capabilities == nil {
		response.Capabilities = &AgentCapabilities{}
	}
	caps := *response.Capabilities
	session := SessionCapabilities{}
	if caps.Session != nil {
		session = *caps.Session
	}
	if session.Prompt == nil {
		session.Prompt = &PromptCapabilities{}
	}
	// Every agent connects to stdio MCP servers.
	mcp := McpCapabilities{}
	if session.Mcp != nil {
		mcp = *session.Mcp
	}
	if mcp.Stdio == nil {
		mcp.Stdio = &Capability{}
	}
	session.Mcp = &mcp
	caps.Session = &session
	response.Capabilities = &caps

	c.mu.Lock()
	c.agentName = response.Info.Name
	c.capabilities = session
	c.authMethods = response.AuthMethods
	c.authReady = nil
	if caps.Auth != nil && caps.Auth.Status != nil {
		c.authReady = ResponseSent(ctx)
	}
	c.initialized = true
	c.mu.Unlock()
	return response, nil
}

func (c *AgentConnection) AuthStatusUpdate(ctx context.Context, status AuthStatusResponse) error {
	c.mu.Lock()
	ready := c.authReady
	c.mu.Unlock()
	if ready == nil {
		return nil
	}
	select {
	case <-ready:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
	params, err := wire(status)
	if err != nil {
		return err
	}
	return c.rpc.SendNotification(ctx, MethodAuthStatusUpdate, params)
}

// Mark the session closed under the registration lock before waiting for
// prompts and interactions. The backend is released after the last idle update.
func (c *AgentConnection) closeSession(ctx context.Context, id SessionId, remove func() error) error {
	sequence := Arrival(ctx)
	c.mu.Lock()
	s := c.sessionLocked(id)
	for s.closing != nil {
		closing := s.closing
		c.mu.Unlock()
		select {
		case <-closing:
		case <-ctx.Done():
			return ctx.Err()
		}
		c.mu.Lock()
	}
	if s.closed && remove == nil {
		err := s.closeErr
		c.mu.Unlock()
		return err
	}
	active := s.ready || s.restoring
	s.closing = make(chan struct{})
	s.closed = true
	s.closedThrough = max(s.closedThrough, sequence)
	s.cancelledThrough = max(s.cancelledThrough, sequence)
	s.cancel()
	c.mu.Unlock()
	s.requests.Wait()
	var err error
	if remove != nil {
		err = remove()
	} else if active {
		_, err = c.agent.CloseSession(ctx, CloseSessionRequest{SessionId: id})
	}
	c.mu.Lock()
	s.closeErr = err
	if remove != nil && err == nil {
		s.cursors, s.latestCursor, s.tokens = nil, "", nil
		clear(s.receipts)
	}
	close(s.closing)
	s.closing = nil
	c.mu.Unlock()
	return err
}

func (c *AgentConnection) sendSnapshot(ctx context.Context, id SessionId, s *agentSession) error {
	info := s.info
	if err := c.sendLocked(ctx, id, SessionUpdate{SessionInfoUpdate: &info}); err != nil {
		return err
	}
	if err := c.sendCumulativeUsage(ctx, id, s); err != nil {
		return err
	}
	state := SessionStateIdle
	if s.turn != nil {
		state = SessionStateRunning
		if s.interactions > 0 {
			state = SessionStateRequiresAction
		}
	}
	return c.sendLocked(ctx, id, SessionUpdate{StateUpdate: &StateUpdate{State: state}})
}

func (c *AgentConnection) sessionLocked(id SessionId) *agentSession {
	s := c.sessions[id]
	if s == nil {
		ctx, cancel := context.WithCancel(c.ctx)
		s = &agentSession{
			ctx: ctx, cancel: cancel,
			sessionView: sessionView{
				reportedEntities: map[string]bool{},
				toolStatuses:     map[ToolCallId]ToolCallStatus{},
			},
			keyed:    map[string]*agentTurn{},
			receipts: map[string]MessageId{},
		}
		c.sessions[id] = s
	}
	return s
}

// setupRequest holds the fields session/new, session/resume and session/fork
// share, and the ones only some of them have.
type setupRequest struct {
	forkPoint             string
	resolver              ForkCursorResolver
	ConfigOptions         []InitialSessionConfigOption `json:"configOptions"`
	SessionId             SessionId                    `json:"sessionId"`
	CursorId              *string                      `json:"cursorId"`
	Cwd                   string                       `json:"cwd"`
	AdditionalDirectories []string                     `json:"additionalDirectories"`
	McpServers            []McpServer                  `json:"mcpServers"`
	ReplayFrom            *ReplayFrom                  `json:"replayFrom"`
	SystemPrompt          json.RawMessage              `json:"systemPrompt"`
	Meta                  Meta                         `json:"_meta"`
}

// setupResponse is what an agent answered to any of the three.
type setupResponse struct {
	forkPoint         string
	SessionId         SessionId
	ConfigOptions     []SessionConfigOption
	AvailableCommands []AvailableCommand
	Meta              Meta
}

func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

func (c *AgentConnection) setup(ctx context.Context, method string, raw json.RawMessage) (resultValue any, err error) {
	sequence, sent := Arrival(ctx), ResponseSent(ctx)
	var p setupRequest
	if err := decodeSetup(c, raw, &p, "mcpServers", "configOptions"); err != nil {
		return nil, err
	}
	if method != MethodSessionNew && p.SessionId == "" {
		return nil, NewInvalidParams("sessionId is required")
	}
	if present(p.SystemPrompt) {
		return nil, NewInvalidParams(map[string]any{"reason": "systemPrompt is not advertised"})
	}
	if p.ConfigOptions != nil && c.capabilities.Options == nil {
		return nil, NewInvalidParams("session.options is not advertised")
	}
	if err := validateInitialConfig(p.ConfigOptions); err != nil {
		return nil, err
	}
	if p.Cwd, p.AdditionalDirectories, err = NormalizeSessionRoots(p.Cwd, p.AdditionalDirectories); err != nil {
		return nil, err
	}
	if err := ValidateMCPServers(p.McpServers, *c.capabilities.Mcp); err != nil {
		return nil, err
	}
	id := p.SessionId
	workspace, _ := json.Marshal(struct {
		Cwd                   string      `json:"cwd"`
		AdditionalDirectories []string    `json:"additionalDirectories,omitempty"`
		McpServers            []McpServer `json:"mcpServers,omitempty"`
	}{p.Cwd, p.AdditionalDirectories, p.McpServers})
	if method == MethodSessionFork {
		if _, ok := c.agent.(SessionForker); !ok {
			return nil, NewMethodNotFound(method)
		}
		finish, err := c.beginFork(&p)
		if err != nil {
			return nil, err
		}
		defer finish()
		if p.resolver != nil {
			p.forkPoint, err = p.resolver.ResolveForkCursor(ctx, p.SessionId, p.Cwd, *p.CursorId)
			if err != nil {
				return nil, err
			}
			if p.forkPoint == "" {
				return nil, NewInvalidParams("unknown or expired fork cursor")
			}
		}
	}
	replay := p.ReplayFrom != nil
	if replay && p.ReplayFrom.Start == nil {
		return nil, NewInvalidParams(map[string]any{"reason": "only replayFrom start is supported"})
	}
	if method == MethodSessionResume {
		c.mu.Lock()
		s := c.sessionLocked(id)
		if previous := s.setup; previous != nil {
			c.mu.Unlock()
			select {
			case <-previous:
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-c.ctx.Done():
				return nil, c.ctx.Err()
			}
			c.mu.Lock()
			if s.setup == previous {
				c.flushSetupLocked(s, id)
			}
		}
		if s.closing != nil || sequence <= s.closedThrough {
			c.mu.Unlock()
			return nil, context.Canceled
		}
		if s.restoring || s.forking > 0 {
			c.mu.Unlock()
			return nil, &RequestError{Code: CodeInvalidRequest, Message: "Session is already being restored"}
		}
		if s.ready && !s.closed && !replay && bytes.Equal(s.workspace, workspace) && (s.turn != nil || !c.reloads()) {
			if len(p.ConfigOptions) > 0 {
				s.requests.Add(1)
				c.mu.Unlock()
				defer s.requests.Done()
				if err := c.configureActive(ctx, id, s, p.ConfigOptions); err != nil {
					return nil, err
				}
				c.mu.Lock()
				if s.closed {
					c.mu.Unlock()
					return nil, context.Canceled
				}
			}
			defer c.mu.Unlock()
			if err := c.sendSnapshot(ctx, id, s); err != nil {
				return nil, err
			}
			return s.setupResult(), nil
		}
		var previousView *sessionView
		wasReady, wasClosed, oldWorkspace, oldCwd := s.ready, s.closed, s.workspace, s.cwd
		s.restoring = true
		s.inactiveRestore = !wasReady || wasClosed
		s.requests.Add(1)
		if s.ctx.Err() != nil {
			s.ctx, s.cancel = context.WithCancel(c.ctx)
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		stop := context.AfterFunc(s.ctx, cancel)
		s.closed = false
		turn := s.turn
		c.mu.Unlock()
		defer func() {
			stop()
			cancel()
			c.mu.Lock()
			s.restoring, s.replaying = false, false
			if err != nil {
				s.inactiveRestore = false
			}
			if err != nil && !s.closed {
				s.ready, s.closed, s.workspace, s.cwd = wasReady, wasClosed, oldWorkspace, oldCwd
				if previousView != nil {
					s.sessionView = *previousView
				}
				// A failed active replay has no marker. Live traffic must follow
				// the error so it cannot be mistaken for more history.
				if wasReady && !wasClosed && previousView != nil {
					c.deferUntilResponse(s, id, sent)
					for _, u := range s.afterReplay {
						_ = c.updateLocked(c.ctx, id, s, u)
					}
				}
			}
			s.afterReplay = nil
			s.startNext()
			c.mu.Unlock()
			s.requests.Done()
		}()
		// An agent may replace the session when it loads it again. Finish the
		// running turn first and keep held prompts queued on the same session.
		if turn != nil {
			select {
			case <-turn.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if err := s.settings.Lock(ctx); err != nil {
			return nil, err
		}
		defer s.settings.Unlock()
		c.mu.Lock()
		if s.closed {
			c.mu.Unlock()
			return nil, context.Canceled
		}
		s.ready, s.replaying = true, replay
		s.replaySequence = sequence
		s.workspace, s.cwd = workspace, p.Cwd
		if replay {
			previousView = new(s.sessionView)
			s.cursors = maps.Clone(s.cursors)
			s.toolStatuses = maps.Clone(s.toolStatuses)
			s.reportedEntities = map[string]bool{}
			s.lastAnchor = CursorAnchor{}
		}
		s.lastKind, s.lastMessage = "", ""
		s.replayMessage = 0
		c.mu.Unlock()
	}
	response, err := c.openSession(ctx, method, p)
	if err != nil {
		return nil, err
	}
	if method != MethodSessionResume {
		id = response.SessionId
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessionLocked(id)
	if s.closed && sequence <= s.closedThrough {
		return nil, context.Canceled
	}
	s.ready, s.closed = true, false
	s.workspace, s.cwd = workspace, p.Cwd
	if s.ctx.Err() != nil {
		s.ctx, s.cancel = context.WithCancel(c.ctx)
	}
	s.config = response.ConfigOptions
	if response.AvailableCommands != nil {
		s.commands = response.AvailableCommands
	}
	if method == MethodSessionResume {
		if replay {
			if err := c.announceCursor(ctx, id, s, response.forkPoint); err != nil {
				return nil, err
			}
			if err := c.sendLocked(ctx, id, SessionUpdate{ReplayComplete: &ReplayComplete{}}); err != nil {
				return nil, err
			}
		}
		s.replaying = false
		for len(s.afterReplay) > 0 {
			update := s.afterReplay[0]
			s.afterReplay = s.afterReplay[1:]
			if err := c.updateLocked(ctx, id, s, update); err != nil {
				return nil, err
			}
		}
		s.afterReplay = nil
		if err := c.sendSnapshot(ctx, id, s); err != nil {
			return nil, err
		}
	}
	result := s.setupResult()
	if method != MethodSessionResume {
		s.draft = true
		result["sessionId"] = id
	}
	if len(response.Meta) > 0 {
		result["_meta"] = response.Meta
	}
	s.lastConfig, _ = json.Marshal(result["configOptions"])
	c.deferUntilResponse(s, id, sent)
	return result, nil
}

// Called with c.mu held. A client can send its next request immediately
// after reading the response, before this goroutine gets to run.
func (c *AgentConnection) deferUntilResponse(s *agentSession, id SessionId, sent <-chan struct{}) {
	s.setup = sent
	go func() {
		select {
		case <-sent:
		case <-c.ctx.Done():
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if s.setup != sent {
			return
		}
		c.flushSetupLocked(s, id)
	}()
}

func (c *AgentConnection) reloads() bool {
	if agent, ok := c.agent.(ActiveSessionReloader); ok {
		return agent.ReloadsActiveSessions()
	}
	return true
}

func (s *agentSession) setupResult() map[string]any {
	result := map[string]any{"configOptions": nonNil(s.config)}
	if s.commands != nil {
		result["availableCommands"] = s.commands
	}
	return result
}

func (c *AgentConnection) openSession(ctx context.Context, method string, p setupRequest) (setupResponse, error) {
	switch method {
	case MethodSessionNew:
		r, err := c.agent.NewSession(ctx, NewSessionRequest{
			Cwd: p.Cwd, AdditionalDirectories: p.AdditionalDirectories, McpServers: p.McpServers, ConfigOptions: p.ConfigOptions, Meta: p.Meta,
		})
		return setupResponse{SessionId: r.SessionId, ConfigOptions: r.ConfigOptions, AvailableCommands: r.AvailableCommands, Meta: r.Meta}, err
	case MethodSessionFork:
		r, err := c.agent.(SessionForker).ForkSession(ctx, ForkSessionRequest{
			ForkPoint: p.forkPoint,
			SessionId: p.SessionId, Cwd: p.Cwd, AdditionalDirectories: p.AdditionalDirectories, McpServers: p.McpServers, ConfigOptions: p.ConfigOptions, Meta: p.Meta,
		})
		return setupResponse{SessionId: r.SessionId, ConfigOptions: r.ConfigOptions, AvailableCommands: r.AvailableCommands, Meta: r.Meta}, err
	case MethodSessionResume:
		r, err := c.agent.ResumeSession(ctx, ResumeSessionRequest{
			SessionId: p.SessionId, Cwd: p.Cwd, AdditionalDirectories: p.AdditionalDirectories, McpServers: p.McpServers, ConfigOptions: p.ConfigOptions,
			ReplayFrom: p.ReplayFrom, Meta: p.Meta,
		})
		return setupResponse{SessionId: p.SessionId, ConfigOptions: r.ConfigOptions, AvailableCommands: r.AvailableCommands, Meta: r.Meta, forkPoint: r.ForkPoint}, err
	}
	return setupResponse{}, NewMethodNotFound(method)
}

func (c *AgentConnection) flushSetupLocked(s *agentSession, id SessionId) {
	s.setup = nil
	s.inactiveRestore = false
	for _, update := range s.deferred {
		_ = c.sendLocked(c.ctx, id, update)
	}
	s.deferred = nil
}

// A resume can send history and the current state before the session is
// active. Only the successful response enables new work on this connection.
func (c *AgentConnection) activeLocked(id SessionId, s *agentSession) bool {
	if s == nil || !s.ready || s.closed {
		return false
	}
	if s.inactiveRestore && s.setup != nil {
		c.flushWrittenSetupLocked(s, id)
	}
	return !s.inactiveRestore
}

func (c *AgentConnection) prompt(ctx context.Context, p PromptRequest, key string) (any, error) {
	id := p.SessionId
	sequence := Arrival(ctx)
	c.mu.Lock()
	s := c.sessions[id]
	if s != nil && sequence <= s.cancelledThrough {
		c.mu.Unlock()
		return nil, context.Canceled
	}
	if !c.activeLocked(id, s) {
		c.mu.Unlock()
		return nil, SessionNotFound(id)
	}
	if messageID := s.receipts[key]; key != "" && messageID != "" {
		c.mu.Unlock()
		return PromptResponse{MessageId: messageID}, nil
	}
	if prior := s.keyed[key]; key != "" && prior != nil {
		c.mu.Unlock()
		registerPrompt(ctx)
		return prior.wait(ctx)
	}
	turnCtx, cancel := context.WithCancel(s.ctx)
	t := &agentTurn{
		start: make(chan struct{}), ctx: turnCtx, cancel: cancel,
		accepted: make(chan struct{}), done: make(chan struct{}),
		sequence: sequence, acknowledged: ResponseSent(ctx),
	}
	t.messageID = MessageId(uuid.NewString())
	turnCtx = harness.WithInputID(turnCtx, string(t.messageID))
	var receipt *lockedfile.File
	accept := func(messageID string) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.sealed {
			return
		}
		t.sealed = true
		if messageID != "" {
			t.messageID = MessageId(messageID)
		}
		if err := finishPromptReceipt(receipt, string(t.messageID)); err != nil {
			slog.Error("save ACP prompt receipt", "err", err)
		}
		receipt = nil
		c.mu.Lock()
		if key != "" {
			s.receipts[key] = t.messageID
		}
		c.retireTip(c.ctx, id, s)
		_ = c.sendLocked(c.ctx, id, SessionUpdate{UserMessage: &Message{MessageId: t.messageID, Content: PatchSet(p.Prompt)}})
		_ = c.sendLocked(c.ctx, id, SessionUpdate{StateUpdate: &StateUpdate{State: SessionStateRunning}})
		close(t.accepted)
		c.mu.Unlock()
	}
	if key != "" {
		s.keyed[key] = t
	}
	s.pending = append(s.pending, t)
	s.startNext()
	s.requests.Add(1)
	registerPrompt(ctx)
	c.mu.Unlock()
	go func() {
		defer s.requests.Done()
		defer close(t.done)
		defer cancel()
		var path, recorded string
		if key != "" {
			path, t.err = promptReceiptPath(c.agentName, string(id), key)
			if t.err == nil {
				recorded = recordedPrompt(path)
			}
		}
		if recorded == "" && t.err == nil {
			select {
			case <-t.start:
			case <-turnCtx.Done():
			}
			if path != "" && turnCtx.Err() == nil {
				receipt, recorded, t.err = openPromptReceipt(path)
			}
		}
		if recorded != "" {
			c.mu.Lock()
			s.receipts[key] = MessageId(recorded)
			t.messageID = MessageId(recorded)
			close(t.accepted)
			c.mu.Unlock()
		} else if turnCtx.Err() != nil {
			t.err = turnCtx.Err()
		} else if t.err == nil {
			c.mu.Lock()
			t.accept = accept
			c.mu.Unlock()
			t.result, t.err = c.agent.Prompt(context.WithValue(turnCtx, acceptedPromptKey{}, accept), p)
		}
		if recorded == "" && turnCtx.Err() == nil && t.err == nil && t.result.StopReason != StopReasonCancelled {
			accept("")
		}
		t.mu.Lock()
		t.sealed = true
		if err := finishPromptReceipt(receipt, ""); err != nil {
			slog.Error("release ACP prompt receipt", "err", err)
		}
		t.mu.Unlock()
		select {
		case <-t.accepted:
			select {
			case <-t.acknowledged:
			case <-turnCtx.Done():
			case <-c.ctx.Done():
			}
		default:
		}
		c.mu.Lock()
		// Seal steering before a new prompt can take this turn's place
		// in the adapter. Wait outside the connection lock.
		t.accept = nil
		if last := t.lastSteer; last != nil {
			c.mu.Unlock()
			<-last
			c.mu.Lock()
		}
		if s.turn == t && turnCtx.Err() != nil {
			// No new foreground interaction can register after cancellation.
			// Let any outstanding requests send $/cancel_request before idle.
			c.mu.Unlock()
			t.interactions.Wait()
			c.mu.Lock()
		}
		defer c.mu.Unlock()
		if s.turn == t {
			s.turn = nil
		}
		s.pending = slices.DeleteFunc(s.pending, func(p *agentTurn) bool { return p == t })
		delete(s.keyed, key)
		defer s.startNext()
		if recorded != "" {
			return
		}
		// Cancellation can interrupt a backend write and retire its whole
		// transport. For an unaccepted prompt the client needs the outcome
		// of insertion, even when the backend reported EOF first.
		if err := turnCtx.Err(); err != nil {
			t.err = err
		}
		select {
		case <-t.accepted:
			s.draft = false
			reason := t.result.StopReason
			idle := &StateUpdate{State: SessionStateIdle, StopReason: &reason}
			if errors.Is(t.err, context.Canceled) || turnCtx.Err() != nil {
				reason = StopReasonCancelled
			} else if t.err != nil {
				reason = StopReasonError
				idle.Error = asRequestError(t.err)
			}
			// Some backends only deliver one combined count at turn end.
			// Never repeat the calls an adapter already streamed.
			if !t.reportedTokens && t.result.Usage != nil {
				_ = c.updateLocked(c.ctx, id, s, SessionUpdate{TokenUsage: &TokenUsage{Usage: t.result.Usage.TokenCounts()}})
			}
			_ = c.sendCumulativeUsage(c.ctx, id, s)
			_ = c.announceCursor(c.ctx, id, s, t.result.ForkPoint)
			_ = c.sendLocked(c.ctx, id, SessionUpdate{StateUpdate: idle})
		default:
		}
	}()
	return t.wait(ctx)
}

func (s *agentSession) startNext() {
	if s.turn == nil && len(s.pending) > 0 && !s.closed && !s.restoring && s.forking == 0 {
		s.turn = s.pending[0]
		s.pending = s.pending[1:]
		s.lastKind, s.lastMessage = "", ""
		close(s.turn.start)
	}
}

func (t *agentTurn) wait(ctx context.Context) (any, error) {
	// Once accepted, cancelling the request must not cancel the turn.
	select {
	case <-ctx.Done():
		t.mu.Lock()
		if !t.sealed {
			t.cancel()
		}
		t.mu.Unlock()
	case <-t.accepted:
	case <-t.done:
	}
	select {
	case <-t.accepted:
		return PromptResponse{MessageId: t.messageID}, nil
	case <-t.done:
		select {
		case <-t.accepted:
			return PromptResponse{MessageId: t.messageID}, nil
		default:
		}
		if t.err != nil {
			return nil, t.err
		}
		if t.result.StopReason == StopReasonCancelled {
			return nil, context.Canceled
		}
		return nil, fmt.Errorf("backend ended before accepting the prompt")
	}
}

func (c *AgentConnection) setConfig(ctx context.Context, raw json.RawMessage) (any, error) {
	request, err := decodeRequest[SetSessionConfigOptionRequest](raw)
	if err != nil {
		return nil, err
	}
	if request.ValueId == nil && request.Boolean == nil {
		return nil, NewInvalidParams(map[string]any{"reason": "unsupported config value type"})
	}
	id, _ := request.Target()
	if id == "" {
		return nil, NewInvalidParams("sessionId is required")
	}
	c.mu.Lock()
	s := c.sessions[id]
	if !c.activeLocked(id, s) {
		c.mu.Unlock()
		return nil, SessionNotFound(id)
	}
	s.requests.Add(1)
	sessionCtx := s.ctx
	c.mu.Unlock()
	defer s.requests.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(sessionCtx, cancel)
	defer func() { stop(); cancel() }()
	if err := s.settings.Lock(ctx); err != nil {
		return nil, err
	}
	defer s.settings.Unlock()
	c.mu.Lock()
	valid := acceptsConfig(s.config, request)
	c.mu.Unlock()
	if !valid {
		return nil, NewInvalidParams(map[string]any{"reason": "unknown config option or value"})
	}
	response, err := c.agent.SetSessionConfigOption(ctx, request)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s.config = response.ConfigOptions
	if err := c.sendLocked(ctx, id, SessionUpdate{ConfigOptionUpdate: &ConfigOptionUpdate{ConfigOptions: s.config}}); err != nil {
		return nil, err
	}
	response.ConfigOptions = s.config
	return response, nil
}
