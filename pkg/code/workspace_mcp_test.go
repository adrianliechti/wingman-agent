package code

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestWorkspaceMCPServersReportStateScopeAndTools(t *testing.T) {
	testenv.WingmanHome(t)
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")

	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(globalMCPConfigPath(vfs.Host), `{"mcpServers": {
		"broken": {"command": "`+filepath.ToSlash(missing)+`", "args": ["--stdio"], "env": {"TOKEN": "secret"}},
		"remote": {"url": "http://user:secret@127.0.0.1:1/mcp?key=secret", "transport": "sse", "headers": {"Authorization": "Bearer secret"}}
	}}`)
	writeFile(filepath.Join(dir, "mcp.json"), `{"mcpServers": {"local": {"command": "`+filepath.ToSlash(missing)+`"}}}`)

	manager := (&Workspace{RootPath: dir}).loadMCP()
	if manager == nil {
		t.Fatal("no MCP manager")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "lookup", Description: "Look something up"},
		func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
			return &sdkmcp.CallToolResult{}, nil, nil
		})
	clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	clientSession, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}

	w := &Workspace{RootPath: dir, MCP: manager}
	defer w.Close()
	var changes atomic.Int32
	w.SetMCPChangedHandler(func() { changes.Add(1) })

	for _, server := range w.MCPServers() {
		if server.State != mcp.StatePending || len(server.Tools) != 0 {
			t.Fatalf("%s before start = %+v", server.Name, server)
		}
	}

	manager.AddSession("live", clientSession)
	if err := w.InitMCP(ctx); err == nil {
		t.Fatal("broken servers started")
	}
	if changes.Load() == 0 {
		t.Fatal("no change was reported")
	}

	servers := map[string]MCPServer{}
	var order []string
	for _, server := range w.MCPServers() {
		servers[server.Name] = server
		order = append(order, server.Name)
	}
	if want := []string{"broken", "live", "local", "remote"}; !slices.Equal(order, want) {
		t.Fatalf("servers = %v, want %v", order, want)
	}

	broken := servers["broken"]
	if broken.State != mcp.StateFailed || broken.Error == "" || broken.Scope != "global" || broken.Transport != "stdio" || broken.Target != filepath.ToSlash(missing)+" --stdio" {
		t.Errorf("broken = %+v", broken)
	}
	local := servers["local"]
	if local.State != mcp.StateUnapproved || local.Scope != "project" {
		t.Errorf("local = %+v", local)
	}
	remote := servers["remote"]
	if remote.State != mcp.StateFailed || remote.Transport != "sse" || remote.Target != "http://127.0.0.1:1/mcp?[redacted]" || strings.Contains(remote.Error, "secret") {
		t.Errorf("remote = %+v", remote)
	}
	live := servers["live"]
	if live.State != mcp.StateConnected || len(live.Tools) != 1 || live.Tools[0] != (MCPTool{Name: "lookup", Description: "Look something up"}) {
		t.Errorf("live = %+v", live)
	}

	if (&Workspace{}).MCPServers() != nil {
		t.Error("workspace without MCP lists servers")
	}
}

func TestWorkspaceMCPToolOutlivesItsSession(t *testing.T) {
	testenv.WingmanHome(t)
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "ping", Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true}},
		func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "pong"}}}, nil, nil
		})
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, &sdkmcp.StreamableHTTPOptions{SessionTimeout: 200 * time.Millisecond})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	manager := mcp.NewManager(&mcp.Config{Servers: map[string]mcp.ServerConfig{
		"remote": {URL: httpServer.URL, Headers: map[string]string{"Authorization": "Bearer test"}},
	}})
	w := &Workspace{RootPath: t.TempDir(), MCP: manager}
	defer w.Close()
	if err := w.InitMCP(t.Context()); err != nil {
		t.Fatal(err)
	}
	tools, _ := w.ManagedTools()
	if len(tools) != 1 || tools[0].Name != "remote_ping" {
		t.Fatalf("tools = %v", tools)
	}

	for range 2 {
		result, err := tools[0].Execute(t.Context(), nil)
		if err != nil || result.Content.Text() != "pong" {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestHangingMCPServerLeavesTheToolsOfOthers(t *testing.T) {
	testenv.WingmanHome(t)
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "lookup", Description: "Look something up"},
		func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
			return &sdkmcp.CallToolResult{}, nil, nil
		})
	healthy := httptest.NewServer(sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil))
	defer healthy.Close()
	release := make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer hanging.Close()
	defer close(release)

	if err := os.MkdirAll(filepath.Dir(globalMCPConfigPath(vfs.Host)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalMCPConfigPath(vfs.Host), []byte(`{"mcpServers": {"healthy": {"url": "`+healthy.URL+`"}, "hanging": {"url": "`+hanging.URL+`"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w := &Workspace{RootPath: dir, MCP: (&Workspace{RootPath: dir}).loadMCP()}
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := w.InitMCP(ctx); err == nil || ctx.Err() == nil {
		t.Fatalf("the hanging server did not use up the time: %v", err)
	}
	for _, server := range w.MCPServers() {
		if want := map[string]int{"healthy": 1}[server.Name]; len(server.Tools) != want {
			t.Errorf("%s has %d tools, want %d", server.Name, len(server.Tools), want)
		}
	}
}
