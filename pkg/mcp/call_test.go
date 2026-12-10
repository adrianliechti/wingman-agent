package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func callParams(name string) *sdkmcp.CallToolParams {
	return &sdkmcp.CallToolParams{Name: name, Arguments: map[string]any{}}
}

func pingServer() *sdkmcp.Server {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "ping"},
		func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "pong"}}}, nil, nil
		})
	return server
}

func remote(url string) ServerConfig {
	return ServerConfig{URL: url, Headers: map[string]string{"Authorization": "Bearer test"}}
}

func TestExpiredHTTPSessionIsReplacedWithinTheCall(t *testing.T) {
	server := pingServer()
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, &sdkmcp.StreamableHTTPOptions{SessionTimeout: 200 * time.Millisecond})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	manager := NewManager(&Config{Servers: map[string]ServerConfig{"remote": remote(httpServer.URL)}})
	defer manager.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := manager.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	first := manager.Session("remote")
	if first.ID() == "" {
		t.Skip("the server keeps no session")
	}
	time.Sleep(500 * time.Millisecond)

	result, err := manager.CallTool(ctx, "remote", callParams("ping"))
	if err != nil || result.IsError {
		t.Fatalf("call on an expired session: %+v, %v", result, err)
	}
	if second := manager.Session("remote"); second == nil || second == first {
		t.Fatal("the expired session was not replaced")
	}
}

// failPOSTs answers the first POSTs of a method with an overload status.
func failPOSTs(next http.Handler, method string, failures int32, status int) http.Handler {
	var left atomic.Int32
	left.Store(failures)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var msg struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(body, &msg) == nil && msg.Method == method && left.Add(-1) >= 0 {
				w.WriteHeader(status)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func TestOverloadedHTTPServerIsRetried(t *testing.T) {
	server := pingServer()
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil)
	connecting := httptest.NewServer(failPOSTs(handler, "initialize", 2, http.StatusServiceUnavailable))
	defer connecting.Close()
	listing := httptest.NewServer(failPOSTs(handler, "tools/list", 1, http.StatusTooManyRequests))
	defer listing.Close()

	manager := NewManager(&Config{Servers: map[string]ServerConfig{
		"connecting": remote(connecting.URL),
		"listing":    remote(listing.URL),
	}})
	defer manager.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := manager.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if status := manager.Status("connecting"); status.ConnectDuration < retryDelays[0]+retryDelays[1] {
		t.Errorf("connect after two refusals took %s", status.ConnectDuration)
	}
	if tools, err := manager.ListTools(ctx, "listing"); err != nil || len(tools) != 1 {
		t.Fatalf("tools = %v, err = %v", tools, err)
	}
}

func TestUnreachableHTTPServerCountsAsTransient(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + listener.Addr().String()
	listener.Close()

	manager := NewManager(&Config{Servers: map[string]ServerConfig{"down": remote(url)}})
	defer manager.Close()
	err = manager.Connect(t.Context())
	if err == nil || !transient(err) {
		t.Fatalf("connect error = %v", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("connect waited for its timeout: %v", err)
	}
}
