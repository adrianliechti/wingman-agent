package code

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/remote"
	"github.com/adrianliechti/wingman-agent/pkg/tui/ansi"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// uiRemoteAgent works in a folder of a computer called home.
type uiRemoteAgent struct {
	*uiTestAgent
	busy, detached bool
	folder         string
	shown          []string
}

var _ remoteAgent = (*remote.Agent)(nil)

func (a *uiRemoteAgent) Name() string               { return "wingman@home" }
func (a *uiRemoteAgent) Location() (string, string) { return "home", a.folder }
func (a *uiRemoteAgent) Show(id string)             { a.shown = append(a.shown, id) }
func (a *uiRemoteAgent) Busy(string) bool           { return a.busy }
func (a *uiRemoteAgent) Detach()                    { a.detached = true }

func newRemoteTestApp(t *testing.T) (*App, *uiRemoteAgent) {
	t.Helper()
	agent := &uiRemoteAgent{uiTestAgent: newUITestAgent(nil), folder: "/home/me/shop"}
	agent.workspace = &code.Workspace{}
	return New(t.Context(), agent, "session"), agent
}

func TestRemoteAgentHidesWhatIsNotHere(t *testing.T) {
	app, _ := newRemoteTestApp(t)
	var names []string
	for _, command := range app.availableCommands() {
		names = append(names, command.Name)
	}
	listed := strings.Join(names, " ") + " "
	for _, name := range []string{"/diff ", "/skills ", "/plugins ", "/mcp ", "/harness "} {
		if strings.Contains(listed, name) {
			t.Errorf("%sis offered in %s", name, listed)
		}
	}
	if files := app.collectFiles(); len(files) != 0 {
		t.Errorf("files of this computer: %v", files)
	}
	if title := app.terminalTitle(); title != "Wingman — shop @ home" {
		t.Errorf("title %q", title)
	}
	if footer := ansi.Strip(app.footerLine(200)); !strings.Contains(footer, "wingman@home") {
		t.Errorf("footer %q", footer)
	}
	app.editor.SetText("!touch here")
	app.submitInput()
	if app.operation != operationNone || app.toast == nil || !strings.Contains(app.toast.message, "home") {
		t.Errorf("a command ran here: %+v", app.toast)
	}
}

func TestRemoteAgentShowsTurnsOfOthers(t *testing.T) {
	app, agent := newRemoteTestApp(t)
	update := func(busy bool) AppPhase {
		agent.busy = busy
		app.metadataPending.Store(true)
		app.refreshMetadata()
		return app.getPhase()
	}
	if phase := update(true); phase != PhaseThinking {
		t.Fatalf("phase %v while another device's turn runs", phase)
	}
	if phase := update(false); phase != PhaseIdle {
		t.Fatalf("phase %v after it", phase)
	}
	agent.busy = true
	app.activateSession("other")
	if phase := app.getPhase(); phase != PhaseThinking {
		t.Fatalf("phase %v in a session that runs", phase)
	}
	if !slices.Equal(agent.shown, []string{"other"}) {
		t.Fatalf("asked what waits in %q", agent.shown)
	}
}

func TestRemoteAgentDoesNotControlTheTerminal(t *testing.T) {
	app, agent := newRemoteTestApp(t)
	const attack = "\x1b]52;c;eA==\a"
	agent.folder = "/home/me/shop" + attack
	app.showToast("failed"+attack, theme.Default.Yellow)
	for _, text := range []string{app.location(), app.projectName(), app.terminalTitle(), app.toast.message} {
		if strings.ContainsAny(text, "\x1b\a") {
			t.Errorf("%q", text)
		}
	}
	for name, want := range map[string]string{
		"claude@home":    "claude@home",
		"claude@my mac":  `"claude@my mac"`,
		"claude@x;$(id)": "'claude@x;$(id)'",
		"claude@a'b`id`": "'claude@a'\\''b`id`'",
	} {
		if got := shellQuote(name); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestAgentPickerSwitches(t *testing.T) {
	app, _ := newRemoteTestApp(t)
	var opened string
	fail := errors.New("offline")
	app.WithAgents(AgentSource{
		List: func(context.Context) ([]AgentChoice, error) {
			return []AgentChoice{{ID: "wingman", Name: "Wingman"}, {ID: "wingman@home", Name: "Wingman", Computer: "home"}, {ID: "claude@home", Name: "Claude", Computer: "home"}}, nil
		},
		Open: func(_ context.Context, choice AgentChoice) error { opened = choice.ID; return fail },
	})
	app.showAgentPicker(false)
	(<-app.queue)()
	if item, ok := app.popup.Current(); !ok || item.ID != "wingman@home" || !item.Checked || item.Detail != "home" {
		t.Fatalf("selected %+v", item)
	}
	choose := func() {
		app.showAgentPicker(false)
		(<-app.queue)()
		app.popup.onAccept([]string{"claude@home"})
		app.popup = nil
		(<-app.queue)()
	}
	app.popup = nil
	choose()
	select {
	case <-app.quit:
		t.Fatal("the UI ended without another agent")
	default:
	}
	fail = nil
	choose()
	select {
	case <-app.quit:
	default:
		t.Fatal("the UI does not make room")
	}
	if opened != "claude@home" {
		t.Fatalf("opened %q", opened)
	}
}
