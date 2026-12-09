package acp

import (
	"context"

	"github.com/coder/acp-go-sdk"
)

// ClientConnection is the client surface shared by the built-in adapters.
type ClientConnection interface {
	Done() <-chan struct{}
	SessionUpdate(context.Context, acp.SessionNotification) error
	RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error)
	CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error)
}

type connectedAgent interface {
	acp.Agent
	SetClientConnection(ClientConnection)
}

type acceptedPromptKey struct{}

// PromptAccepted acknowledges insertion once the backend has taken the input.
func PromptAccepted(ctx context.Context, messageID string) {
	if accepted, ok := ctx.Value(acceptedPromptKey{}).(func(string)); ok {
		accepted(messageID)
	}
}

type backgroundInteractionKey struct{}

// WithBackgroundInteraction marks an interaction that leaves the foreground turn running.
func WithBackgroundInteraction(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundInteractionKey{}, true)
}
