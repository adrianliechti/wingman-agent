// Package hostmcp connects an ACP agent to the tools of its Wingman chat.
package hostmcp

import (
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const Name = "wingman_host"

// A Bridge shares one loopback listener between the sessions of one agent.
// The credential, never a tool argument or a caller-provided session ID,
// selects the chat. No workspace or desktop host credentials are forwarded.
type Bridge struct {
	mu       sync.Mutex
	server   *http.Server
	address  string
	handlers map[string]http.Handler
	closed   bool
}

// Register makes discovery possible even during session/new, before the
// agent has assigned its session ID. The caller revokes failed setups too.
func (b *Bridge) Register(server *mcp.Server, useHTTP bool) (acp.McpServer, func(), error) {
	var executable string
	if !useHTTP {
		var err error
		executable, err = os.Executable()
		if err != nil {
			return acp.McpServer{}, nil, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return acp.McpServer{}, nil, errors.New("host tool bridge closed")
	}
	if b.server == nil {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return acp.McpServer{}, nil, err
		}
		b.address = l.Addr().String()
		b.handlers = make(map[string]http.Handler)
		b.server = &http.Server{
			Handler: http.HandlerFunc(b.serve), ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: 15 * time.Second, IdleTimeout: time.Minute,
		}
		go b.server.Serve(l)
	}
	token := rand.Text()
	key := "Bearer " + token
	b.handlers[key] = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, PropagateRequestCancellation: true})
	revoke := func() {
		b.mu.Lock()
		delete(b.handlers, key)
		b.mu.Unlock()
	}
	if useHTTP {
		return acp.McpServer{Http: &acp.McpServerHttp{
			Name: Name, Url: "http://" + b.address + "/mcp",
			Headers: []acp.HttpHeader{{Name: "Authorization", Value: key}},
		}}, revoke, nil
	}
	_, port, _ := net.SplitHostPort(b.address)
	return acp.McpServer{Stdio: &acp.McpServerStdio{
		Name: Name, Command: executable, Args: []string{stdioArg},
		Env: []acp.EnvVariable{{Name: portEnv, Value: port}, {Name: tokenEnv, Value: token}},
	}}, revoke, nil
}

func (b *Bridge) serve(w http.ResponseWriter, r *http.Request) {
	if r.Host != b.address || r.URL.Path != "/mcp" || r.Header.Get("Origin") != "" {
		http.NotFound(w, r)
		return
	}
	b.mu.Lock()
	handler := b.handlers[r.Header.Get("Authorization")]
	b.mu.Unlock()
	if handler == nil {
		http.Error(w, "invalid host tool credential", http.StatusUnauthorized)
		return
	}
	handler.ServeHTTP(w, r)
}

func (b *Bridge) Close() {
	b.mu.Lock()
	b.closed = true
	clear(b.handlers)
	srv := b.server
	b.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}
