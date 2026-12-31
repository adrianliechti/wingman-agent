package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
)

// ClientSideConnection is a client's connection to an agent over ACP v2.
type ClientSideConnection struct {
	client Client
	rpc    *Connection

	mu    sync.Mutex
	turns map[SessionId]*clientTurn
}

type clientTurn struct {
	idle   chan turnEnd
	tokens *TokenCounts
}

type turnEnd struct {
	result TurnResult
	err    error
}

// NewClientSideConnection connects client to the agent that reads from out
// and writes to in.
func NewClientSideConnection(client Client, out io.Writer, in io.Reader) *ClientSideConnection {
	c := &ClientSideConnection{client: client, turns: map[SessionId]*clientTurn{}}
	c.rpc = NewConnection(c.handle, out, in)
	return c
}

// Connection returns the JSON-RPC connection, for extension methods.
func (c *ClientSideConnection) Connection() *Connection { return c.rpc }

func (c *ClientSideConnection) Done() <-chan struct{} { return c.rpc.Done() }

func (c *ClientSideConnection) Err() error { return c.rpc.Err() }

func (c *ClientSideConnection) SetLogger(logger *slog.Logger) { c.rpc.SetLogger(logger) }

func (c *ClientSideConnection) handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case MethodAuthStatusUpdate:
		if observer, ok := c.client.(AuthStatusNotifier); ok {
			status, err := decodeRequest[AuthStatusResponse](raw)
			if err != nil {
				return nil, err
			}
			return nil, observer.AuthStatusUpdate(ctx, normalizeAuthStatus(status))
		}
		return nil, nil
	case MethodSessionUpdate:
		p, err := decodeRequest[SessionNotification](raw)
		if err != nil {
			return nil, err
		}
		err = c.client.SessionUpdate(ctx, p)
		// The turn ends for its caller once the client has seen its last update.
		c.updateTurn(p.SessionId, p.Update)
		return nil, err
	case MethodSessionRequestPermission:
		return callRequest(ctx, raw, c.client.RequestPermission)
	case MethodElicitationCreate:
		return callRequest(ctx, raw, c.client.CreateElicitation)
	}
	if handler, ok := c.client.(ExtensionMethodHandler); ok && len(method) > 0 && method[0] == '_' {
		return handler.HandleExtensionMethod(ctx, method, raw)
	}
	return nil, NewMethodNotFound(method)
}

func (c *ClientSideConnection) updateTurn(id SessionId, update SessionUpdate) {
	state := update.StateUpdate
	if update.TokenUsage == nil && (state == nil || state.State != SessionStateIdle) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	turn := c.turns[id]
	if turn == nil {
		return
	}
	if update.TokenUsage != nil {
		// A cumulativeUsage snapshot can include other turns and background
		// work. Only the per-call deltas belong in the local turn result.
		turn.tokens = turn.tokens.plus(update.TokenUsage.Usage)
		return
	}
	end := turnEnd{result: TurnResult{StopReason: StopReasonEndTurn, Usage: state.Usage}}
	if turn.tokens != nil {
		end.result.Usage = turn.tokens.turnUsage()
	}
	if state.StopReason != nil && *state.StopReason != "" {
		end.result.StopReason = *state.StopReason
	}
	if end.result.StopReason == StopReasonError {
		if state.Error != nil {
			end.err = state.Error
		} else {
			end.err = errors.New("ACP agent reported a turn error")
		}
	}
	select {
	case turn.idle <- end:
	default:
	}
}

// VersionError is an agent's choice of a protocol version other than ours.
type VersionError struct{ Selected ProtocolVersion }

func (e *VersionError) Error() string {
	return fmt.Sprintf("ACP v%d is required, agent selected version %d", ProtocolVersionNumber, e.Selected)
}

// SpeaksV1 reports whether an agent refused to initialize because it speaks
// ACP v1, by choosing that version or by naming it in its error.
func SpeaksV1(err error) bool {
	if version, ok := errors.AsType[*VersionError](err); ok {
		return version.Selected == 1
	}
	refused, ok := errors.AsType[*RequestError](err)
	if !ok || refused.Code != CodeUnsupportedProtocolVersion {
		return false
	}
	var data UnsupportedProtocolVersionErrorData
	return json.Unmarshal(refused.Data, &data) == nil && slices.Contains(data.Supported, 1)
}

// Initialize negotiates the protocol version and checks what the agent
// answered: it has to speak this version and offer sessions.
func (c *ClientSideConnection) Initialize(ctx context.Context, p InitializeRequest) (InitializeResponse, error) {
	p.ProtocolVersion = ProtocolVersionNumber
	response, err := SendRequest[InitializeResponse](c.rpc, ctx, MethodInitialize, p)
	if err != nil {
		return response, fmt.Errorf("ACP initialization failed: %w", err)
	}
	if response.ProtocolVersion != ProtocolVersionNumber {
		return response, &VersionError{Selected: response.ProtocolVersion}
	}
	if response.Capabilities == nil || response.Capabilities.Session == nil {
		return response, errors.New("ACP agent does not advertise sessions")
	}
	if response.Info.Name == "" || response.Info.Version == "" {
		return response, errors.New("invalid ACP implementation information")
	}
	return response, nil
}

func (c *ClientSideConnection) Login(ctx context.Context, p LoginRequest) (LoginResponse, error) {
	return SendRequest[LoginResponse](c.rpc, ctx, MethodAuthLogin, p)
}

func (c *ClientSideConnection) Logout(ctx context.Context, p LogoutRequest) (LogoutResponse, error) {
	return SendRequest[LogoutResponse](c.rpc, ctx, MethodAuthLogout, p)
}

func (c *ClientSideConnection) AuthStatus(ctx context.Context, p AuthStatusRequest) (AuthStatusResponse, error) {
	status, err := SendRequest[AuthStatusResponse](c.rpc, ctx, MethodAuthStatus, p)
	return normalizeAuthStatus(status), err
}

func normalizeAuthStatus(status AuthStatusResponse) AuthStatusResponse {
	switch status.State {
	case AuthStateAuthenticated, AuthStateUnauthenticated, AuthStateNotRequired:
	default:
		status.State = AuthStateUnknown
	}
	return status
}

func (c *ClientSideConnection) SessionOptions(ctx context.Context, p SessionOptionsRequest) (SessionOptionsResponse, error) {
	return SendRequest[SessionOptionsResponse](c.rpc, ctx, MethodSessionOptions, p)
}

func (c *ClientSideConnection) SetSessionTitle(ctx context.Context, p SetSessionTitleRequest) (SetSessionTitleResponse, error) {
	return SendRequest[SetSessionTitleResponse](c.rpc, ctx, MethodSessionSetTitle, p)
}

func (c *ClientSideConnection) NewSession(ctx context.Context, p NewSessionRequest) (NewSessionResponse, error) {
	return SendRequest[NewSessionResponse](c.rpc, ctx, MethodSessionNew, p)
}

func (c *ClientSideConnection) ResumeSession(ctx context.Context, p ResumeSessionRequest) (ResumeSessionResponse, error) {
	return SendRequest[ResumeSessionResponse](c.rpc, ctx, MethodSessionResume, p)
}

func (c *ClientSideConnection) ForkSession(ctx context.Context, p ForkSessionRequest) (ForkSessionResponse, error) {
	return SendRequest[ForkSessionResponse](c.rpc, ctx, MethodSessionFork, p)
}

func (c *ClientSideConnection) CloseSession(ctx context.Context, p CloseSessionRequest) (CloseSessionResponse, error) {
	return SendRequest[CloseSessionResponse](c.rpc, ctx, MethodSessionClose, p)
}

func (c *ClientSideConnection) DeleteSession(ctx context.Context, p DeleteSessionRequest) (DeleteSessionResponse, error) {
	return SendRequest[DeleteSessionResponse](c.rpc, ctx, MethodSessionDelete, p)
}

func (c *ClientSideConnection) ListSessions(ctx context.Context, p ListSessionsRequest) (ListSessionsResponse, error) {
	return SendRequest[ListSessionsResponse](c.rpc, ctx, MethodSessionList, p)
}

func (c *ClientSideConnection) SetSessionConfigOption(ctx context.Context, p SetSessionConfigOptionRequest) (SetSessionConfigOptionResponse, error) {
	return SendRequest[SetSessionConfigOptionResponse](c.rpc, ctx, MethodSessionSetConfigOption, p)
}

// Cancel asks the agent to end the session's turn. The turn then ends with
// StopReasonCancelled.
func (c *ClientSideConnection) Cancel(ctx context.Context, p CancelNotification) error {
	return c.rpc.SendNotification(ctx, MethodSessionCancel, p)
}

// SendPrompt sends a prompt and returns once the agent has accepted it. The
// turn's end arrives as an idle state update.
func (c *ClientSideConnection) SendPrompt(ctx context.Context, p PromptRequest) (PromptResponse, error) {
	response, err := SendRequest[PromptResponse](c.rpc, ctx, MethodSessionPrompt, p)
	if err == nil && response.MessageId == "" {
		err = errors.New("missing ACP prompt messageId")
	}
	return response, err
}

// Prompt runs one turn: it sends the prompt and waits until the session is
// idle again. accepted, when set, is called with the ID of the user message
// once the agent has taken the prompt. A request without an idempotency key
// gets one, so that the agent can tell a repeated request from a new prompt.
func (c *ClientSideConnection) Prompt(ctx context.Context, p PromptRequest, accepted func(MessageId)) (TurnResult, error) {
	idle := make(chan turnEnd, 1)
	c.mu.Lock()
	if c.turns[p.SessionId] != nil {
		c.mu.Unlock()
		return TurnResult{}, errors.New("ACP prompt already pending")
	}
	c.turns[p.SessionId] = &clientTurn{idle: idle}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.turns, p.SessionId)
		c.mu.Unlock()
	}()
	key := uuid.NewString()
	if p.IdempotencyKey != nil && *p.IdempotencyKey != "" {
		key = *p.IdempotencyKey
		if utf8.RuneCountInString(key) > 255 {
			key = uuid.NewSHA1(uuid.NameSpaceOID, []byte(key)).String()
		}
	}
	p.IdempotencyKey = &key
	ack, err := c.SendPrompt(ctx, p)
	if err != nil {
		return TurnResult{}, err
	}
	if accepted != nil {
		accepted(ack.MessageId)
	}
	select {
	case end := <-idle:
		return end.result, end.err
	case <-ctx.Done():
		return TurnResult{}, ctx.Err()
	case <-c.rpc.inbound.Done():
		// The peer is gone, and the updates it sent before are handled.
		select {
		case end := <-idle:
			return end.result, end.err
		default:
			return TurnResult{}, io.ErrUnexpectedEOF
		}
	}
}
