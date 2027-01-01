package server

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/google/uuid"
)

// DefaultHostPort is the preferred port of the standalone protocol host.
const DefaultHostPort = 9100

type HostOptions struct {
	// Token must accompany every connection when set.
	Token string
	// Idle is how long a project stays open without clients or work: 15 minutes when zero.
	Idle time.Duration

	// folder is the one folder the host of a server started in it shows.
	folder string
}

// Host serves AHP for any project, opening one when a session names its directory.
type Host struct {
	ctx        context.Context
	cancel     context.CancelFunc
	id         string // this host process, which a reconnecting window recognizes
	token      string
	handler    http.Handler
	background sync.WaitGroup
	closeOnce  sync.Once

	mu            sync.Mutex
	creating      map[string]chan struct{} // sessions being created, closed when done
	seq           int64
	clients       map[*connection]struct{}
	sessions      map[string]*Session
	chats         map[string]*Chat
	aliases       map[string]sessionAlias // sessions by URI
	chatAliases   map[string]sessionAlias // forked chats by chat URI
	versions      map[string]clientVersion
	web           *Project // the project the host's web UI shows; it stays open and hears of its files
	projects      map[string]*Project
	open          func(dir string) (*Project, error)
	projectMu     sync.Mutex               // serializes project startup and teardown, outside mu
	worktrees     map[string]worktreeGrant // explicitly opened linked projects, protected by projectMu
	worktreesRoot string                   // resolved once for display names, never used to authorize a checkout
	terminalMu    sync.Mutex               // orders terminal creation: a name is claimed in every project at once
	aliasWrites   aliasStore               // pending writes of aliases, of open and closed projects
	home          string                   // where clients start choosing a folder, and sessions that name none work
	folder        string                   // the only folder a server started in it shows; a host without one opens every folder

	everywhereMu sync.Mutex
	everywhere   map[string]*everywhereListing // agents' sessions of every folder, by provider
}

func NewHost(ctx context.Context, opts *HostOptions) (*Host, error) {
	if opts == nil {
		opts = new(HostOptions)
	}
	// A host opens every folder, and clients start choosing one in the home
	// directory; the host of a server started in one folder shows no other.
	home := opts.folder
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return nil, err
		}
	}
	if info, err := os.Stat(home); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", home)
	}
	h := newHost(ctx)
	h.token = opts.Token
	h.home = canonicalPath(home)
	if opts.folder != "" {
		h.folder = h.home
	}
	h.open = func(dir string) (*Project, error) {
		if info, err := os.Stat(dir); err != nil {
			return nil, err
		} else if !info.IsDir() {
			return nil, ahp.InvalidParams("working directory is not a directory")
		}
		return h.newProject(dir)
	}
	h.loadSavedSessions()

	idle := cmp.Or(opts.Idle, 15*time.Minute)
	h.background.Go(func() {
		ticker := time.NewTicker(idle)
		defer ticker.Stop()
		for {
			select {
			case <-h.ctx.Done():
				return
			case <-ticker.C:
				h.closeIdle(idle)
			}
		}
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ahp", h.handleAHP)
	h.handler = LocalHostOnly(mux)
	return h, nil
}

// newHost initializes ownership without starting projects, timers or listeners.
func newHost(ctx context.Context) *Host {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	root, err := layout.WingmanPath("worktrees")
	if err == nil {
		root = canonicalPath(root)
	}
	return &Host{
		ctx: ctx, cancel: cancel,
		worktreesRoot: root,
		id:            uuid.NewString(),
		creating:      map[string]chan struct{}{},
		clients:       map[*connection]struct{}{},
		sessions:      map[string]*Session{},
		chats:         map[string]*Chat{},
		aliases:       map[string]sessionAlias{},
		chatAliases:   map[string]sessionAlias{},
		versions:      map[string]clientVersion{},
		projects:      map[string]*Project{},
		worktrees:     map[string]worktreeGrant{},
		everywhere:    map[string]*everywhereListing{},
	}
}

func (h *Host) handleAHP(w http.ResponseWriter, r *http.Request) {
	if !validToken(r, h.token) {
		http.Error(w, "connection token required", http.StatusUnauthorized)
		return
	}
	h.serve(w, r)
}

func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.handler.ServeHTTP(w, r)
}

func (h *Host) Run(ctx context.Context, port int) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	defer h.Close()

	listeners, err := listenLocal(port, DefaultHostPort)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "AHP endpoint: ws://localhost:%d/ahp\n", listeners[0].Addr().(*net.TCPAddr).Port)
	return serveLocal(h, listeners, ctx, h.ctx)
}

func (h *Host) Close() {
	h.closeOnce.Do(func() {
		h.cancel()
		h.mu.Lock()
		for _, p := range h.projects {
			p.stop()
		}
		for c := range h.clients {
			c.writer.close()
			_ = c.writer.conn.CloseNow()
		}
		h.mu.Unlock()
		// Join teardown and startup, then close without the lock their operations may wait for.
		h.background.Wait()
		h.projectMu.Lock()
		projects := h.loaded()
		h.projectMu.Unlock()
		for _, p := range projects {
			p.close()
		}
	})
}
