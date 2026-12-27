package codex

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

type authClient struct {
	liveClient
	updates chan acp.AuthStatusResponse
}

func (c *authClient) AuthStatusUpdate(_ context.Context, status acp.AuthStatusResponse) error {
	c.updates <- status
	return nil
}

func TestAuthStatusDoesNotRefreshOrExposeAccountDetails(t *testing.T) {
	i := 0
	agent, _ := scriptedAgent(t, func(server *contractAppServer, req rpcMessage) {
		if req.Method == "config/read" {
			server.respond(req, json.RawMessage(`{"config":{"model_provider":"ollama"}}`))
			return
		}
		if req.Method != "account/read" || string(req.Params) != `{"refreshToken":false}` {
			t.Errorf("unexpected query %s %s", req.Method, req.Params)
		}
		i++
		switch i {
		case 1:
			server.respond(req, json.RawMessage(`{"account":{"type":"chatgpt","email":"example@example.org"},"requiresOpenaiAuth":true}`))
		case 2:
			server.respond(req, json.RawMessage(`{"account":null,"requiresOpenaiAuth":true}`))
		case 3:
			server.respond(req, json.RawMessage(`{"account":null,"requiresOpenaiAuth":false}`))
		default:
			server.respondError(req, -32601, "method not implemented")
		}
	})
	client := &authClient{updates: make(chan acp.AuthStatusResponse, 1)}
	c := acptest.Connect(t, presetAgent{agent}, client)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	init, err := c.Initialize(ctx, acp.InitializeRequest{Info: liveClientInfo})
	if err != nil || init.Capabilities.Auth == nil || init.Capabilities.Auth.Status == nil {
		t.Fatalf("auth capability = %+v, %v", init, err)
	}
	query := func(want acp.AuthState) {
		t.Helper()
		status, err := c.AuthStatus(ctx, acp.AuthStatusRequest{})
		if err != nil || status.State != want {
			t.Fatalf("got %+v, %v, want %q", status, err, want)
		}
		if want == acp.AuthStateAuthenticated {
			if len(status.Accounts) != 1 || status.Accounts[0].Email != nil || status.Accounts[0].Label != "ChatGPT" ||
				status.Accounts[0].Active == nil || !*status.Accounts[0].Active {
				t.Fatalf("expected only the active credential type, got %+v", status.Accounts)
			}
		} else if len(status.Accounts) != 0 {
			t.Fatalf("unexpected account: %+v", status.Accounts)
		}
	}
	query(acp.AuthStateAuthenticated)
	agent.codex.dispatchNotification("account/updated", json.RawMessage(`{"authMode":null}`))
	select {
	case update := <-client.updates:
		if update.State != acp.AuthStateUnauthenticated || len(update.Accounts) > 0 {
			t.Fatalf("status change = %+v", update)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	query(acp.AuthStateNotRequired)
	query(acp.AuthStateUnknown)
}

func TestCustomProviderAuthStatus(t *testing.T) {
	for _, tc := range []struct {
		provider string
		key      string
		env      []string
		want     acp.AuthState
	}{
		{"wingman", "WINGMAN_TOKEN", []string{"WINGMAN_TOKEN=-"}, acp.AuthStateNotRequired},
		{"wingman", "WINGMAN_TOKEN", []string{"WINGMAN_TOKEN=secret"}, acp.AuthStateAuthenticated},
		{"custom", "PROVIDER_TOKEN", []string{"PROVIDER_TOKEN=secret"}, acp.AuthStateAuthenticated},
		{"custom", "PROVIDER_TOKEN", []string{"OTHER=secret"}, acp.AuthStateUnauthenticated},
		{"custom", "", []string{"OTHER=secret"}, acp.AuthStateUnknown},
	} {
		got := providerAuthStatus(map[string]any{"model_provider": tc.provider, "model_providers": map[string]any{
			tc.provider: map[string]any{"env_key": tc.key, "base_url": "https://example.org/secret"},
		}}, tc.env)
		if got.State != tc.want {
			t.Fatalf("provider %q, got %s, want %s", tc.provider, got.State, tc.want)
		}
		if got.State == acp.AuthStateAuthenticated && (len(got.Accounts) != 1 || got.Accounts[0].Label != "Provider API key") {
			t.Fatal("expected only a generic credential label")
		}
	}
}
