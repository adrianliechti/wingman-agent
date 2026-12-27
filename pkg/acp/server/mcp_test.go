package server

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
)

func TestRequestedMCPConfigConvertsStdio(t *testing.T) {
	command := filepath.Join(t.TempDir(), "server")
	servers, err := requestedMCPConfig([]acp.McpServer{{Stdio: &acp.McpServerStdio{
		Name: "files", Command: command, Args: []string{"--stdio"},
		Env: []acp.EnvVariable{{Name: "TOKEN", Value: "secret"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	got := servers["files"]
	if got.Command != command || len(got.Args) != 1 || got.Args[0] != "--stdio" || got.Env["TOKEN"] != "secret" {
		t.Fatalf("stdio config = %#v", got)
	}
}

func TestRequestedMCPConfigConvertsHTTP(t *testing.T) {
	servers, err := requestedMCPConfig([]acp.McpServer{{Http: &acp.McpServerHttp{
		Name: "remote", Url: "https://example.invalid/mcp",
		Headers: []acp.HttpHeader{{Name: "Authorization", Value: "Bearer t"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := servers["remote"]; got.Transport != "streamable-http" || got.URL != "https://example.invalid/mcp" || got.Headers["Authorization"] != "Bearer t" {
		t.Fatalf("http config = %#v", got)
	}
}

// HTTP is the only remote transport of the protocol. A server of any other
// type is refused rather than left out of the session without a word.
func TestRequestedMCPConfigRejectsUnknownTransport(t *testing.T) {
	var events acp.McpServer
	if err := json.Unmarshal([]byte(`{"type":"sse","name":"events","url":"https://example.invalid/sse"}`), &events); err != nil {
		t.Fatal(err)
	}
	servers, err := requestedMCPConfig([]acp.McpServer{events})
	var rpcErr *acp.RequestError
	if !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeInvalidParams || len(servers) != 0 {
		t.Fatalf("sse server: config = %#v, error = %v", servers, err)
	}
}

func TestWorkspaceKeyIncludesRequestedMCPConfig(t *testing.T) {
	dir := t.TempDir()
	a, err := requestedMCPConfig([]acp.McpServer{{Stdio: &acp.McpServerStdio{Name: "a", Command: filepath.Join(dir, "one")}}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := requestedMCPConfig([]acp.McpServer{{Stdio: &acp.McpServerStdio{Name: "a", Command: filepath.Join(dir, "two")}}})
	if err != nil {
		t.Fatal(err)
	}
	if workspaceKey("/workspace", nil) != "/workspace" {
		t.Fatal("empty MCP config changed the legacy workspace key")
	}
	if workspaceKey("/workspace", a) == workspaceKey("/workspace", b) {
		t.Fatal("different MCP configurations shared a workspace key")
	}
}

func TestMissingRequestedMCPServers(t *testing.T) {
	requested := map[string]mcp.ServerConfig{"available": {}, "missing": {}}
	connected := map[string]bool{"available": true, "unrelated": true}
	missing := missingRequestedMCPServers(requested, connected)
	if len(missing) != 1 || missing[0] != "missing" {
		t.Fatalf("missingRequestedMCPServers() = %q", missing)
	}
}
