package code

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func newSettingsPagesTestApp(t *testing.T) *App {
	t.Helper()
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	t.Setenv("WINGMAN_RELAY", "")
	a, agent := newSettingsTestApp(t)
	agent.workspace = &code.Workspace{RootPath: t.TempDir(), MCP: mcp.NewManager(&mcp.Config{})}
	agent.workspace.SetMCPChangedHandler(a.mcpChanged)
	t.Cleanup(agent.workspace.Close)
	return a
}

// until runs what other goroutines post to the input loop.
func until(t *testing.T, a *App, what string, done func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !done() {
		select {
		case fn := <-a.queue:
			fn()
		case <-deadline:
			t.Fatalf("no %s; popup %+v, chat %q", what, a.popup, a.chat)
		}
	}
}

func popupItem(a *App, label string) (PopupItem, bool) {
	if a.popup == nil {
		return PopupItem{}, false
	}
	i := slices.IndexFunc(a.popup.list.Items, func(item PopupItem) bool { return item.Label == label })
	if i < 0 {
		return PopupItem{}, false
	}
	return a.popup.list.Items[i], true
}

func pick(t *testing.T, a *App, label string) {
	t.Helper()
	until(t, a, "choice "+label, func() bool { _, ok := popupItem(a, label); return ok })
	item, _ := popupItem(a, label)
	a.popup.SelectID(item.ID)
	pressKeys(a, tui.KeyEnter)
}

func answer(t *testing.T, a *App, question, text string) {
	t.Helper()
	until(t, a, "question "+question, func() bool { return a.askActive && strings.Contains(a.askMessage, question) })
	a.editor.SetText("")
	for _, r := range text {
		a.handleKey(tui.KeyEvent{Key: tui.KeyRune, Rune: r})
	}
	asked := a.askResponse
	pressKeys(a, tui.KeyEnter)
	until(t, a, "end of "+question, func() bool { return a.askResponse != asked })
}

func screen(a *App) string {
	lines, _ := a.editor.Render(80, 6, EditorChrome{})
	return termtext.Strip(strings.Join(append(lines, a.chat...), "\n"))
}

func TestSettingsPagesOfTheAgent(t *testing.T) {
	a := newSettingsPagesTestApp(t)
	a.WithDevices(DeviceSource{})
	a.runSettingsCommand("")
	for _, page := range []string{"Provider", "MCP", "Plugins", "Devices"} {
		if _, ok := popupItem(a, page); !ok {
			t.Errorf("no page %s", page)
		}
	}
	pick(t, a, "MCP")
	wantPicker(t, a, "settings › mcp", "add:remote")
	pressKeys(a, tui.KeyEsc)
	wantPicker(t, a, "settings", "mcp")
	a.popup = nil
	a.runSettingsCommand("nonsense")
	if a.popup != nil || a.toast == nil {
		t.Error("an unknown page opened something")
	}

	remote, _ := newRemoteTestApp(t)
	remote.showSettings(pickerPath{}, "")
	if _, ok := popupItem(remote, "MCP"); ok {
		t.Error("offers the servers of this device for an agent on another one")
	}
	t.Setenv("WINGMAN_RELAY", "off")
	a.showSettings(pickerPath{}, "")
	if _, ok := popupItem(a, "Devices"); ok {
		t.Error("offers devices although they are turned off")
	}
}

func TestMCPSettingsAddTurnOffAndRemove(t *testing.T) {
	a := newSettingsPagesTestApp(t)
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "docs", Version: "1"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: "search"}, func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
		return &sdkmcp.CallToolResult{}, nil, nil
	})
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token-1" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	config, err := a.agent.Workspace().MCPConfigPath("global")
	if err != nil {
		t.Fatal(err)
	}
	state := func(want mcp.State) func() bool {
		return func() bool {
			servers := a.agent.Workspace().MCPServers()
			return len(servers) == 1 && servers[0].State == want
		}
	}

	a.runSettingsCommand("mcp")
	pick(t, a, "Add a remote server")
	answer(t, a, "URL", "docs")
	answer(t, a, "starts with http", endpoint.URL+"/mcp")
	pick(t, a, "With an access token")
	until(t, a, "the token question", func() bool { return a.askActive && a.askMessage == "Access token" })
	a.editor.Insert("token-1")
	if text := screen(a); strings.Contains(text, "token-1") || !strings.Contains(text, "•••••••") {
		t.Errorf("the token shows: %s", text)
	}
	answer(t, a, "Access token", "token-1")
	answer(t, a, "Name", "a b")
	answer(t, a, "without spaces", "docs")
	// The open page follows the connection.
	until(t, a, "the tools", func() bool { _, ok := popupItem(a, "Show tools"); return ok })
	if !state(mcp.StateConnected)() || strings.Contains(screen(a), "•") || strings.Contains(strings.Join(a.chat, ""), "token-1") {
		t.Fatalf("%+v, %s", a.agent.Workspace().MCPServers(), screen(a))
	}

	pick(t, a, "Turn off")
	until(t, a, "the disabled server", func() bool { _, ok := popupItem(a, "Turn on"); return ok && state(mcp.StateDisabled)() })
	pick(t, a, "Turn on")
	until(t, a, "the connection", state(mcp.StateConnected))

	pick(t, a, "Remove")
	pick(t, a, "Cancel")
	pick(t, a, "Remove")
	pick(t, a, "Remove it")
	until(t, a, "the empty list", func() bool { return a.popup != nil && a.popup.title == "settings › mcp" })
	if stored, err := mcp.LoadConfig(config); err != nil || len(stored.Servers) != 0 {
		t.Errorf("%+v, %v", stored, err)
	}
}

func TestMCPSettingsAddLocalServer(t *testing.T) {
	a := newSettingsPagesTestApp(t)
	a.runSettingsCommand("mcp")
	pick(t, a, "Add a local server")
	answer(t, a, "Command", "KEY=1 npx -y @example/server-files")
	until(t, a, "the name", func() bool { return a.askActive && strings.Contains(a.askMessage, "Name") })
	if a.editor.Text() != "files" || a.popup != nil {
		t.Errorf("suggests %q", a.editor.Text())
	}
	pressKeys(a, tui.KeyEsc)
	until(t, a, "the list again", func() bool { return !a.askActive && a.popup != nil })
	if len(a.agent.Workspace().MCPServers()) != 0 {
		t.Error("added a server")
	}

	workspace := a.agent.Workspace()
	server := mcp.ServerConfig{Command: "docs"}
	if err := saveMCPServer(workspace, "docs", server); err != nil {
		t.Fatal(err)
	}
	if saveMCPServer(workspace, "docs", mcp.ServerConfig{Command: "other"}) == nil || saveMCPServer(workspace, "again", server) == nil {
		t.Error("replaced or repeated a server")
	}
}

func TestDeviceSettings(t *testing.T) {
	a := newSettingsPagesTestApp(t)
	var removed []string
	copied := make(chan string, 1)
	a.clipboardWrite = func(text string) (bool, error) { copied <- text; return true, nil }
	group := DeviceGroup{}
	a.WithDevices(DeviceSource{
		Name: func() string { return "kiosk" }, NewPassword: func() string { return "seven words" },
		List: func(context.Context) (DeviceGroup, error) { return group, nil },
		Join: func(_ context.Context, relay, password, name string, client bool) error {
			if relay != "https://relay.example.com" || password != "seven words" || name != "kiosk" || !client {
				return errors.New("wrong: " + relay + password + name)
			}
			group = DeviceGroup{Joined: true, Client: true, Devices: []DeviceChoice{
				{ID: "1", Name: name, This: true}, {ID: "2", Name: "office", Online: true, Agents: []string{"Codex"}}, {ID: "3", Name: "ci", Kind: "worker"},
			}}
			return nil
		},
		Remove: func(_ context.Context, id, password string) (string, error) {
			removed = append(removed, id+password)
			group.Devices = group.Devices[:1]
			return "Not confirmed by home", nil
		},
	})
	a.runSettingsCommand("devices")
	pick(t, a, "Start with this device")
	answer(t, a, "relay", "https://relay.example.com")
	pick(t, a, "Copy it")
	until(t, a, "the copy", func() bool { return len(copied) == 1 })
	if text := <-copied; text != "seven words" {
		t.Errorf("copied %q", text)
	}
	pick(t, a, "I saved it")
	answer(t, a, "Name", "kiosk")
	pick(t, a, "No")
	until(t, a, "the devices", func() bool { item, ok := popupItem(a, "office"); return ok && item.Value == "online" })
	if strings.Contains(screen(a), "seven words") {
		t.Errorf("the password is in the chat: %s", screen(a))
	}

	pick(t, a, "ci")
	if item, _ := popupItem(a, "Remove"); !item.Disabled {
		t.Error("offers to remove a container without its key")
	}
	pressKeys(a, tui.KeyEsc)
	pick(t, a, "office")
	pick(t, a, "Remove")
	pick(t, a, "Remove it")
	answer(t, a, "Password", "secret")
	until(t, a, "the shorter list", func() bool { _, ok := popupItem(a, "office"); return a.popup != nil && !ok })
	if !slices.Equal(removed, []string{"2secret"}) || !strings.Contains(screen(a), "Not confirmed by home") {
		t.Errorf("removed %q, chat %s", removed, screen(a))
	}
}

func TestSplitCommand(t *testing.T) {
	env, words, err := splitCommand(`A=1 B="x y" C:\bin\run.exe --name 'a b' c\ d ""`)
	if err != nil || !maps.Equal(env, map[string]string{"A": "1", "B": "x y"}) || !slices.Equal(words, []string{`C:\bin\run.exe`, "--name", "a b", "c d", ""}) {
		t.Fatalf("%v %q %v", env, words, err)
	}
	for _, bad := range []string{"", "A=1", `run "x`, `""`} {
		if _, _, err := splitCommand(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for text, want := range map[string]string{
		"mcp.linear.app": "linear", "docs-server": "docs", "mcp-files": "files", "localhost": "localhost",
		"@example/server-files@latest": "files", `C:\bin\docs-mcp.exe`: "docs", "@x": "server",
	} {
		if got := serverName(text); got != want {
			t.Errorf("%s: %s", text, got)
		}
	}
}

func TestFollowCallbackOnlyVisitsTheLogin(t *testing.T) {
	visits := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { visits++ }))
	defer server.Close()
	login := "https://id.example.com/authorize?redirect_uri=" + url.QueryEscape(server.URL+"/callback")
	for _, bad := range []string{"", server.URL + "/other?code=1", "http://127.0.0.1:1/callback?code=1", "https://evil.example.com/callback"} {
		if err := followCallback(t.Context(), login, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := followCallback(t.Context(), login, server.URL+"/callback?code=1"); err != nil || visits != 1 {
		t.Errorf("%v, %d visits", err, visits)
	}
}
