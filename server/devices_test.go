package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

type deviceSite struct {
	server *Server
	web    *httptest.Server
	home   string // its WINGMAN_HOME
}

func (d *deviceSite) request(t *testing.T, method, target, instance, body string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(method, d.web.URL+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if instance != "" {
		request.Header.Set(instanceHeader, instance)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(data)
}

func (d *deviceSite) json(t *testing.T, method, target, instance, body string, out any) {
	t.Helper()
	response, data := d.request(t, method, target, instance, body)
	if response.StatusCode != http.StatusOK || json.Unmarshal([]byte(data), out) != nil {
		t.Fatalf("%s %s: %d %s", method, target, response.StatusCode, data)
	}
}

func deviceTestRelay(t *testing.T) string {
	t.Helper()
	relay := device.NewRelay()
	front := httptest.NewServer(relay)
	t.Cleanup(func() { relay.Close(); front.Close() })
	return front.URL
}

// newDeviceSite starts the desktop server of a computer with its own state,
// which stays the state of this process.
func newDeviceSite(t *testing.T) *deviceSite {
	t.Helper()
	site := &deviceSite{home: testenv.WingmanHome(t)}
	s, err := New(t.Context(), canonicalPath(t.TempDir()), &ServerOptions{NoBrowser: true, Projects: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	site.server, site.web = s, httptest.NewServer(s)
	t.Cleanup(site.web.Close)
	return site
}

// deviceSites starts the desktop servers of two computers and joins them
// through the API their settings page uses.
func deviceSites(t *testing.T) (home, office *deviceSite) {
	t.Helper()
	protocolTestGateway(t)
	relay := deviceTestRelay(t)
	start := func(name, password string) *deviceSite {
		site := newDeviceSite(t)
		var state devicesResponse
		if site.json(t, http.MethodGet, "/api/devices", "", "", &state); state.Joined || state.Name == "" {
			t.Fatalf("before joining: %+v", state)
		}
		body, _ := json.Marshal(map[string]string{"relay": relay + "/", "password": password, "name": name})
		if site.json(t, http.MethodPost, "/api/devices/join", "", string(body), &state); !state.Joined || state.Name != name || state.Relay != relay {
			t.Fatalf("after joining: %+v", state)
		}
		return site
	}
	password := device.NewPassword()
	home = start("home", password)
	office = start("office", password)
	waitProtocol(t, func() bool {
		var state devicesResponse
		office.json(t, http.MethodGet, "/api/devices", "", "", &state)
		return len(state.Devices) == 2 && state.Devices[0].Online && state.Devices[1].Online && state.Devices[1].Name == "home"
	})
	return home, office
}

func TestWindowShowsAProjectOfAnotherComputer(t *testing.T) {
	home, office := deviceSites(t)
	var state devicesResponse
	office.json(t, http.MethodGet, "/api/devices", "", "", &state)
	remote := state.Devices[1]
	if !state.Devices[0].This || remote.This || remote.Kind != "computer" || remote.Platform == "" || len(remote.Agents) == 0 || remote.Agents[0].ID != "wingman" {
		t.Fatalf("devices: %+v", state.Devices)
	}
	if !home.server.Reachable() || !office.server.Reachable() {
		t.Fatal("a joined server does not count as reachable")
	}

	// The folder is chosen on the other computer.
	folder := canonicalPath(t.TempDir())
	if err := os.Mkdir(filepath.Join(folder, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	folders := "/api/devices/" + remote.ID + "/folders"
	var listed Folders
	office.json(t, http.MethodGet, folders+"?path="+url.QueryEscape(folder), "", "", &listed)
	if len(listed.Folders) != 1 || listed.Folders[0].Path != filepath.Join(folder, "project") || listed.Parent != filepath.Dir(folder) {
		t.Fatalf("folders: %+v", listed)
	}
	if response, _ := office.request(t, http.MethodGet, folders+"?path=relative", "", ""); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("a relative path: %d", response.StatusCode)
	}
	if response, _ := office.request(t, http.MethodPost, folders, "", `{"path":"`+filepath.ToSlash(folder)+`/missing"}`); response.StatusCode != http.StatusNotFound {
		t.Fatalf("a missing folder: %d", response.StatusCode)
	}
	t.Setenv("WINGMAN_HOME", home.home)
	var opened struct{ Project string }
	body, _ := json.Marshal(map[string]string{"path": filepath.Join(folder, "project")})
	office.json(t, http.MethodPost, folders, "", string(body), &opened)
	office.json(t, http.MethodGet, folders, "", "", &listed)
	if len(listed.Recent) != 1 || listed.Recent[0] != filepath.Join(folder, "project") {
		t.Fatalf("recent folders: %+v", listed.Recent)
	}

	var window struct {
		windowResponse
		Device struct{ ID, Name string }
	}
	office.json(t, http.MethodGet, "/api/workspace?project="+url.QueryEscape(opened.Project), "", "", &window)
	if window.Host != home.server.host.id || window.Path != filepath.Join(folder, "project") || window.Device.ID != remote.ID || window.Device.Name != "home" {
		t.Fatalf("the window shows %+v", window)
	}
	instance := devicePrefix + remote.ID + ":" + window.InstanceID
	var again windowResponse
	if office.json(t, http.MethodGet, "/api/workspace", instance, "", &again); again.InstanceID != window.InstanceID {
		t.Fatalf("the window changed: %+v", again)
	}

	// Files go to the other computer, and none of its pages runs here.
	if response, data := office.request(t, http.MethodPost, "/content?path=page.html", instance, "<script>alert(1)</script>"); response.StatusCode != http.StatusOK {
		t.Fatalf("upload: %d %s", response.StatusCode, data)
	}
	if data, err := os.ReadFile(filepath.Join(folder, "project", "page.html")); err != nil || !strings.Contains(string(data), "script") {
		t.Fatalf("uploaded: %q %v", data, err)
	}
	response, data := office.request(t, http.MethodGet, "/content?path=page.html&instance="+url.QueryEscape(instance), "", "")
	if response.StatusCode != http.StatusOK || data != "<script>alert(1)</script>" || !strings.HasPrefix(response.Header.Get("Content-Security-Policy"), "sandbox") || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d %q %v", response.StatusCode, data, response.Header)
	}

	// Its sessions are the ones at home.
	client := protocolTestClient(t, "ws"+strings.TrimPrefix(office.web.URL, "http")+"/ahp?instance="+url.QueryEscape(instance), "office-window")
	session := hostTestSession(t, client, "ahp-session:/remote", fileuri.FromPath(window.Path))
	chat, sub := subscribeChat(t, client, *session.DefaultChat)
	send(t, client, chat.Resource, "from-the-office", 1)
	until(t, chat, sub, func(e types.ActionEnvelope) bool {
		_, ok := e.Action.Value.(*types.ChatTurnCompleteAction)
		return ok
	})
	if !hasSession(home.server.host, "ahp-session:/remote") || hasSession(office.server.host, "ahp-session:/remote") {
		t.Fatal("the session is not the other computer's")
	}

	// A setting of the window stays on this computer.
	t.Setenv("WINGMAN_HOME", office.home)
	const choice = `{"sessions":{"groupBy":"folder"}}`
	if response, data := office.request(t, http.MethodPatch, "/api/settings", instance, choice); response.StatusCode != http.StatusOK {
		t.Fatalf("setting: %d %s", response.StatusCode, data)
	}
	for _, id := range []string{instance, office.server.InstanceID()} {
		if response, data := office.request(t, http.MethodGet, "/api/settings", id, ""); response.StatusCode != http.StatusOK || strings.TrimSpace(data) != choice {
			t.Fatalf("window %s: setting %d %s", id, response.StatusCode, data)
		}
	}
	t.Setenv("WINGMAN_HOME", home.home)
	if response, data := home.request(t, http.MethodGet, "/api/settings", home.server.InstanceID(), ""); response.StatusCode != http.StatusOK || strings.TrimSpace(data) != "{}" {
		t.Fatalf("the other computer's settings: %d %s", response.StatusCode, data)
	}

	for name, attempt := range map[string]struct {
		method, target, instance, origin string
		status                           int
	}{
		"reveal in its file manager": {http.MethodPost, "/api/workspace/reveal", instance, "", http.StatusNotFound},
		"a browser on its screen":    {http.MethodGet, "/api/v2/chats/" + url.PathEscape(chat.Resource) + "/browser", instance, "", http.StatusNotFound},
		"its windows and displays":   {http.MethodGet, "/api/v2/chats/" + url.PathEscape(chat.Resource) + "/computer", instance, "", http.StatusNotFound},
		"its preview server":         {http.MethodGet, "/preview?path=page.html", instance, "", http.StatusNotFound},
		"another website":            {http.MethodGet, "/ahp?instance=" + url.QueryEscape(instance), "", "https://evil.example.com", http.StatusForbidden},
		"an unknown computer":        {http.MethodGet, "/content?path=page.html", devicePrefix + "someone:" + window.InstanceID, "", http.StatusNotFound},
		"an unknown window":          {http.MethodGet, "/content?path=page.html", devicePrefix + remote.ID + ":other", "", http.StatusConflict},
	} {
		request, _ := http.NewRequest(attempt.method, office.web.URL+attempt.target, nil)
		if attempt.instance != "" {
			request.Header.Set(instanceHeader, attempt.instance)
		}
		if attempt.origin != "" {
			request.Header.Set("Origin", attempt.origin)
		}
		if response, err := http.DefaultClient.Do(request); err != nil || response.StatusCode != attempt.status {
			t.Errorf("%s: %v %v", name, response, err)
		}
	}
}

// hasSession asks the host itself, whatever connects to it.
func hasSession(h *Host, session string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions[session] != nil
}

func TestDeviceReachesOnlyTheWorkspace(t *testing.T) {
	home, office := deviceSites(t)
	link := office.server.devices.current()
	id := home.server.devices.current().device.ID
	for _, target := range []string{
		"/", "/api/devices", "/api/usage", "/api/settings", "/preview?path=a", "/api/workspace/reveal", "/__wingman/host",
	} {
		var answer any
		if err := CallDevice(t.Context(), link.client, id, http.MethodGet, target, nil, &answer); err == nil || !strings.Contains(err.Error(), "404") && !strings.Contains(err.Error(), "not found") {
			t.Errorf("%s: %v", target, err)
		}
	}
	// A computer does not lead on to the others.
	var answer any
	project := devicePrefix + string(link.device.ID) + ":" + t.TempDir()
	if err := CallDevice(t.Context(), link.client, id, http.MethodGet, "/api/workspace?project="+url.QueryEscape(project), nil, &answer); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("the other computer led on to a third: %v %v", answer, err)
	}
}

func TestLeavingEndsTheAccess(t *testing.T) {
	home, office := deviceSites(t)
	t.Setenv("WINGMAN_HOME", home.home)
	id := string(home.server.devices.current().device.ID)
	var state devicesResponse
	if home.json(t, http.MethodPost, "/api/devices/"+id+"/remove", "", "{}", &state); state.Joined || home.server.Reachable() {
		t.Fatalf("after leaving: %+v", state)
	}
	if _, err := os.Stat(filepath.Join(home.home, device.StateFile)); !os.IsNotExist(err) {
		t.Fatalf("the key is still there: %v", err)
	}
	waitProtocol(t, func() bool {
		office.json(t, http.MethodGet, "/api/devices", "", "", &state)
		return len(state.Devices) == 1 && state.Devices[0].This
	})
}

// A computer that joins as a client uses the others and accepts none, and a
// change made by another process, such as the command line, takes effect.
func TestServerFollowsAJoinElsewhere(t *testing.T) {
	protocolTestGateway(t)
	relay := device.NewRelay()
	front := httptest.NewServer(relay)
	t.Cleanup(func() { relay.Close(); front.Close() })
	testenv.WingmanHome(t)
	s, err := New(t.Context(), canonicalPath(t.TempDir()), &ServerOptions{NoBrowser: true, Projects: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	joined, err := device.Join(t.Context(), front.URL, device.NewPassword(), "laptop", device.ClientOnly)
	if err != nil {
		t.Fatal(err)
	}
	waitProtocol(t, func() bool { return s.devices.current() != nil })
	if state := s.devices.overview(t.Context()); !state.Client || len(state.Devices) != 1 || state.Devices[0].Kind != "client" || s.Reachable() {
		t.Fatalf("joined as a client: %+v", state)
	}
	if err := joined.Remove(joined.ID, ""); err != nil {
		t.Fatal(err)
	}
	waitProtocol(t, func() bool { return s.devices.current() == nil })
}

// deviceTestClient reaches a handler of one computer from the other.
func deviceTestClient(t *testing.T, home *device.Device, handler http.Handler, office *device.Device) *device.Client {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	online := make(chan struct{}, 1)
	served := make(chan error, 1)
	go func() {
		served <- home.Serve(ctx, handler, func(err error) {
			if err == nil {
				online <- struct{}{}
			}
		})
	}()
	t.Cleanup(func() { cancel(); <-served })
	select {
	case <-online:
	case <-time.After(10 * time.Second):
		t.Fatal("offline")
	}
	client, err := office.NewClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

func TestHostileComputerCannotControlTheTerminal(t *testing.T) {
	home, office := deviceTestPair(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/computer", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, Computer{Platform: "linux\x1b[2J", Agents: []AgentEntry{{ID: "x\x1b]52;c;eA==\a", Name: "X\nY"}}})
	})
	mux.HandleFunc("/api/workspace", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "null") })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "\x1b]52;c;eA==\a", http.StatusTeapot) })
	client := deviceTestClient(t, home, mux, office)

	list, err := ListDevices(t.Context(), client)
	if err != nil || len(list) != 2 || len(list[1].Agents) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	failure := CallDevice(t.Context(), client, home.ID, http.MethodGet, "/other", nil, nil)
	if failure == nil {
		t.Fatal("no error")
	}
	text := list[1].Platform + list[1].Agents[0].ID + list[1].Agents[0].Name + failure.Error()
	if strings.ContainsFunc(text, unicode.IsControl) {
		t.Fatalf("%q", text)
	}

	s := &Server{devices: &devices{link: &deviceLink{device: office, client: client}}}
	answer := httptest.NewRecorder()
	s.serveDeviceWorkspace(answer, httptest.NewRequest(http.MethodGet, "/api/workspace", nil), home.ID, "", "/x")
	if answer.Code != http.StatusBadGateway {
		t.Fatalf("a project without a description: %d %s", answer.Code, answer.Body)
	}
}

func TestHostWithoutAWindowServesDevices(t *testing.T) {
	home, office := deviceTestPair(t)
	protocolTestGateway(t)
	root := canonicalPath(t.TempDir())
	host, _ := hostTestStart(t, root, "local-token")
	client := deviceTestClient(t, home, host.DeviceHandler(), office)
	var window windowResponse
	if err := CallDevice(t.Context(), client, home.ID, http.MethodGet, "/api/workspace?project="+url.QueryEscape(root), nil, &window); err != nil || window.Path != root {
		t.Fatalf("workspace: %+v %v", window, err)
	}
	var answer any
	if err := CallDevice(t.Context(), client, home.ID, http.MethodGet, "/api/workspace?instance=other", nil, &answer); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("an unknown window: %v", err)
	}
}

func TestRelayTurnedOffIsNotOffered(t *testing.T) {
	protocolTestGateway(t)
	site := newDeviceSite(t)
	offered := func() bool {
		var workspace workspaceResponse
		site.json(t, http.MethodGet, "/api/workspace", "", "", &workspace)
		return workspace.Relay
	}
	if !offered() {
		t.Fatal("not offered by default")
	}
	t.Setenv("WINGMAN_RELAY", "off")
	if offered() {
		t.Fatal("offered although it is disabled")
	}
	body, _ := json.Marshal(map[string]string{"relay": deviceTestRelay(t), "password": device.NewPassword(), "name": "home"})
	if response, _ := site.request(t, http.MethodPost, "/api/devices/join", "", string(body)); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("join answered %d", response.StatusCode)
	}
}
