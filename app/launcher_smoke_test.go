package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/coder/websocket"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestMain(m *testing.M) {
	// The app starts its background host from its own executable; the tests
	// that start a real one do so from the test binary.
	if len(os.Args) > 1 && os.Args[1] == hostCommand {
		if err := runHost(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	os.Exit(m.Run())
}

func jsonString(t *testing.T, value string) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// hostsThatStay do not stop by themselves during a test.
var hostsThatStay = hostTiming{grace: time.Hour, quiet: time.Hour}

// testHosts runs shared hosts in the test process instead of background
// processes of the app; it counts the hosts it started.
type testHosts struct {
	timing  hostTiming
	started atomic.Int32
	mu      sync.Mutex
	stops   []func()
}

func newTestHosts(t *testing.T, timing hostTiming) *testHosts {
	hosts := &testHosts{timing: timing}
	t.Cleanup(hosts.stopAll)
	return hosts
}

func (h *testHosts) stopAll() {
	h.mu.Lock()
	stops := h.stops
	h.stops = nil
	h.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

func (h *testHosts) start(dir string) (hostInfo, error) {
	h.started.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan hostInfo, 1)
	failed := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := serveHost(ctx, dir, func(info hostInfo) { ready <- info }, h.timing); err != nil {
			failed <- err
		}
	}()
	h.mu.Lock()
	h.stops = append(h.stops, func() { cancel(); <-done })
	h.mu.Unlock()
	select {
	case info := <-ready:
		return info, nil
	case err := <-failed:
		return hostInfo{}, err
	}
}

func newTestApp(hosts *testHosts) *App {
	app := newApp()
	app.start = hosts.start
	app.openWindow = func(shell.WindowOptions) (*shell.Window, error) {
		return nil, errors.New("no windows in tests")
	}
	return app
}

func serve(app *App, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, request)
	return recorder
}

func openFolder(t *testing.T, app *App, dir string) {
	t.Helper()
	if rec := serve(app, "POST", "/app/workspaces/open", `{"path":`+jsonString(t, dir)+`}`); rec.Code != http.StatusNoContent {
		t.Fatalf("open %s: %d %q", dir, rec.Code, rec.Body.String())
	}
}

// windowPath is the project path and host a window shows for a folder.
func windowPath(t *testing.T, app *App, dir string) string {
	t.Helper()
	rec := serve(app, "GET", "/api/workspace?project="+url.QueryEscape(dir), "")
	var window struct {
		Path string `json:"path"`
		Host string `json:"host"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &window) != nil {
		t.Fatalf("window of %s: %d %s", dir, rec.Code, rec.Body.String())
	}
	// A folder may be spelled with or without its links resolved.
	return canonical(t, window.Path) + " " + window.Host
}

func canonical(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// dialAHP connects to the host as the window's page does, through the window.
func dialAHP(t *testing.T, app *App) *websocket.Conn {
	t.Helper()
	window := httptest.NewServer(app)
	t.Cleanup(window.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(window.URL, "http")+"/ahp", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{window.URL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	request := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"channel":"ahp-root://","clientId":"window","protocolVersions":["1.0.0"],"initialSubscriptions":["ahp-root://"]}}`
	if err := conn.Write(ctx, websocket.MessageText, []byte(request)); err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result *struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.Result == nil || reply.Result.ProtocolVersion != "1.0.0" {
		t.Fatalf("initialize through the window: %s", data)
	}
	return conn
}

func testGateway(t *testing.T) {
	t.Helper()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	t.Cleanup(gateway.Close)
	t.Setenv("WINGMAN_URL", gateway.URL)
	t.Setenv("WINGMAN_TOKEN", "test")
}

func TestLauncherSmoke(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	t.Setenv("WINGMAN_URL", "https://example.com")
	t.Setenv("WINGMAN_TOKEN", "secret")

	app := newTestApp(newTestHosts(t, hostsThatStay))

	checkUI := func(path string) {
		t.Helper()
		rec := serve(app, "GET", path, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) || !strings.Contains(rec.Body.String(), `src="/assets/index.js"`) {
			t.Fatalf("window %s did not load the session UI: %d", path, rec.Code)
		}
	}
	checkUI("/")
	if rec := serve(app, "GET", "/assets/index.js", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("application bundle: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if app.host.Load() != nil {
		t.Fatal("loading the UI started a host before the window requested a chat")
	}

	if rec := serve(app, "GET", "/app/workspaces", ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "null" {
		t.Fatalf("workspaces: %d %q", rec.Code, rec.Body.String())
	}

	if rec := serve(app, "GET", "/app/settings", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("removed settings endpoint: %d %q", rec.Code, rec.Body.String())
	}

	if rec := serve(app, "POST", "/app/workspaces/remove", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("remove without path: %d", rec.Code)
	}

	workspace := t.TempDir()
	openFolder(t, app, workspace)
	config, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	if strings.Contains(string(config), "url") || strings.Contains(string(config), "token") || strings.Contains(string(config), "secret") {
		t.Fatalf("config contains connection credentials: %s", config)
	}

	if rec := serve(app, "GET", "/app/workspaces", ""); rec.Code != http.StatusOK {
		t.Fatalf("app commands unavailable after open: %d", rec.Code)
	}
	if rec := serve(app, "GET", "/api/workspace", ""); rec.Code != http.StatusOK {
		t.Fatalf("the host does not serve the window: %d %q", rec.Code, rec.Body.String())
	}

	// Another folder joins the same host; the window shows it by naming it.
	first := app.host.Load()
	openFolder(t, app, workspace)
	other := t.TempDir()
	openFolder(t, app, other)
	if app.host.Load() != first {
		t.Fatal("opening a folder replaced the host and stopped the agents of the first")
	}
	if got := windowPath(t, app, other); !strings.HasPrefix(got, canonical(t, other)+" ") {
		t.Fatalf("the window of the other folder shows %q", got)
	}

	checkUI("/?project=" + url.QueryEscape(other))
	checkUI("/?window=1")

	if rec := serve(app, "GET", "/__wingman/host", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("launcher exposed a private host endpoint: %d", rec.Code)
	}
}

func TestLauncherRejectsRebindingAndCrossOriginCommands(t *testing.T) {
	handler := newApp()
	for _, path := range []string{"/", "/app/workspaces", "/app/workspaces/open"} {
		request := httptest.NewRequest("POST", "http://attacker.example"+path, nil)
		request.Header.Set("Origin", "http://attacker.example")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("host check allowed %s: %d", path, response.Code)
		}
	}
	request := httptest.NewRequest("POST", "http://localhost/app/workspaces/open", nil)
	request.Header.Set("Origin", "https://attacker.example")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin command allowed: %d", response.Code)
	}
}

// Two windows are two processes of the app; they share one host and so one
// session list, even when they open their first folders at once.
func TestWindowsShareOneHost(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	hosts := newTestHosts(t, hostsThatStay)
	first, second := newTestApp(hosts), newTestApp(hosts)
	shooter, gateway := t.TempDir(), t.TempDir()

	var opening sync.WaitGroup
	opening.Go(func() { openFolder(t, first, shooter) })
	opening.Go(func() { openFolder(t, second, gateway) })
	opening.Wait()

	if started := hosts.started.Load(); started != 1 {
		t.Fatalf("%d hosts started for two windows", started)
	}
	if first.host.Load().info.URL != second.host.Load().info.URL {
		t.Fatal("the windows use different hosts")
	}
	// Each window can show the other's folder, from the same host.
	a, b := windowPath(t, first, gateway), windowPath(t, second, gateway)
	if a != b {
		t.Fatalf("the windows see the folder differently: %q, %q", a, b)
	}
}

// A folder that is gone, such as that of a session a list still shows, does
// not open, and the window opens other folders as before.
func TestWindowOpensFoldersAfterOneThatIsGone(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	hosts := newTestHosts(t, hostsThatStay)
	app := newTestApp(hosts)
	first, second := t.TempDir(), t.TempDir()
	gone := filepath.Join(t.TempDir(), "removed")
	openFolder(t, app, first)

	for _, target := range []string{gone, fileuri.FromPath(gone)} {
		if rec := serve(app, "GET", "/api/workspace?project="+url.QueryEscape(target), ""); rec.Code != http.StatusNotFound {
			t.Fatalf("the folder that is gone, as %s: %d %s", target, rec.Code, rec.Body.String())
		}
	}
	if rec := serve(app, "POST", "/app/workspaces/open", `{"path":`+jsonString(t, gone)+`}`); rec.Code == http.StatusNoContent {
		t.Fatal("the launcher opened a folder that is gone")
	}
	// The window's own folder, and another one, open after that.
	if windowPath(t, app, first) == "" || windowPath(t, app, second) == "" {
		t.Fatal("a folder did not open after one that is gone")
	}
	openFolder(t, app, second)
	if started := hosts.started.Load(); started != 1 {
		t.Fatalf("%d hosts started", started)
	}
}

func TestHostAnswersOnlyItsWindows(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	info, err := newTestHosts(t, hostsThatStay).start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", "wrong"} {
		request, _ := http.NewRequest(http.MethodGet, info.URL+"/api/workspace", nil)
		if token != "" {
			request.Header.Set(hostTokenHeader, token)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("token %q: %d", token, response.StatusCode)
		}
	}
	state, err := readHostInfo()
	if err != nil || state.URL != info.URL || state.PID != os.Getpid() {
		t.Fatalf("the host does not announce itself: %+v %v", state, err)
	}
}

// The page's AHP connection reaches the host through its window, and keeps
// the host from stopping.
func TestWindowCarriesWebSocketsToTheHost(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	app := newTestApp(newTestHosts(t, hostsThatStay))
	openFolder(t, app, t.TempDir())
	conn := dialAHP(t, app)
	client := app.host.Load()
	if err := client.stop(); err == nil {
		t.Fatal("the host stopped while a window follows it")
	}
	_ = conn.CloseNow()
}

func TestUnusedHostStopsAndLeavesNoState(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	done := make(chan error, 1)
	go func() { done <- serveHost(t.Context(), t.TempDir(), nil, hostTiming{grace: 50 * time.Millisecond}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("an unused host kept running")
	}
	if _, err := readHostInfo(); err == nil {
		t.Fatal("a stopped host left its state behind")
	}
}

// A window that finds the host holds the state lock until it opened its
// folder there; the host does not retire meanwhile.
func TestHostWaitsForAWindowThatConnects(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	unlock, err := lockHostState(true)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serveHost(t.Context(), t.TempDir(), nil, hostTiming{grace: 20 * time.Millisecond}) }()
	select {
	case <-done:
		unlock()
		t.Fatal("the host retired while a window was connecting")
	case <-time.After(500 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the host did not retire once the window was done")
	}
}

// The user's other computers count on a joined one, whether a window is open or not.
func TestHostStaysWhileOtherComputersMayUseIt(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	relay := device.NewRelay()
	front := httptest.NewServer(relay)
	defer func() { relay.Close(); front.Close() }()
	joined, err := device.Join(t.Context(), front.URL, device.NewPassword(), "home", device.Control)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serveHost(t.Context(), t.TempDir(), nil, hostTiming{grace: 500 * time.Millisecond}) }()
	select {
	case err := <-done:
		t.Fatalf("a joined host stopped: %v", err)
	case <-time.After(3 * time.Second):
	}
	if err := joined.Remove(joined.ID, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the host kept running after it left")
	}
}

// A host that did not answer for a while is replaced. When it goes on, it must
// not stay next to the new one for the user's other computers.
func TestReplacedHostStopsThoughOtherComputersMayUseIt(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	relay := device.NewRelay()
	front := httptest.NewServer(relay)
	defer func() { relay.Close(); front.Close() }()
	if _, err := device.Join(t.Context(), front.URL, device.NewPassword(), "home", device.Control); err != nil {
		t.Fatal(err)
	}
	ready, done := make(chan hostInfo, 1), make(chan error, 1)
	go func() {
		done <- serveHost(t.Context(), t.TempDir(), func(info hostInfo) { ready <- info }, hostTiming{grace: 500 * time.Millisecond})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("the host stopped: %v", err)
	}
	next := hostInfo{PID: 1, URL: "http://127.0.0.1:1", Token: "next"}
	if err := writeHostInfo(next); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the replaced host kept running")
	}
	if info, err := readHostInfo(); err != nil || info != next {
		t.Fatalf("the replaced host changed the state of the new one: %+v %v", info, err)
	}
}

func TestStartingHostReportsWhyItFailed(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	path := filepath.Join(home, "app", "host.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("panic: the last host\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := spawnHost(""); err == nil || !strings.Contains(err.Error(), "--project is required") {
		t.Fatalf("the error does not name the reason: %v", err)
	}
	if last, err := os.ReadFile(path + ".previous"); err != nil || string(last) != "panic: the last host\n" {
		t.Fatalf("the log of the last host is gone: %q %v", last, err)
	}
}

// Native windows share one App. Each folder must reopen on the replacement
// host, even if the most recently picked worktree has disappeared.
func TestWindowReconnectsWhenItsHostStops(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	hosts := newTestHosts(t, hostsThatStay)
	app := newTestApp(hosts)
	first, second, gone := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second, gone} {
		openFolder(t, app, dir)
	}
	lost := app.host.Load()
	hosts.stopAll()
	if err := os.Rename(gone, filepath.Join(t.TempDir(), "moved")); err != nil {
		t.Fatal(err)
	}
	if rec := serve(app, "GET", "/api/workspace", ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("a request to the stopped host: %d", rec.Code)
	}
	for deadline := time.Now().Add(30 * time.Second); app.host.Load() == lost; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the window did not reconnect")
		}
	}
	for _, dir := range []string{first, second} {
		if got := windowPath(t, app, dir); !strings.HasPrefix(got, canonical(t, dir)+" ") {
			t.Fatalf("the reconnected window shows %q", got)
		}
	}
}

// After an update, a window stops the unused host of the old build and
// starts its own; a host that a window follows keeps serving every window.
func TestWindowReplacesAnUnusedHostOfAnotherBuild(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	build := selfVersion
	t.Cleanup(func() { selfVersion = build })
	hosts := newTestHosts(t, hostTiming{grace: time.Hour}) // an unused host may be stopped at once

	selfVersion = "old"
	openFolder(t, newTestApp(hosts), t.TempDir())
	selfVersion = "new"
	updated := newTestApp(hosts)
	openFolder(t, updated, t.TempDir())
	if started := hosts.started.Load(); started != 2 {
		t.Fatalf("%d hosts started; the unused host of the old build kept serving", started)
	}
	if version, err := updated.host.Load().version(); err != nil || version != "new" {
		t.Fatalf("the window uses a host of build %q: %v", version, err)
	}

	dialAHP(t, updated)
	selfVersion = "newer"
	other := newTestApp(hosts)
	openFolder(t, other, t.TempDir())
	if hosts.started.Load() != 2 || other.host.Load().info.Token != updated.host.Load().info.Token {
		t.Fatal("a window stopped the host that another window follows")
	}
}

// A window can load its entry point before attaching to a busy host from
// an older installation. That host doesn't have the new window's chunks.
func TestWindowKeepsItsUIWithAnOlderHost(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__wingman/host":
			writeJSON(w, map[string]string{"version": "older-build"})
		case "/__wingman/stop":
			http.Error(w, "in use", http.StatusConflict)
		case "/api/workspace":
			writeJSON(w, map[string]string{"host": "busy"})
		default:
			// Older hosts served their HTML shell for unknown asset URLs.
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<!doctype html><title>Old build</title>"))
		}
	}))
	t.Cleanup(old.Close)
	if err := writeHostInfo(hostInfo{URL: old.URL, Token: "old-host"}); err != nil {
		t.Fatal(err)
	}
	app := newTestApp(newTestHosts(t, hostsThatStay))
	entry := serve(app, "GET", "/assets/index.js", "")
	if !strings.Contains(entry.Body.String(), "UsagePanel.js") {
		t.Fatal("entry point does not reference the lazy Usage panel")
	}
	dir := t.TempDir()
	openFolder(t, app, dir)
	if rec := serve(app, "GET", "/api/workspace", ""); !strings.Contains(rec.Body.String(), `"host":"busy"`) {
		t.Fatal("the workspace is no longer on the busy host")
	}
	for path, mime := range map[string]string{
		"/assets/UsagePanel.js": "javascript",
		"/assets/index.js":      "javascript",
		"/assets/index.css":     "text/css",
		"/wingman.png":          "image/png",
	} {
		rec := serve(app, "GET", path, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), mime) {
			t.Errorf("%s returned %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := serve(app, "GET", "/wingman?project="+url.QueryEscape(dir), ""); !strings.Contains(rec.Body.String(), `src="/assets/index.js"`) {
		t.Error("reloading the chat returned the old host's UI")
	}
	if rec := serve(app, "GET", "/assets/missing.js", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing chunk returned %d", rec.Code)
	}
	data := `[{"date":"` + time.Now().Format(time.DateOnly) + `","model":"local","requests":5}]`
	if err := os.WriteFile(filepath.Join(home, "usage.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if rec := serve(app, "GET", "/app/usage", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"requests":5`) {
		t.Errorf("usage: %d %s", rec.Code, rec.Body.String())
	}
}

func TestWindowReplacesAnOldHostThatDropsTheStopReply(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	old := httptest.NewUnstartedServer(nil)
	old.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__wingman/host":
			writeJSON(w, map[string]string{"version": "older-build"})
		case "/__wingman/stop":
			_ = old.Listener.Close()
			panic(http.ErrAbortHandler)
		default:
			http.NotFound(w, r)
		}
	})
	old.Start()
	t.Cleanup(old.Close)
	if err := writeHostInfo(hostInfo{URL: old.URL, Token: "old-host"}); err != nil {
		t.Fatal(err)
	}
	hosts := newTestHosts(t, hostsThatStay)
	app := newTestApp(hosts)
	openFolder(t, app, t.TempDir())
	if hosts.started.Load() != 1 || app.host.Load().info.URL == old.URL {
		t.Fatal("the folder did not open on a replacement host")
	}
}

// The app runs its host as a process of its own, which outlives the window;
// when the host dies, the window starts another.
func TestWindowStartsTheHostInTheBackground(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	testGateway(t)
	var mu sync.Mutex
	var pids []int
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, pid := range pids {
			if process, err := os.FindProcess(pid); err == nil {
				_ = process.Kill()
			}
		}
	})
	app := newApp()
	app.start = func(dir string) (hostInfo, error) {
		info, err := spawnHost(dir)
		if err != nil {
			output, _ := os.ReadFile(filepath.Join(home, "app", "host.log"))
			return info, fmt.Errorf("%w\n%s", err, output)
		}
		mu.Lock()
		pids = append(pids, info.PID)
		mu.Unlock()
		return info, nil
	}
	dir := t.TempDir()
	openFolder(t, app, dir)
	first := app.host.Load().info
	if first.PID == os.Getpid() {
		t.Fatal("the host runs in the window's process")
	}
	if got := windowPath(t, app, dir); !strings.HasPrefix(got, canonical(t, dir)+" ") {
		t.Fatalf("the background host shows %q", got)
	}

	process, err := os.FindProcess(first.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Kill(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); app.host.Load().info.PID == first.PID; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the window did not start another host")
		}
		serve(app, "GET", "/api/workspace", "")
	}
	if got := windowPath(t, app, dir); !strings.HasPrefix(got, canonical(t, dir)+" ") {
		t.Fatalf("the new background host shows %q", got)
	}
}

func TestNewWindowHasItsOwnRenderer(t *testing.T) {
	var opened []shell.WindowOptions
	app := newApp()
	app.openWindow = func(opts shell.WindowOptions) (*shell.Window, error) {
		opened = append(opened, opts)
		return new(shell.Window), nil
	}
	if rec := serve(app, "POST", "/app/window", "{}"); rec.Code != http.StatusNoContent {
		t.Fatalf("new window: %d %q", rec.Code, rec.Body.String())
	}
	if len(opened) != 1 {
		t.Fatalf("opened %v", opened)
	}
	want := "#ffffff"
	if shell.DarkMode() {
		want = "#191919"
	}
	if got := opened[0].BackgroundColor; got != want {
		t.Fatalf("window background before first paint = %q, want %q", got, want)
	}
	id := opened[0].Params["window"]
	if id == "" || app.rendererOf(id) == nil || app.rendererOf(id) != opened[0].Renderer || app.rendererOf(id) == app.renderer {
		t.Fatalf("window %q has no renderer of its own", id)
	}
	opened[0].OnClose()
	if app.rendererOf(id) != nil {
		t.Fatal("a closed window keeps its renderer")
	}
	if rec := serve(app, "POST", "/app/window?presentation=invalid", ""); rec.Code != http.StatusBadRequest || len(opened) != 1 {
		t.Fatalf("invalid presentation opened a new window: %d", rec.Code)
	}
	const presentation = "e4a68f99-2ad4-4b94-93c3-36fcf1bd2b42"
	if rec := serve(app, "POST", "/app/window?presentation="+presentation, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("presentation window: %d %q", rec.Code, rec.Body.String())
	}
	if len(opened) != 2 || opened[1].Params["presentation"] != presentation || opened[1].Params["window"] == id {
		t.Fatal("a presentation needs a separate window with its channel ID")
	}
	opened[1].OnClose()

	app.openWindow = func(opts shell.WindowOptions) (*shell.Window, error) {
		id = opts.Params["window"]
		return nil, errors.New("shutting down")
	}
	if rec := serve(app, "POST", "/app/window", "{}"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("a failed new window: %d", rec.Code)
	}
	if app.rendererOf(id) != nil {
		t.Fatal("a failed window kept its renderer")
	}
}

// Each new desktop window starts with its own session folder on one shared host.
func TestWindowsOpenSeparateSessionFolders(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	testGateway(t)
	hosts := newTestHosts(t, hostsThatStay)
	app := newTestApp(hosts)
	openChat := func() string {
		t.Helper()
		rec := serve(app, "POST", "/app/workspaces/new", "{}")
		var created struct {
			Path string `json:"path"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &created) != nil || created.Path == "" {
			t.Fatalf("session folder: %d %q", rec.Code, rec.Body.String())
		}
		root, err := filepath.EvalSymlinks(filepath.Join(home, "chats"))
		if err != nil || filepath.Dir(created.Path) != root {
			t.Fatalf("unexpected session folder %s: %v", created.Path, err)
		}
		window := serve(app, "GET", "/api/workspace?project="+url.QueryEscape(created.Path), "")
		var shown struct {
			Name          string `json:"name"`
			SessionFolder bool   `json:"sessionFolder"`
		}
		if window.Code != http.StatusOK || json.Unmarshal(window.Body.Bytes(), &shown) != nil || !shown.SessionFolder || shown.Name != "Session files" {
			t.Fatalf("session folder's window: %d %s", window.Code, window.Body.String())
		}
		return created.Path
	}
	first, second := openChat(), openChat()
	if first == second || hosts.started.Load() != 1 {
		t.Fatalf("opened %s and %s on %d hosts", first, second, hosts.started.Load())
	}
	if rec := serve(app, "GET", "/app/workspaces", ""); strings.TrimSpace(rec.Body.String()) != "null" {
		t.Fatalf("session folder became a recent workspace: %s", rec.Body.String())
	}
}

// The native window uses the same instance-scoped requests as a browser,
// through the launcher's authenticated connection to the background host.
func TestLauncherWorktrees(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	testenv.InitRepository(t, dir)
	app := newTestApp(newTestHosts(t, hostsThatStay))
	openFolder(t, app, dir)
	start := app.host.Load()
	var workspace struct {
		Instance string `json:"instanceId"`
		Host     string `json:"host"`
	}
	rec := serve(app, "GET", "/api/workspace?project="+url.QueryEscape(dir), "")
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &workspace) != nil || workspace.Instance == "" {
		t.Fatalf("discover: %d %s", rec.Code, rec.Body.String())
	}
	request := httptest.NewRequest("POST", "http://localhost/api/workspace/worktrees/open", strings.NewReader(`{"name":"test-window"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Wingman-Instance", workspace.Instance)
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, request)
	var linked struct{ Path string }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &linked) != nil || linked.Path == "" {
		t.Fatalf("open: %d %s", rec.Code, rec.Body.String())
	}
	if got := windowPath(t, app, linked.Path); got != canonical(t, linked.Path)+" "+workspace.Host || app.host.Load() != start {
		t.Fatalf("linked window changed host: %s", got)
	}
	rec = serve(app, "GET", "/api/workspace?project="+url.QueryEscape(linked.Path), "")
	if err := json.Unmarshal(rec.Body.Bytes(), &workspace); err != nil {
		t.Fatal(err)
	}
	if got, err := app.localWorkspace(workspace.Instance); err != nil || got != linked.Path {
		t.Fatalf("reveal resolved %q instead of the worktree %q: %v", got, linked.Path, err)
	}
	for _, foreign := range []string{"", "device:" + workspace.Instance, "00000000-0000-0000-0000-000000000000"} {
		if _, err := app.localWorkspace(foreign); err == nil {
			t.Fatalf("revealed foreign instance %q", foreign)
		}
	}
	for path, want := range map[string]string{linked.Path: "wingman/test-window", dir: "main"} {
		state, err := changes.ReadState(vfs.Host, path)
		if err != nil || state.Branch != want {
			t.Fatalf("branch = %q, want %q: %v", state.Branch, want, err)
		}
	}
}
