package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestHandleMCPServersListsStateAndTools(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)

	workDir := t.TempDir()
	config := `{"mcpServers": {"docs": {"url": "https://user:secret@mcp.example.com/mcp?key=secret", "headers": {"Authorization": "Bearer secret"}}}}`
	if err := os.WriteFile(filepath.Join(workDir, "mcp.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	workspace, err := code.NewWorkspace(vfs.Host, workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()

	server := &Server{Project: &Project{workspace: workspace}}
	response := httptest.NewRecorder()
	server.handleMCPServers(response, httptest.NewRequest("GET", "/api/workspace/mcp", nil))
	if response.Code != 200 {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}

	var entries []MCPServerEntry
	if err := json.Unmarshal(response.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	want := []MCPServerEntry{{Name: "docs", Transport: "http", Target: "https://mcp.example.com/mcp?[redacted]", Scope: "project", State: "pending", Tools: []MCPToolEntry{}, Config: &MCPServerSettings{URL: "https://mcp.example.com/mcp?[redacted]", Headers: []string{"Authorization"}}}}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("entries = %s", response.Body.String())
	}

	empty, err := code.NewWorkspace(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	response = httptest.NewRecorder()
	(&Server{Project: &Project{workspace: empty}}).handleMCPServers(response, httptest.NewRequest("GET", "/api/workspace/mcp", nil))
	if body := response.Body.String(); body != "[]\n" {
		t.Fatalf("body without servers = %q", body)
	}
}

func mcpTestEndpoint(t *testing.T, tool string, sessions *atomic.Int32) string {
	t.Helper()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: tool}, func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
		return &sdkmcp.CallToolResult{}, nil, nil
	})
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "secret" {
			http.Error(w, "no key", http.StatusForbidden)
			return
		}
		sessions.Add(1)
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(endpoint.CloseClientConnections)
	return endpoint.URL
}

func TestMCPSettingsLoadAndUnloadServers(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	app, root := newWorkspaceTestApp(t, nil)

	post := func(action, body string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest("POST", "http://localhost/api/workspace/mcp/"+action, strings.NewReader(body))
		request.Header.Set(instanceHeader, app.InstanceID())
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		return response
	}
	save := func(body string, status int) {
		t.Helper()
		if response := post("save", body); response.Code != status {
			t.Fatalf("save = %d %s, want %d", response.Code, response.Body, status)
		}
	}
	tools := func() string {
		var names []string
		managed, _ := app.Project.workspace.ManagedTools()
		for _, tool := range managed {
			names = append(names, tool.Name)
		}
		return strings.Join(names, ",")
	}
	waitTools := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); tools() != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("tools = %q, want %q; servers = %+v", tools(), want, app.Project.workspace.MCPServers())
			}
		}
	}

	var first, second atomic.Int32
	firstURL, secondURL := mcpTestEndpoint(t, "one", &first), mcpTestEndpoint(t, "two", &second)

	save(`{"name": "a", "scope": "global", "create": true, "transport": "http", "url": "`+firstURL+`?token=hidden", "headers": {"X-Key": "secret"}}`, 200)
	waitTools("a_one")
	session := app.Project.workspace.MCP.Session("a")

	// The person who saves a project server approves it.
	save(`{"name": "b", "scope": "project", "create": true, "transport": "http", "url": "`+secondURL+`", "headers": {"X-Key": "secret"}}`, 200)
	waitTools("a_one,b_two")

	save(`{"name": "a", "scope": "project", "create": true, "transport": "stdio", "command": "x"}`, 409)
	save(`{"name": "c", "scope": "project", "create": true, "transport": "http", "url": "`+secondURL+`", "headers": {"X-Key": "secret"}}`, 409)
	save(`{"name": "c d", "scope": "global", "create": true, "transport": "stdio", "command": "x"}`, 400)
	save(`{"name": "c", "scope": "elsewhere", "create": true, "transport": "stdio", "command": "x"}`, 400)
	save(`{"name": "c", "scope": "global", "create": true, "transport": "http", "url": "file:///etc"}`, 400)
	save(`{"name": "c", "scope": "global", "create": true, "transport": "stdio", "command": "x", "env": {"A": null}}`, 400)

	request := httptest.NewRequest("GET", "http://localhost/api/workspace/mcp", nil)
	request.Header.Set(instanceHeader, app.InstanceID())
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if body := response.Body.String(); response.Code != 200 || strings.Contains(body, "secret") || strings.Contains(body, "hidden") || !strings.Contains(body, `"headers":["X-Key"]`) {
		t.Fatalf("list = %d %s", response.Code, body)
	}

	// Saving what the editor was given keeps the values it was not given.
	save(`{"name": "a", "scope": "global", "transport": "http", "url": "`+firstURL+`?[redacted]", "headers": {"X-Key": null}}`, 200)
	save(`{"name": "a", "scope": "global", "transport": "http", "url": "`+firstURL+`/other?[redacted]", "headers": {"X-Key": null}}`, 400)
	path, _ := app.Project.workspace.MCPConfigPath("global")
	config, err := mcp.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Servers["a"]; got.URL != firstURL+"?token=hidden" || got.Headers["X-Key"] != "secret" {
		t.Fatalf("stored = %+v", got)
	}

	// A broken file changes nothing.
	projectFile := filepath.Join(root, "mcp.json")
	valid, err := os.ReadFile(projectFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectFile, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if response := post("reload", "{}"); response.Code != 409 {
		t.Fatalf("reload of a broken file = %d %s", response.Code, response.Body)
	}
	if tools() != "a_one,b_two" {
		t.Fatalf("tools after a failed reload = %q", tools())
	}
	if err := os.WriteFile(projectFile, valid, 0o600); err != nil {
		t.Fatal(err)
	}

	if response := post("remove", `{"name": "b", "scope": "project"}`); response.Code != 200 {
		t.Fatalf("remove = %d %s", response.Code, response.Body)
	}
	if tools() != "a_one" || app.Project.workspace.MCP.Session("b") != nil {
		t.Fatalf("removed server still offers %q", tools())
	}
	if app.Project.workspace.MCP.Session("a") != session {
		t.Fatal("an unchanged server was reconnected")
	}
	if response := post("login", `{"name": "a"}`); response.Code != 409 {
		t.Fatalf("login = %d %s", response.Code, response.Body)
	}
}
