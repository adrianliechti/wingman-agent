package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/go-shell"
	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/settings"
	"github.com/adrianliechti/wingman-agent/server"
)

// App serves the native windows in this process. Each window names its own
// folder and shares the background host with other windows and processes.
type App struct {
	http.Handler
	host         atomic.Pointer[hostClient]
	openMu       sync.Mutex // one open or reconnect at a time
	projects     []string   // folders opened in this process, which a reconnect shows again; guarded by openMu
	reconnecting atomic.Bool

	renderer *shell.Renderer // the first window's
	// renderers holds the renderer of each further window by its ID.
	renderers  sync.Map
	lastWindow atomic.Uint64
	// start starts the shared host with a first project; tests run it in process.
	start      func(dir string) (hostInfo, error)
	openWindow func(shell.WindowOptions) (*shell.Window, error)
}

func main() {
	go code.RemoveLegacyTools()

	// The background host shares the executable and runs without a window;
	// it inherits the PATH its window repaired.
	if len(os.Args) > 1 && os.Args[1] == hostCommand {
		if err := runDesktopHost(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}

	// Repair PATH before anything detects agents via exec.LookPath: GUI
	// launches (Finder/Dock) inherit a minimal PATH that hides Homebrew /
	// ~/.local/bin CLIs like codex and copilot.
	ensureShellPath()

	app := newApp()

	// The macOS overlay adds eight points to the minimum frame height
	// when its toolbar is installed. Keep the outer minimum at 400 × 320.
	minHeight := 320
	if runtime.GOOS == "darwin" {
		minHeight -= 8
	}

	err := shell.Run(shell.Options{
		Title: "Wingman Agent",

		Handler:  app,
		Renderer: app.renderer,

		BackgroundColor: windowBackground(),

		Width:  1280,
		Height: 800,

		MinWidth:  400,
		MinHeight: minHeight,

		Microphone: true,

		TitleBar: shell.TitleBarOptions{
			Overlay: true,
			Height:  44,
		},
		// Windows combines these commands in the title bar's File menu.
		AppMenu: []shell.MenuItem{
			{Title: "Settings…", Command: "settings", Key: ","},
		},
		FileMenu: []shell.MenuItem{
			{Title: "New Session", Command: "new-session", Key: "n"},
			{Title: "New Window", Command: "new-window", Key: "n", Shift: true},
			{Separator: true},
			{Title: "Open Folder…", Command: "open-folder", Key: "o"},
			{Separator: true},
		},
		CloseCommands: true,

		Debug: os.Getenv("WINGMAN_DEBUG") != "",
	})

	if err != nil {
		log.Fatal(err)
	}
}

// Match the first paint in server/ui/index.html while the web view starts.
// Check each window separately in case the system appearance has changed.
func windowBackground() string {
	if shell.DarkMode() {
		return "#191919"
	}
	return "#ffffff"
}

func newApp() *App {
	a := &App{renderer: new(shell.Renderer), start: spawnHost, openWindow: shell.NewWindow}
	mux := http.NewServeMux()
	mux.Handle("/app/", http.NotFoundHandler())
	mux.HandleFunc("GET /app/browser/{chat}", a.handleBrowser)
	mux.Handle("GET /app/terminal", a.terminalViews())
	mux.Handle("GET /app/terminal/pane.js", a.terminalViews())
	mux.HandleFunc("GET /app/usage", server.ServeDesktopUsage)
	mux.HandleFunc("GET /app/workspaces", a.handleWorkspaces)
	mux.HandleFunc("POST /app/workspaces/remove", a.handleRemoveWorkspace)
	mux.HandleFunc("POST /app/workspaces/open", a.handleOpenWorkspace)
	mux.HandleFunc("POST /app/workspaces/reveal", a.handleRevealWorkspace)
	mux.HandleFunc("POST /app/workspaces/new", a.handleSessionFolder)
	mux.HandleFunc("POST /app/folder", a.handleSelectFolder)
	mux.HandleFunc("POST /app/window", a.handleNewWindow)

	// A busy host can outlive an update. Keep the entry page and every
	// lazy import together in the window's build, even after attaching.
	mux.Handle("/", server.UIHandler())
	mux.Handle("/__wingman/", http.NotFoundHandler())
	for _, pattern := range []string{"/api/", "/ahp", "/content", "/preview"} {
		mux.HandleFunc(pattern, a.handleHost)
	}
	a.Handler = server.LocalHostOnly(http.NewCrossOriginProtection().Handler(mux))
	return a
}

func (a *App) handleHost(w http.ResponseWriter, r *http.Request) {
	if host := a.host.Load(); host != nil {
		host.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func (a *App) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	s, err := settings.Load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, s.Workspaces[:min(len(s.Workspaces), settings.MaxWorkspaces)])
}

func (a *App) handleRemoveWorkspace(w http.ResponseWriter, r *http.Request) {
	path, ok := readPath(w, r)
	if !ok {
		return
	}

	s, err := settings.Update(func(current *settings.Settings) {
		current.RemoveWorkspace(path)
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, s.Workspaces)
}

func (a *App) handleOpenWorkspace(w http.ResponseWriter, r *http.Request) {
	path, ok := readPath(w, r)
	if !ok {
		return
	}

	// One host serves every window and folder, so the agents of the others
	// keep running; the window then shows the folder by naming it.
	a.openMu.Lock()
	defer a.openMu.Unlock()
	if err := a.attach(path); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !server.IsSessionFolder(path) {
		_, _ = settings.Update(func(settings *settings.Settings) {
			settings.AddWorkspace(path)
		})
	}

	w.WriteHeader(http.StatusNoContent)
}

// Session files reopen with their chat and stay out of Recent folders.
func (a *App) handleSessionFolder(w http.ResponseWriter, r *http.Request) {
	dir, err := server.NewSessionFolder()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.openMu.Lock()
	defer a.openMu.Unlock()
	if err := a.attach(dir); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"path": dir})
}

// handleNewWindow gives the new window its own renderer in this process.
func (a *App) handleNewWindow(w http.ResponseWriter, r *http.Request) {
	// Presentation windows receive only an ephemeral channel ID. Slide HTML
	// travels between the two windows, without a project path in the URL.
	params := make(map[string]string)
	if channel := r.URL.Query().Get("presentation"); channel != "" {
		if uuid.Validate(channel) != nil {
			http.Error(w, "invalid presentation ID", http.StatusBadRequest)
			return
		}
		params["presentation"] = channel
	}
	id := strconv.FormatUint(a.lastWindow.Add(1), 10)
	params["window"] = id
	renderer := new(shell.Renderer)
	a.renderers.Store(id, renderer)
	_, err := a.openWindow(shell.WindowOptions{
		BackgroundColor: windowBackground(),
		Params:          params,
		Renderer:        renderer,
		OnClose:         func() { a.renderers.Delete(id) },
	})
	if err != nil {
		a.renderers.Delete(id)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// rendererOf returns the renderer of the window with the ID, or nil once
// it closed. The first window has no ID.
func (a *App) rendererOf(id string) *shell.Renderer {
	if id == "" {
		return a.renderer
	}
	if r, ok := a.renderers.Load(id); ok {
		return r.(*shell.Renderer)
	}
	return nil
}

func (a *App) handleSelectFolder(w http.ResponseWriter, r *http.Request) {
	path, err := shell.PickFolder("Open Workspace")

	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, map[string]string{"path": path})
}

func readPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req struct {
		Path string `json:"path"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}

	if req.Path == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return "", false
	}

	return req.Path, true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
