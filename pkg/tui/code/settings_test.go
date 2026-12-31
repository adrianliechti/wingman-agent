package code

import (
	"context"
	"strings"
	"testing"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

func newSettingsTestApp(t *testing.T) (*App, *uiTestAgent) {
	t.Helper()
	a, _ := newDiffPanelTestApp(t, 100, 24)
	a.queue = make(chan func(), 8)
	agent := a.agent.(*uiTestAgent)
	agent.models = []model.Model{{ID: agent.model, Name: "GPT 5.6 Sol"}, {ID: "other", Name: "Other model"}}
	return a, agent
}

func pressKeys(a *App, keys ...tui.Key) {
	for _, key := range keys {
		a.handleKey(tui.KeyEvent{Key: key})
	}
}

// wantPicker checks the breadcrumb and the item under the cursor.
func wantPicker(t *testing.T, a *App, title, current string) {
	t.Helper()
	if title == "" {
		if a.popup != nil {
			t.Fatalf("%q is still open", a.popup.title)
		}
		return
	}
	if a.popup == nil {
		t.Fatalf("%q is not open", title)
	}
	if item, _ := a.popup.Current(); a.popup.title != title || item.ID != current {
		t.Fatalf("%q is open at %q, want %q at %q", a.popup.title, item.ID, title, current)
	}
}

func TestModelCommandSelectsModelThenEffort(t *testing.T) {
	a, agent := newSettingsTestApp(t)
	a.showModelPicker(pickerPath{})
	wantPicker(t, a, "model", agent.model)
	pressKeys(a, tui.KeyDown, tui.KeyEnter)
	wantPicker(t, a, "model", "other") // until it is applied
	waitForSessionOperation(t, a)
	if agent.model != "other" {
		t.Fatalf("model = %q", agent.model)
	}
	wantPicker(t, a, "model › effort", "medium")
	pressKeys(a, tui.KeyEsc)
	wantPicker(t, a, "model", "other")
	pressKeys(a, tui.KeyEnter)
	waitForSessionOperation(t, a)
	pressKeys(a, tui.KeyDown, tui.KeyEnter)
	waitForSessionOperation(t, a)
	if agent.effort != "high" || a.toast != nil {
		t.Fatalf("effort %q, toast %+v", agent.effort, a.toast)
	}
	wantPicker(t, a, "", "")

	a.showModelPicker(pickerPath{})
	pressKeys(a, tui.KeyEsc)
	wantPicker(t, a, "", "")
}

func TestEffortFallsBackToTheDefault(t *testing.T) {
	a, agent := newSettingsTestApp(t)
	agent.effort, agent.efforts = "", []string{"low", "default", "high"}
	if effort := a.settings()[1]; effort.id != "effort" || effort.current != "default" {
		t.Fatalf("effort = %+v", effort)
	}
	agent.efforts = nil
	for _, s := range a.settings() {
		if s.id == "effort" {
			t.Fatal("offers no choice")
		}
	}
	a.showModelPicker(pickerPath{})
	pressKeys(a, tui.KeyEnter)
	waitForSessionOperation(t, a)
	wantPicker(t, a, "", "") // the model has no effort to choose
}

func TestSettingsChangeValues(t *testing.T) {
	a, agent := newSettingsTestApp(t)
	a.showSettings(pickerPath{}, "")

	pressKeys(a, tui.KeyRight) // the next model
	waitForSessionOperation(t, a)
	if item, _ := a.popup.Current(); item.Value != "Other model" {
		t.Fatalf("shows %q", item.Value)
	}
	pressKeys(a, tui.KeyRight) // around to the first
	waitForSessionOperation(t, a)
	pressKeys(a, tui.KeyDown, tui.KeyLeft)
	waitForSessionOperation(t, a)
	if agent.model != "gpt-5.6-sol" || agent.effort != "low" {
		t.Fatalf("model %q, effort %q", agent.model, agent.effort)
	}
	wantPicker(t, a, "settings", "effort")

	pressKeys(a, tui.KeyDown, tui.KeyEnter)
	wantPicker(t, a, "settings › mode", "agent")
	a.handlePaste("plan")
	pressKeys(a, tui.KeyEnter)
	waitForSessionOperation(t, a)
	if agent.mode != "plan" {
		t.Fatalf("mode = %q", agent.mode)
	}
	wantPicker(t, a, "settings", "mode")
	pressKeys(a, tui.KeyEnter, tui.KeyEsc)
	wantPicker(t, a, "settings", "mode")
	pressKeys(a, tui.KeyEsc)
	wantPicker(t, a, "", "")
}

func TestSettingsDuringTurn(t *testing.T) {
	a, agent := newSettingsTestApp(t)
	a.phase.Store(int32(PhaseThinking))
	a.showSettings(pickerPath{}, "")
	wantPicker(t, a, "settings", "mode") // the first that can change
	pressKeys(a, tui.KeyRight)
	waitForSessionOperation(t, a)
	pressKeys(a, tui.KeyUp, tui.KeyRight, tui.KeyEnter)
	if agent.mode != "plan" || agent.effort != "medium" || a.operation != operationNone {
		t.Fatalf("mode %q, effort %q during a turn", agent.mode, agent.effort)
	}
	wantPicker(t, a, "settings", "effort")

	a.phase.Store(int32(PhaseIdle))
	a.refreshPicker()
	pressKeys(a, tui.KeyRight)
	waitForSessionOperation(t, a)
	if agent.effort != "high" {
		t.Fatalf("effort = %q after the turn", agent.effort)
	}

	// The turn started while the choices were open.
	pressKeys(a, tui.KeyEnter)
	a.phase.Store(int32(PhaseThinking))
	pressKeys(a, tui.KeyUp, tui.KeyEnter)
	if agent.effort != "high" || a.toast == nil {
		t.Fatalf("effort = %q, toast %+v", agent.effort, a.toast)
	}
	a.render()
	if lines := strings.Split(termtext.Strip(strings.Join(pickerLines(a), "\n")), "\n"); !strings.Contains(lines[len(lines)-1], "when the current turn finishes") {
		t.Fatalf("does not say why: %q", lines)
	}
}

func pickerLines(a *App) []string {
	width := a.width()
	return append(a.popup.Render(width), a.hintLine(a.popup, width))
}

func TestPickerBreadcrumb(t *testing.T) {
	a, _ := newSettingsTestApp(t)
	open := func() {
		a.showCommandCenter()
		a.popup.SelectID("builtin:/settings")
		pressKeys(a, tui.KeyEnter, tui.KeyDown, tui.KeyEnter)
		wantPicker(t, a, "commands › settings › effort", "medium")
	}
	click := func(label string) {
		a.render()
		line := termtext.Strip(a.popup.Render(a.width())[a.popup.closeRow])
		before, _, ok := strings.Cut(line, label)
		if !ok {
			t.Fatalf("no %q in %q", label, line)
		}
		a.handleEvent(tui.MouseEvent{Kind: tui.MousePress, X: termtext.Width(before) + 1, Y: a.mouse.popupStart + a.popup.closeRow + 1})
	}

	open()
	click("effort")
	click("type to search")
	wantPicker(t, a, "commands › settings › effort", "medium")
	click("settings")
	wantPicker(t, a, "commands › settings", "effort")
	open()
	click("commands")
	if a.popup == nil || a.popup.title != commandCenterTitle {
		t.Fatal("did not go back two levels")
	}
	open()
	pressKeys(a, tui.KeyBackspace, tui.KeyBackspace)
	if a.popup == nil || a.popup.title != commandCenterTitle {
		t.Fatal("Backspace did not go back")
	}
}

func TestSettingsFitEveryWidth(t *testing.T) {
	a, agent := newSettingsTestApp(t)
	agent.models = nil
	for _, name := range strings.Split("abcdefghijklmnopqrst", "") {
		agent.models = append(agent.models, model.Model{ID: name, Name: "Model " + name, Description: "number " + name})
	}
	for _, open := range []func(){
		func() { a.showSettings(pickerPath{}, "") },
		func() { a.showModelPicker(pickerPath{}) },
	} {
		open()
		for width := 1; width < 130; width++ {
			rows := len(a.popup.Render(width))
			for _, line := range append(a.popup.Render(width), a.hintLine(a.popup, width)) {
				if termtext.Width(line) > width {
					t.Fatalf("width %d: %q", width, termtext.Strip(line))
				}
			}
			a.popup.SetQuery("no such thing")
			if searched := len(a.popup.Render(width)); searched != rows {
				t.Fatalf("width %d: searching changed the height from %d to %d", width, rows, searched)
			}
			a.popup.SetQuery("")
		}
	}
}

func TestSettingsOffersUnattended(t *testing.T) {
	a, base := newSettingsTestApp(t)
	agent := &unattendedUITestAgent{uiTestAgent: base}
	a.agent = agent
	settings := a.settings()
	last := settings[len(settings)-1]
	if last.id != "unattended" || last.current != "off" {
		t.Fatalf("settings = %+v", settings)
	}
	if err := last.set(context.Background(), "", "on"); err != nil || !agent.unattended {
		t.Fatalf("unattended = %t, %v", agent.unattended, err)
	}
	if settings = a.settings(); settings[len(settings)-1].current != "on" {
		t.Fatal("still shows off")
	}
}
