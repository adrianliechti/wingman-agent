package acp

import (
	"context"
	"encoding/json"
)

// Agent is the agent side of ACP v2 as an adapter implements it. An
// AgentConnection serves it to one client and owns the parts of the protocol
// that are the same for every agent: the order of prompts, their
// acknowledgement and idempotency, state updates, message IDs and replay.
//
// Prompt runs one turn and returns when the turn has ended. The turn is
// cancelled through its context. Only one Prompt runs per session at a time.
//
// ResumeSession replays the session's history through SessionUpdate before
// it returns when the request carries ReplayFrom, and sends no history
// otherwise.
type Agent interface {
	Initialize(context.Context, InitializeRequest) (InitializeResponse, error)
	Login(context.Context, LoginRequest) (LoginResponse, error)
	Logout(context.Context, LogoutRequest) (LogoutResponse, error)
	NewSession(context.Context, NewSessionRequest) (NewSessionResponse, error)
	ResumeSession(context.Context, ResumeSessionRequest) (ResumeSessionResponse, error)
	CloseSession(context.Context, CloseSessionRequest) (CloseSessionResponse, error)
	ListSessions(context.Context, ListSessionsRequest) (ListSessionsResponse, error)
	SetSessionConfigOption(context.Context, SetSessionConfigOptionRequest) (SetSessionConfigOptionResponse, error)
	Prompt(context.Context, PromptRequest) (TurnResult, error)
	// SetClientConnection hands the agent the connection it reports to. It
	// is called once, before the first request.
	SetClientConnection(ClientConnection)
}

// AuthStatusProvider reports a connection-wide snapshot without refreshing credentials.
type AuthStatusProvider interface {
	AuthStatus(context.Context, AuthStatusRequest) (AuthStatusResponse, error)
}

// AuthStatusNotifier is optional on both the connection and the client.
// Each notification replaces the previous snapshot.
type AuthStatusNotifier interface {
	AuthStatusUpdate(context.Context, AuthStatusResponse) error
}

// SessionOptionsProvider reports a read-only snapshot without opening a session.
type SessionOptionsProvider interface {
	SessionOptions(context.Context, SessionOptionsRequest) (SessionOptionsResponse, error)
}

// SessionTitleSetter can also rename stored sessions that are not active.
type SessionTitleSetter interface {
	SetSessionTitle(context.Context, SetSessionTitleRequest) (SetSessionTitleResponse, error)
}

// SessionDeleter is implemented by an agent that advertises the session
// delete capability.
type SessionDeleter interface {
	DeleteSession(context.Context, DeleteSessionRequest) (DeleteSessionResponse, error)
}

// SessionForker is implemented by an agent that advertises the session fork
// capability, which is not part of the stable protocol yet.
type SessionForker interface {
	ForkSession(context.Context, ForkSessionRequest) (ForkSessionResponse, error)
}

// ExtensionMethodHandler is implemented by an agent that answers methods of
// its own. Their names start with an underscore.
type ExtensionMethodHandler interface {
	HandleExtensionMethod(ctx context.Context, method string, params json.RawMessage) (any, error)
}

// ActiveSessionReloader is implemented by an agent that cannot always load a
// session again while it is active on the connection. Without it, resuming
// an idle active session asks the agent to resume it.
type ActiveSessionReloader interface {
	ReloadsActiveSessions() bool
}

// ClientConnection is the client as an agent sees it.
type ClientConnection interface {
	Done() <-chan struct{}
	SessionUpdate(context.Context, SessionNotification) error
	RequestPermission(context.Context, RequestPermissionRequest) (RequestPermissionResponse, error)
	CreateElicitation(context.Context, CreateElicitationRequest) (CreateElicitationResponse, error)
}

// Client is the client side of ACP v2: what a ClientSideConnection needs
// from the application that embeds it.
type Client interface {
	SessionUpdate(context.Context, SessionNotification) error
	RequestPermission(context.Context, RequestPermissionRequest) (RequestPermissionResponse, error)
	CreateElicitation(context.Context, CreateElicitationRequest) (CreateElicitationResponse, error)
}

type acceptedPromptKey struct{}

// PromptAccepted tells the connection that the agent's backend has taken the
// prompt of the turn ctx belongs to, under messageID. The prompt request is
// answered at this point. An agent that never calls it has its prompt
// accepted when the turn first reports output, or ends.
func PromptAccepted(ctx context.Context, messageID string) {
	if accepted, ok := ctx.Value(acceptedPromptKey{}).(func(string)); ok {
		accepted(messageID)
	}
}

type backgroundInteractionKey struct{}

// WithBackgroundInteraction marks an elicitation that leaves the foreground
// turn running instead of putting the session into requires_action.
func WithBackgroundInteraction(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundInteractionKey{}, true)
}
