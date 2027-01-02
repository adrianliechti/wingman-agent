package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	sdk "github.com/microsoft/agent-host-protocol/clients/go/ahp"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// protectedMCPEndpoint serves a tool to holders of the token "good".
func protectedMCPEndpoint(t *testing.T) string {
	t.Helper()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "guarded"}, func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
		return &sdkmcp.CallToolResult{}, nil, nil
	})
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil)
	var endpoint *httptest.Server
	endpoint = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/meta":
			writeJSON(w, map[string]any{"resource": endpoint.URL + "/mcp", "authorization_servers": []string{endpoint.URL}})
		case r.URL.Path != "/mcp":
			http.NotFound(w, r)
		case r.Header.Get("Authorization") != "Bearer good":
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata=%q, scope="read write"`, endpoint.URL+"/meta"))
			w.WriteHeader(http.StatusUnauthorized)
		default:
			handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(endpoint.CloseClientConnections)
	return endpoint.URL + "/mcp"
}

func TestAHPSessionsPublishAndControlMCPServers(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	var requests atomic.Int32
	open, guarded := mcpTestEndpoint(t, "one", &requests), protectedMCPEndpoint(t)
	config := fmt.Sprintf(`{"mcpServers": {
		"open": {"url": %q, "headers": {"X-Key": "secret"}},
		"guarded": {"url": %q, "oauth": {"clientId": "app"}}
	}}`, open, guarded)
	globalPath, err := (&code.Workspace{}).MCPConfigPath("global")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	app, root := newWorkspaceTestApp(t, nil)
	web := httptest.NewServer(app)
	t.Cleanup(web.Close)
	client := protocolTestClient(t, "ws"+strings.TrimPrefix(web.URL, "http")+"/ahp", "mcp")

	const uri = "ahp-session:/mcp"
	if err := client.Request(t.Context(), "createSession", types.CreateSessionParams{Channel: uri, Provider: new("wingman"), WorkingDirectories: []string{app.Project.directoryURI()}}, nil); err != nil {
		t.Fatal(err)
	}
	result, sub, err := client.Subscribe(t.Context(), uri)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	state := result.Snapshot.State.Session

	server := func(name string) *types.McpServerCustomization {
		for _, customization := range state.Customizations {
			if server, ok := customization.Value.(*types.McpServerCustomization); ok && server.Name == name {
				return server
			}
		}
		t.Fatalf("%s is not published: %+v", name, state.Customizations)
		return nil
	}
	status := func(name string) string {
		switch state := server(name).State.Value.(type) {
		case *types.McpServerStartingState:
			return "starting"
		case *types.McpServerReadyState:
			return "ready"
		case *types.McpServerStoppedState:
			return "stopped"
		case *types.McpServerAuthRequiredState:
			return "auth"
		case *types.McpServerErrorState:
			return "error: " + state.Error.Message
		}
		return "unknown"
	}
	waitStatus := func(name, want string) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for status(name) != want {
			select {
			case event := <-sub.Events():
				if e, ok := event.(sdk.SubscriptionEventAction); ok {
					if e.Envelope.RejectionReason != nil {
						t.Fatalf("rejected: %s", *e.Envelope.RejectionReason)
					}
					sdk.ApplyActionToSession(state, e.Envelope.Action)
				}
			case <-deadline:
				t.Fatalf("%s is %s, want %s", name, status(name), want)
			}
		}
	}
	tools := func() int {
		managed, _ := app.Project.workspace.ManagedTools()
		return len(managed)
	}

	waitStatus("open", "ready")
	waitStatus("guarded", "auth")
	auth := server("guarded").State.Value.(*types.McpServerAuthRequiredState)
	if auth.Resource.Resource != guarded || len(auth.Resource.AuthorizationServers) != 1 || strings.Join(auth.RequiredScopes, " ") != "read write" || auth.OauthClient == nil || auth.OauthClient.ClientId != "app" {
		t.Fatalf("auth = %+v", auth)
	}

	id := server("open").Id
	reviewSessionsDispatch(t, client, uri, 1, types.SessionMcpServerStopRequestedAction{Type: types.ActionTypeSessionMcpServerStopRequested, Id: id})
	waitStatus("open", "stopped")
	if tools() != 0 {
		t.Fatal("a stopped server still offers tools")
	}
	reviewSessionsDispatch(t, client, uri, 2, types.SessionMcpServerStartRequestedAction{Type: types.ActionTypeSessionMcpServerStartRequested, Id: id})
	waitStatus("open", "ready")

	toggle := func(seq int64, enabled bool) {
		reviewSessionsDispatch(t, client, uri, seq, types.SessionCustomizationToggledAction{Type: types.ActionTypeSessionCustomizationToggled, Id: id, Enablement: []types.CustomizationEnablement{{Value: &types.CustomizationEnablementWorkspace{Kind: "workspace", URI: app.Project.directoryURI(), Enabled: enabled}}}})
	}
	toggle(3, false)
	waitStatus("open", "stopped")
	// The decision outlives the window, for this project alone.
	for dir, want := range map[string]string{root: "disabled", t.TempDir(): "pending"} {
		workspace, err := code.NewWorkspace(vfs.Host, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, server := range workspace.MCPServers() {
			if server.Name == "open" && string(server.State) != want {
				t.Errorf("open in %s = %s, want %s", dir, server.State, want)
			}
		}
		workspace.Close()
	}
	toggle(4, true)
	waitStatus("open", "ready")

	target := &types.AuthenticateTarget{Value: &types.McpServerAuthenticateTarget{Kind: types.AuthenticateTargetKindMcpServer, Session: uri, CustomizationId: server("guarded").Id}}
	if err := client.Request(t.Context(), "authenticate", types.AuthenticateParams{Channel: types.RootResourceURI, Resource: "https://elsewhere.example", Token: "good", Target: target}, nil); err == nil {
		t.Fatal("a token for another resource was accepted")
	}
	if err := client.Request(t.Context(), "authenticate", types.AuthenticateParams{Channel: types.RootResourceURI, Resource: guarded, Token: "good", Target: target}, nil); err != nil {
		t.Fatal(err)
	}
	waitStatus("guarded", "ready")
}
