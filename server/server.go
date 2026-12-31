package server

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/pkg/terminal"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/go-chi/chi/v5"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

//go:embed static/*
var staticFiles embed.FS

var StaticFS, _ = fs.Sub(staticFiles, "static")

// DefaultPort is the preferred port used when no explicit port is requested.
const DefaultPort = 9000

type ServerOptions struct {
	NoBrowser bool
	// Projects makes the server show every project of the machine, as the
	// desktop app does: its windows open any folder and its session list holds
	// the sessions of every folder. Without it the server shows the folder it
	// started in and no other.
	Projects bool
	// Only the authenticated desktop host supplies the native picker.
	ComputerPicker func(context.Context) (DesktopSurface, error)
	// ComputerSources fills the picker in the Computer tab. With prompt it may
	// ask for access to the screen. Without that access it returns a
	// ScreenAccessError, and ComputerPicker is the way around it.
	ComputerSources func(ctx context.Context, prompt bool) ([]DesktopSource, error)
}

// Server serves the web UI and HTTP adapters for one project of its host. The
// server New returns shows the project it started in and, when it shows every
// project, fronts a window server for each other project a window opens.
type Server struct {
	Project         *Project
	searches        atomic.Int32
	noBrowser       bool
	computerPicker  func(context.Context) (DesktopSurface, error)
	computerSources func(context.Context, bool) ([]DesktopSource, error)
	mux             chi.Router
	handler         http.Handler
	preview         *filePreviewServer

	host    *Host    // of a front, which serves the windows of any project
	front   *Server  // the server whose host and devices a window server shares
	devices *devices // the user's other computers, whose projects windows can show
}

// New starts a host with a web UI for the project at workDir.
func New(ctx context.Context, workDir string, opts *ServerOptions) (*Server, error) {
	if opts == nil {
		opts = new(ServerOptions)
	}
	hostOptions := &HostOptions{}
	if !opts.Projects {
		hostOptions.folder = workDir
	}
	h, err := NewHost(ctx, hostOptions)
	if err != nil {
		return nil, err
	}
	// Preserve the path the user opened for display and clipboard actions.
	// Project identity and worktree ownership use its resolved path.
	h.projectMu.Lock()
	p, err := h.startFolder(workDir)
	h.projectMu.Unlock()
	if err != nil {
		h.Close()
		return nil, err
	}
	h.show(p)
	s := &Server{Project: p, noBrowser: opts.NoBrowser, host: h, computerPicker: opts.ComputerPicker, computerSources: opts.ComputerSources}
	if err := s.startWeb(opts); err != nil {
		s.Close()
		return nil, err
	}
	if opts.Projects {
		s.devices = newDevices(h.ctx, s.deviceHandler())
		h.background.Go(s.devices.run)
	}
	return s, nil
}

// startWeb adds what only the web UI uses; a host's projects go without it.
func (s *Server) startWeb(opts *ServerOptions) (err error) {
	if err := s.startWindow(); err != nil {
		return err
	}
	s.handler = LocalHostOnly(http.NewCrossOriginProtection().Handler(http.HandlerFunc(s.routeWindow)))
	return nil
}

// startWindow starts what a browser window of the server's project uses.
func (s *Server) startWindow() (err error) {
	if s.preview, err = newFilePreviewServer(s.Project.workspace.Root); err != nil {
		return err
	}
	s.mux = chi.NewRouter()
	s.mux.Use(s.checkInstance)
	s.registerRoutes(s.mux)
	// A session can delete even the first project while the host continues
	// serving other windows. Its preview server has the project's lifetime.
	h := s.Project.host
	h.mu.Lock()
	s.Project.window = s
	h.mu.Unlock()
	return nil
}

// window is the server of a window that shows a project of the front's host.
func (s *Server) window(p *Project) (*Server, error) {
	h := p.host
	// Serialize with project teardown, including a close between projectAt and window.
	h.projectMu.Lock()
	defer h.projectMu.Unlock()
	if p.ctx.Err() != nil {
		return nil, errWorkspaceClosed
	}
	if p.window != nil {
		return p.window, nil
	}
	w := &Server{Project: p, noBrowser: true, front: s, computerPicker: s.computerPicker, computerSources: s.computerSources}
	if err := w.startWindow(); err != nil {
		return nil, err
	}
	return w, nil
}

// windowOf finds the window server whose project has a browser's instance.
func (s *Server) windowOf(instance string) *Server {
	h := s.host
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.projects {
		if p.scope.InstanceID == instance {
			return p.window
		}
	}
	return nil
}

// Close stops the web adapter and the host it owns.
func (s *Server) Close() {
	if s.Project == nil {
		return
	}
	if s.Project.host != nil {
		s.Project.host.Close()
	} else {
		s.Project.close()
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// routeWindow runs after the host and origin checks. Only initial discovery
// can open a project, and only one the host serves: every folder for the
// desktop app, none but its own for a server of one folder. Later requests
// stay bound to the instance they name.
func (s *Server) routeWindow(w http.ResponseWriter, r *http.Request) {
	if s.devices != nil && s.routeDevice(w, r) {
		return
	}
	s.routeProject(w, r)
}

func (s *Server) routeProject(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	instance := requestInstance(r)
	window := s
	if instance == "" && r.Method == http.MethodGet && r.URL.Path == "/api/workspace" && query.Has("project") {
		var err error
		window, err = s.openWindow(query.Get("project"))
		if err != nil {
			http.Error(w, err.Error(), windowStatus(err))
			return
		}
	} else if instance != "" {
		if other := s.windowOf(instance); other != nil {
			window = other
		}
	}
	if window.Project == nil {
		http.Error(w, "workspace instance changed; reload the workspace", http.StatusConflict)
		return
	}
	window.mux.ServeHTTP(w, r)
}

// openWindow opens the project a window names by its directory or file URI.
func (s *Server) openWindow(project string) (*Server, error) {
	dir := project
	if strings.HasPrefix(project, "file:") {
		path, err := ahp.FilePath(project)
		if err != nil {
			return nil, err
		}
		dir = path
	}
	if !filepath.IsAbs(dir) {
		return nil, ahp.InvalidParams("project must be an absolute directory")
	}
	p, err := s.host.projectAt(dir)
	if err != nil {
		return nil, err
	}
	// A project that is open still after its folder was removed shows in no
	// window.
	if _, err := os.Stat(p.dir); err != nil {
		return nil, err
	}
	return s.window(p)
}

func windowStatus(err error) int {
	var rpc *ahp.Error
	if errors.As(err, &rpc) {
		switch rpc.Code {
		case int(types.ErrorCodePermissionDenied):
			return http.StatusForbidden
		case int(types.ErrorCodeInvalidParams):
			return http.StatusBadRequest
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func (s *Server) InstanceID() string { return s.Project.InstanceID() }

func (s *Server) Run(ctx context.Context, port int) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	defer s.Close()

	listeners, err := listenLocal(port, DefaultPort)
	if err != nil {
		return err
	}
	port = listeners[0].Addr().(*net.TCPAddr).Port

	url := fmt.Sprintf("http://localhost:%d", port)
	fmt.Fprintf(os.Stderr, "Wingman running at %s\n", url)
	fmt.Fprintf(os.Stderr, "AHP endpoint: ws://localhost:%d/ahp\n", port)

	if !s.noBrowser {
		openBrowser(url)
	}
	return serveLocal(s, listeners, ctx, s.Project.ctx)
}

func (s *Server) registerRoutes(r chi.Router) {
	r.Get("/ahp", s.Project.host.handleAHP)
	r.Get("/content", s.handleFileDownload)
	r.Post("/content", s.handleFileUpload)
	r.Get("/preview", s.handleFilePreview)
	terminalViews := TerminalViews(TerminalWindow{})
	r.Route("/api", func(r chi.Router) {

		s.registerSessionRoutes(r)

		r.Get("/settings", s.handleSettings)
		r.Patch("/settings", s.handleSettings)
		r.Get("/usage", ServeDesktopUsage)
		r.Get("/workspace/skills", s.handleSkills)
		r.Route("/workspace/mcp", func(r chi.Router) {
			r.Get("/", s.handleMCPServers)
			r.Post("/save", jsonAction(s.saveMCPServer))
			r.Post("/remove", jsonAction(s.removeMCPServer))
			r.Post("/enable", jsonAction(s.enableMCPServer))
			r.Post("/reload", jsonAction(s.reloadMCPServers))
			r.Post("/login", jsonActionWithin(10*time.Minute, s.loginMCPServer))
		})
		r.Get("/workspace/agents/login", s.missingLogin)
		r.Post("/workspace/agents/login", jsonActionWithin(10*time.Minute, s.loginAgent))
		r.Get("/workspace/plugins", s.handlePlugins)
		r.Get("/workspace/files", s.handleFileSearch)
		r.Get("/workspace/document", s.handleDocument)
		r.Get("/workspace/table-index", s.handleTableIndex)
		r.Post("/workspace/table-index", s.handleTableIndex)
		r.Get("/workspace/parquet", s.handleParquet)
		r.Post("/workspace/parquet", s.handleParquet)
		r.Get("/workspace/extract", s.handleExtractPreview)
		r.Post("/workspace/extract", s.handleExtractPreview)
		r.Get("/workspace/artboards", s.handleArtboards)
		r.Post("/workspace/design-files", s.handleDesignFiles)
		r.Post("/workspace/search", s.handleWorkspaceSearch)
		r.Post("/workspace/reveal", s.handleReveal)
		r.Get("/workspace/terminals", s.handleTerminals)
		r.Handle("/terminal", terminalViews)
		r.Handle("/terminal/pane.js", terminalViews)
		r.Get("/workspace/terminals/{terminal}/status", s.handleTerminalStatus)
		r.Get("/workspace", s.handleWorkspace)
		r.Route("/workspace/worktrees", func(r chi.Router) {
			r.Get("/", s.handleWorktrees)
			r.Post("/open", jsonAction(s.openWorktree))
			r.Post("/create", jsonAction(s.createWorktree))
			r.Post("/preview", jsonAction(s.previewWorktree))
			r.Post("/apply", jsonAction(s.applyWorktree))
			r.Post("/discard", jsonAction(s.discardWorktree))
			r.Post("/remove", jsonAction(s.removeWorktree))
		})
		r.Route("/workspace/git", func(r chi.Router) {
			r.Get("/", s.handleWorkspaceGit)
			r.Get("/commits", s.handleGitCommits)
			r.Post("/commits", s.handleGitAction("commit"))
			r.Get("/branches", s.handleGitBranches)
			r.Post("/branches", s.handleGitAction("createBranch"))
			r.Get("/diff", s.handleGitDiff)
			r.Post("/checkout", s.handleGitAction("checkout"))
			r.Post("/fetch", s.handleGitFetch)
			r.Post("/pull", s.handleGitAction("pull"))
			r.Post("/push", s.handleGitAction("push"))
			r.Post("/init", s.handleGitAction("init"))
		})
	})

	r.Handle("/*", UIHandler())
}

// UIHandler serves this build's UI for both the web server and native windows.
// Chat URLs load the entry page. Missing assets must return a real 404.
func UIHandler() http.Handler {
	fileServer := http.FileServerFS(StaticFS)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if p := strings.Trim(path.Clean(req.URL.Path), "/"); p != "" && !strings.HasPrefix(p, "assets/") {
			if _, err := fs.Stat(StaticFS, p); err != nil {
				req.URL.Path = "/"
			}
		}
		fileServer.ServeHTTP(w, req)
	})
}

type workspaceWorktree struct {
	Name     string `json:"name"`
	Origin   string `json:"origin"`
	Base     string `json:"base,omitempty"`
	BaseHash string `json:"baseHash,omitempty"`
}

type workspaceResponse struct {
	WorkspaceScope
	Namespace          string             `json:"namespace"` // of the project's channels
	Protocol           int                `json:"protocol"`
	Host               string             `json:"host"`      // the host process the window connects to
	Directory          string             `json:"directory"` // the project's file URI, where its sessions work
	ProjectURI         string             `json:"project"`   // the project's URI as saved sessions name it, with its links resolved
	Name               string             `json:"name"`
	Path               string             `json:"path"`
	Shells             []terminal.Shell   `json:"shells"`
	Platform           string             `json:"platform"`
	SessionFolder      bool               `json:"sessionFolder,omitempty"` // the working directory follows the session
	Worktree           *workspaceWorktree `json:"worktree,omitempty"`
	Computer           bool               `json:"computer,omitempty"`           // the host can share a window or display
	Relay              bool               `json:"relay,omitempty"`              // this computer can join the user's other devices
	Browser            bool               `json:"browser"`                      // chats can open a browser tab
	BrowserViewOnly    bool               `json:"browserViewOnly,omitempty"`    // agents read the tab but do not control it
	DocumentExtensions []string           `json:"documentExtensions,omitempty"` // Scout file viewer
	DesignPreview      string             `json:"designPreview,omitempty"`      // the exact origin that can load a canvas-supplied document
	DesignFiles        bool               `json:"designFiles,omitempty"`        // scoped file checks, artboard discovery and conditional deletion
}

func (s *Server) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	ws := s.Project.workspace
	info := workspaceResponse{
		WorkspaceScope:     s.Project.scope,
		Namespace:          s.Project.namespace,
		Protocol:           2,
		Directory:          s.Project.directoryURI(),
		ProjectURI:         s.Project.info().Uri,
		Name:               projectName(ws.RootPath),
		Path:               ws.RootPath,
		Shells:             append([]terminal.Shell{}, terminal.Shells()...),
		Platform:           runtime.GOOS,
		SessionFolder:      s.Project.sessionFolder != nil,
		Computer:           s.sharesComputer(),
		Relay:              s.frontServer().devices != nil && !feature.Disabled(feature.Relay),
		Browser:            !feature.Disabled(feature.Browser),
		BrowserViewOnly:    !feature.BrowserInput(),
		DocumentExtensions: browser.DocumentExtensions(),
		DesignFiles:        true,
	}
	if checkout := s.Project.checkout; checkout != nil && s.Project.origin != "" {
		info.Worktree = &workspaceWorktree{Name: checkout.Name, Origin: s.Project.origin, Base: checkout.Base, BaseHash: checkout.BaseHash}
	}
	if s.preview != nil {
		info.DesignPreview = s.preview.origin(r.Host)
	}
	if s.Project.host != nil {
		info.Host = s.Project.host.id
	}
	writeJSON(w, info)
}

// frontServer owns the host and device connections all windows share.
func (s *Server) frontServer() *Server {
	if s.front != nil {
		return s.front
	}
	return s
}
