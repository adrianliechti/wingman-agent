package acp

import (
	"context"
	"io"
	"log/slog"

	sdk "github.com/coder/acp-go-sdk"
)

// agentConnection is the session API shared by external and in-process agents.
type agentConnection interface {
	Done() <-chan struct{}
	SetLogger(*slog.Logger)
	NewSession(context.Context, sdk.NewSessionRequest) (sdk.NewSessionResponse, error)
	ListSessions(context.Context, sdk.ListSessionsRequest) (sdk.ListSessionsResponse, error)
	LoadSession(context.Context, sdk.LoadSessionRequest) (sdk.LoadSessionResponse, error)
	ResumeSession(context.Context, sdk.ResumeSessionRequest) (sdk.ResumeSessionResponse, error)
	CloseSession(context.Context, sdk.CloseSessionRequest) (sdk.CloseSessionResponse, error)
	DeleteSession(context.Context, sdk.DeleteSessionRequest) (sdk.DeleteSessionResponse, error)
	SetSessionConfigOption(context.Context, sdk.SetSessionConfigOptionRequest) (sdk.SetSessionConfigOptionResponse, error)
	SetSessionMode(context.Context, sdk.SetSessionModeRequest) (sdk.SetSessionModeResponse, error)
	Prompt(context.Context, sdk.PromptRequest) (sdk.PromptResponse, error)
	Cancel(context.Context, sdk.CancelNotification) error
}

func clientInfo() *sdk.Implementation {
	return &sdk.Implementation{Name: "wingman", Title: new("Wingman"), Version: "0.1.0"}
}

func hostInitialize() sdk.InitializeRequest {
	return sdk.InitializeRequest{
		ProtocolVersion: 1,
		ClientInfo:      clientInfo(),
		ClientCapabilities: sdk.ClientCapabilities{
			Fs:          sdk.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true},
			Elicitation: &sdk.ElicitationCapabilities{Form: &sdk.ElicitationFormCapabilities{}},
			Session:     &sdk.ClientSessionCapabilities{Notices: &sdk.NoticeCapabilities{}},
		},
	}
}

func (a *Agent) connectExternal(ctx context.Context, in io.Reader) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, initTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, a.abortTransport)
	defer stop()
	remote := newRemoteV2(a, a.stdin, in)
	response, err := remote.Initialize(ctx, clientInfo(), map[string]any{"elicitation": map[string]any{"form": map[string]any{}}})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	session := response.Capabilities.Session
	a.caps = sdk.AgentCapabilities{
		LoadSession: true,
		SessionCapabilities: sdk.SessionCapabilities{
			List: &sdk.SessionListCapabilities{}, Resume: &sdk.SessionResumeCapabilities{}, Close: &sdk.SessionCloseCapabilities{},
		},
		PromptCapabilities: sdk.PromptCapabilities{Image: session.Prompt.Image != nil, EmbeddedContext: session.Prompt.EmbeddedContext != nil},
	}
	if session.Delete != nil {
		a.caps.SessionCapabilities.Delete = &sdk.SessionDeleteCapabilities{}
	}
	a.title = agentTitle(response.Info)
	a.conn = remote
	return nil
}
