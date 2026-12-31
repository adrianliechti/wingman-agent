package hostmcp

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/httpclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBridgeRoutesOnlyToRegisteredSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var bridge Bridge
	defer bridge.Close()
	impl := &mcp.Implementation{Name: "test", Version: "1"}
	connect := func(which string, useHTTP bool) (*mcp.ClientSession, func()) {
		t.Helper()
		server := mcp.NewServer(impl, nil)
		server.AddTool(&mcp.Tool{Name: "test", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: which + string(req.Params.Arguments)}}}, nil
		})
		spec, revoke, err := bridge.Register(server, useHTTP)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(revoke)
		var transport mcp.Transport
		if useHTTP {
			h := spec.Http
			if h == nil || h.Name != Name || len(h.Headers) != 1 {
				t.Fatal("missing authenticated HTTP server")
			}
			client, err := httpclient.WithOriginHeaders(nil, h.Url, map[string]string{h.Headers[0].Name: h.Headers[0].Value})
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct{ origin, auth string }{{}, {"", "Bearer invalid"}, {"https://other.test", h.Headers[0].Value}} {
				req, _ := http.NewRequestWithContext(ctx, "POST", h.Url, nil)
				req.Header.Set("Authorization", tc.auth)
				req.Header.Set("Origin", tc.origin)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusNotFound {
					t.Fatalf("unexpected response to unauthorized request: %d", resp.StatusCode)
				}
			}
			transport = &mcp.StreamableClientTransport{Endpoint: h.Url, HTTPClient: client}
		} else {
			s := spec.Stdio
			if s == nil || s.Name != Name || len(s.Args) != 1 || s.Args[0] != stdioArg {
				t.Fatal("missing private stdio helper")
			}
			cmd := exec.CommandContext(ctx, s.Command, s.Args...)
			cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
			for _, v := range s.Env {
				cmd.Env = append(cmd.Env, v.Name+"="+v.Value)
			}
			transport = &mcp.CommandTransport{Command: cmd}
		}
		s, err := mcp.NewClient(impl, nil).Connect(ctx, transport, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s, revoke
	}
	first, revoke := connect("first", true)
	defer first.Close()
	second, release := connect("second", false)
	defer second.Close()
	call := func(s *mcp.ClientSession, want string) {
		t.Helper()
		result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "test", Arguments: map[string]string{"x": "y"}})
		if want == "" {
			if err == nil && !result.IsError {
				t.Fatal("call succeeded after revocation")
			}
			return
		}
		if err != nil || result.IsError || len(result.Content) != 1 || result.Content[0].(*mcp.TextContent).Text != want+`{"x":"y"}` {
			t.Fatalf("call %q = %+v, %v", want, result, err)
		}
	}
	call(first, "first")
	call(second, "second")
	revoke()
	call(first, "")
	call(second, "second")
	release()
	call(second, "")
}
