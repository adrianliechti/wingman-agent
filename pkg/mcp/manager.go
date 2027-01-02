package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/pkg/httpclient"
	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type Manager struct {
	fsys vfs.System
	*Config

	Dir string

	// TrustRequired records configuration sources that must be approved before connecting.
	TrustRequired map[string]string

	// Credentials holds OAuth state for remote servers.
	Credentials *CredentialStore

	elicit atomic.Pointer[ElicitFunc]

	toolListChanged atomic.Pointer[ToolListChangedFunc]
	statusChanged   atomic.Pointer[func()]
	telemetry       atomic.Pointer[telemetry.Telemetry]

	// mu also guards Servers and TrustRequired once the manager is shared.
	mu                  sync.RWMutex
	closed              bool
	status              map[string]Status
	sessions            map[string]*mcp.ClientSession
	sessionObservations map[*mcp.ClientSession]*telemetry.MCPSession
	lost                map[string]bool
	gates               map[string]chan struct{}

	// held servers stay disconnected until released: disabled or stopped.
	held map[string]State
	// closing holds the end of each detached session: a server's next session
	// waits for its last one, which may own a port or a lock.
	closing map[string]chan struct{}
	tokens  map[string]*oauth2.Token
	logins  map[string]LoginRequirement
}

type ToolListChangedFunc func(serverName string)

var errClosed = errors.New("MCP manager is closed")

func NewManager(cfg *Config) *Manager {
	return NewManagerIn(vfs.Host, cfg)
}

// Diagnostics is the destination for non-fatal MCP tool warnings.
func (m *Manager) Diagnostics() io.Writer { return hostenv.Diagnostics(m.fsys) }

// NewManagerIn shares credentials with the workspace and starts stdio servers
// only when the working directory is usable by a native process.
func NewManagerIn(fsys vfs.System, cfg *Config) *Manager {
	return &Manager{
		fsys:   fsys,
		Config: cfg,

		Credentials: defaultCredentialStore(fsys),

		status:              make(map[string]Status),
		sessions:            make(map[string]*mcp.ClientSession),
		sessionObservations: make(map[*mcp.ClientSession]*telemetry.MCPSession),
		lost:                make(map[string]bool),
		gates:               make(map[string]chan struct{}),

		held:    make(map[string]State),
		closing: make(map[string]chan struct{}),
		tokens:  make(map[string]*oauth2.Token),
		logins:  make(map[string]LoginRequirement),
	}
}

// Connect asks for approvals one at a time, then starts the servers together.
func (m *Manager) Connect(ctx context.Context, authorize ...func(context.Context, string, ServerConfig) error) error {
	var errs []error
	var names []string

	servers, trustRequired := m.Configured()
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		if m.Session(name) != nil || m.isHeld(name) {
			continue
		}
		if trustRequired[name] != "" {
			if len(authorize) == 0 || authorize[0] == nil {
				err := fmt.Errorf("MCP server %s requires approval of %s", name, trustRequired[name])
				m.setStatus(name, StateUnapproved, err, 0)
				errs = append(errs, err)
				continue
			}
			if err := authorize[0](ctx, name, servers[name]); err != nil {
				m.setStatus(name, StateUnapproved, err, 0)
				errs = append(errs, err)
				continue
			}
		}
		names = append(names, name)
	}

	results := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		server := servers[name]
		wg.Go(func() { results[i] = m.connect(ctx, name, server) })
	}
	wg.Wait()

	return errors.Join(append(errs, results...)...)
}

// Configured returns a snapshot of the servers and the sources they need approval of.
func (m *Manager) Configured() (servers map[string]ServerConfig, trustRequired map[string]string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return maps.Clone(m.Servers), maps.Clone(m.TrustRequired)
}

func (m *Manager) server(name string) (ServerConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	server, ok := m.Servers[name]
	return server, ok
}

// Update replaces the configuration and disconnects the servers that were
// removed or changed, returning their names. Unchanged servers keep their
// sessions. New and changed servers connect with the next Connect.
func (m *Manager) Update(servers map[string]ServerConfig, trustRequired map[string]string) []string {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	var stale []string
	for name, server := range m.Servers {
		next, ok := servers[name]
		if ok && reflect.DeepEqual(server, next) && m.TrustRequired[name] == trustRequired[name] {
			continue
		}
		stale = append(stale, name)
		m.detach(name)
		delete(m.held, name)
		delete(m.tokens, name)
	}
	m.Servers, m.TrustRequired = maps.Clone(servers), maps.Clone(trustRequired)
	m.mu.Unlock()
	return stale
}

// detach forgets a server's session and status. The session closes in the
// background, as a server may take long to answer. Caller holds m.mu.
func (m *Manager) detach(name string) {
	if session := m.sessions[name]; session != nil {
		delete(m.sessions, name)
		delete(m.sessionObservations, session)
		previous, done := m.closing[name], make(chan struct{})
		m.closing[name] = done
		go func() {
			_ = session.Close()
			if previous != nil {
				<-previous
			}
			close(done)
		}()
	}
	delete(m.status, name)
	delete(m.lost, name)
	delete(m.logins, name)
}

func (m *Manager) isHeld(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.held[name] != ""
}

// Offers reports whether a server's tools may be used: it is configured or
// connected, and not held.
func (m *Manager) Offers(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, configured := m.Servers[name]
	return m.held[name] == "" && (configured || m.sessions[name] != nil)
}

// Hold disconnects a server and keeps it so, in the given state, until Release.
func (m *Manager) Hold(name string, state State) {
	m.mu.Lock()
	m.held[name] = state
	m.detach(name)
	m.mu.Unlock()
	m.notifyStatus()
}

// Release lets a held server connect again, and disconnects one that runs, so
// that the next Connect starts it afresh.
func (m *Manager) Release(name string) {
	m.mu.Lock()
	delete(m.held, name)
	m.detach(name)
	m.mu.Unlock()
	m.notifyStatus()
}

func (m *Manager) AddServer(ctx context.Context, name string, server ServerConfig) error {
	m.mu.Lock()
	if m.Servers == nil {
		m.Servers = make(map[string]ServerConfig)
	}
	m.Servers[name] = server
	m.mu.Unlock()
	return m.connect(ctx, name, server)
}

func (m *Manager) AddSession(name string, session *mcp.ClientSession) {
	server, _ := m.server(name)
	if session != nil && !m.addSession(context.Background(), name, session, server, 0) {
		_ = session.Close()
	}
}

func (m *Manager) addSession(ctx context.Context, name string, session *mcp.ClientSession, server ServerConfig, took time.Duration) bool {
	var observation *telemetry.MCPSession
	if tel := m.telemetry.Load(); tel != nil {
		observation = tel.StartMCPSession(ctx, mcpSessionRequest(session, server))
	}
	m.mu.Lock()
	// The server may have been removed, changed or stopped while its session was dialed.
	if m.closed || m.held[name] != "" || !reflect.DeepEqual(m.Servers[name], server) {
		m.mu.Unlock()
		if observation != nil {
			observation.End(telemetry.Outcome{Err: errClosed})
		}
		return false
	}
	m.sessions[name] = session
	if observation != nil {
		m.sessionObservations[session] = observation
	}
	m.mu.Unlock()
	m.setStatus(name, StateConnected, nil, took)

	go func() {
		err := session.Wait()
		if observation != nil {
			observation.End(telemetry.Outcome{Err: err})
		}
		if m.drop(name, session) {
			m.setStatus(name, StateDisconnected, err, 0)
		}
	}()
	return true
}

// drop forgets an ended session; the next operation on its server connects anew.
func (m *Manager) drop(name string, session *mcp.ClientSession) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[name] != session {
		return false
	}
	delete(m.sessions, name)
	delete(m.sessionObservations, session)
	if !m.closed {
		m.lost[name] = true
	}
	return true
}

// SetTelemetry instruments clients created by this manager. It should normally
// be called before Connect so initialization is covered as well.
func (m *Manager) SetTelemetry(tel *telemetry.Telemetry) {
	m.telemetry.Store(tel)
}

func (m *Manager) SetToolListChangedHandler(handler ToolListChangedFunc) {
	if handler == nil {
		m.toolListChanged.Store(nil)
		return
	}
	m.toolListChanged.Store(&handler)
}

// Close ends every session; a closed manager connects nothing anymore.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	sessions := make([]*mcp.ClientSession, 0, len(m.sessions))
	observations := make([]*telemetry.MCPSession, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
		observations = append(observations, m.sessionObservations[session])
	}
	closing := slices.Collect(maps.Values(m.closing))
	m.mu.Unlock()

	var wg sync.WaitGroup
	for i, session := range sessions {
		wg.Go(func() {
			if observations[i] != nil {
				observations[i].End(telemetry.Outcome{})
			}
			_ = session.Close()
		})
	}
	wg.Wait()
	for _, done := range closing {
		waitClosed(context.Background(), done)
	}
}

// closeTimeout covers the shutdown of a stdio server; a remote one that does
// not answer is not waited for any longer.
const closeTimeout = 5 * time.Second

func waitClosed(ctx context.Context, done <-chan struct{}) {
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(closeTimeout):
	}
}

func (m *Manager) Sessions() map[string]*mcp.ClientSession {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make(map[string]*mcp.ClientSession, len(m.sessions))
	maps.Copy(result, m.sessions)
	return result
}

func (m *Manager) Session(name string) *mcp.ClientSession {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sessions[name]
}

// connectTimeout bounds one server's start and handshake.
const connectTimeout = 30 * time.Second

const legacyProtocolVersion = "2025-11-25"

func (m *Manager) connect(ctx context.Context, name string, server ServerConfig) error {
	gate := m.gate(name)
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	defer func() { <-gate }()

	m.mu.RLock()
	closed, connected, lost, held, closing := m.closed, m.sessions[name] != nil, m.lost[name], m.held[name], m.closing[name]
	m.mu.RUnlock()
	if closed {
		return fmt.Errorf("MCP server %s: %w", name, errClosed)
	}
	if connected {
		return nil
	}
	if held != "" {
		return fmt.Errorf("MCP server %s is %s", name, held)
	}

	m.setStatus(name, StateConnecting, nil, 0)
	waitClosed(ctx, closing)
	start := time.Now()

	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	session, err := m.dial(ctx, name, server)
	took := time.Since(start)

	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && parent.Err() == nil {
			err = fmt.Errorf("no answer within %s: %w", connectTimeout, err)
		}
		m.setFailed(name, err, took)
		return Redact(fmt.Errorf("%s: %w", name, err))
	}

	if !m.addSession(ctx, name, session, server, took) {
		_ = session.Close()
		m.mu.RLock()
		closed = m.closed
		m.mu.RUnlock()
		if closed {
			return fmt.Errorf("MCP server %s: %w", name, errClosed)
		}
		return fmt.Errorf("MCP server %s: stopped or changed while connecting", name)
	}
	// A new session may offer other tools than the one it replaces.
	if handler := m.toolListChanged.Load(); lost && handler != nil {
		(*handler)(name)
	}

	return nil
}

func (m *Manager) dial(ctx context.Context, name string, server ServerConfig) (*mcp.ClientSession, error) {
	if server.Command != "" && !hostenv.CanExecute(m.fsys) {
		return nil, fmt.Errorf("stdio MCP servers require native process support: %w", errors.ErrUnsupported)
	}
	client := m.newClient(name, server)

	handler, err := m.oauthHandler(name, server)

	if err != nil {
		return nil, err
	}

	var session *mcp.ClientSession
	var started bool

	err = retry(ctx, func() error {
		transport, err := createTransport(server, m.Dir, handler)

		if err != nil {
			return err
		}

		session, err = client.Connect(ctx, transport, nil)

		if stdio, ok := transport.(*stdioTransport); ok {
			started = stdio.started
		}
		return err
	})

	if err == nil || !started || ctx.Err() != nil {
		return session, err
	}

	// Older servers may exit or refuse initialize after server/discover; a fresh process gets initialize first.
	transport, terr := createTransport(server, m.Dir, handler)

	if terr != nil {
		return nil, err
	}

	if legacy, lerr := client.Connect(ctx, transport, &mcp.ClientSessionOptions{ProtocolVersion: legacyProtocolVersion}); lerr == nil {
		return legacy, nil
	}

	return nil, err
}

func (m *Manager) gate(name string) chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()

	gate := m.gates[name]
	if gate == nil {
		gate = make(chan struct{}, 1)
		m.gates[name] = gate
	}
	return gate
}

func (m *Manager) newClient(name string, servers ...ServerConfig) *mcp.Client {
	client := mcp.NewClient(&mcp.Implementation{
		Name:    "wingman",
		Version: "1.0.0",
	}, &mcp.ClientOptions{
		ElicitationHandler: m.handleElicitation,
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			if handler := m.toolListChanged.Load(); handler != nil {
				(*handler)(name)
			}
		},
	})
	if tel := m.telemetry.Load(); tel != nil {
		var server ServerConfig
		if len(servers) > 0 {
			server = servers[0]
		}
		client.AddSendingMiddleware(mcpClientTelemetryMiddleware(tel, mcpTransport(server)))
		client.AddReceivingMiddleware(mcpServerTelemetryMiddleware(tel, mcpTransport(server)))
	}
	return client
}

// oauthHandler equips remote servers with stored credentials. Without a
// usable token the flow fails and points the user at 'wingman mcp login'.
func (m *Manager) oauthHandler(name string, server ServerConfig) (auth.OAuthHandler, error) {
	if server.URL == "" || hasAuthorizationHeader(server.Headers) {
		return nil, nil
	}

	store := m.Credentials

	if store == nil {
		store = defaultCredentialStore(m.fsys)
	}

	m.mu.RLock()
	token := m.tokens[name]
	m.mu.RUnlock()

	handler, err := newOAuthHandler(oauthOptions{
		store:  store,
		server: server,
		token:  token,
		fetcher: func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return nil, fmt.Errorf("%w: run 'wingman mcp login %s'", ErrLoginRequired, name)
		},
	})
	if err != nil {
		return nil, err
	}
	return &loginRecorder{OAuthHandler: handler, manager: m, name: name, server: server, token: token}, nil
}

func createTransport(server ServerConfig, dir string, handler auth.OAuthHandler) (mcp.Transport, error) {
	if server.Dir != "" {
		dir = server.Dir
	}

	if server.Command != "" {
		cmd := exec.Command(server.Command, server.Args...)
		cmd.Dir = dir
		if len(server.Env) > 0 {
			cmd.Env = os.Environ()
			for _, name := range slices.Sorted(maps.Keys(server.Env)) {
				cmd.Env = append(cmd.Env, name+"="+server.Env[name])
			}
		}

		return &stdioTransport{cmd: cmd}, nil
	}

	if server.URL != "" {
		httpClient := http.DefaultClient

		if len(server.Headers) > 0 {
			var err error
			httpClient, err = httpclient.WithOriginHeaders(http.DefaultClient, server.URL, server.Headers)
			if err != nil {
				return nil, err
			}
		}

		httpClient = withRetryableStatus(httpClient)

		if server.Transport == "sse" {
			// The SSE transport has no OAuth hook, so stored tokens ride on the client.
			if handler != nil {
				if ts, err := handler.TokenSource(context.Background()); err == nil && ts != nil {
					client := *httpClient
					client.Transport = &oauth2.Transport{Source: ts, Base: httpClient.Transport}
					httpClient = &client
				}
			}

			return &mcp.SSEClientTransport{
				Endpoint: server.URL,

				HTTPClient: httpClient,
			}, nil
		}

		return &mcp.StreamableClientTransport{
			Endpoint: server.URL,

			HTTPClient: httpClient,

			OAuthHandler: handler,
		}, nil
	}

	return nil, fmt.Errorf("no command or url configured")
}
