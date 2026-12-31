package code

import (
	"context"
	"testing"

	"github.com/adrianliechti/go-cli/tui"
)

func TestCtrlPOpensGroupedCommandCenterAndCtrlKStillEdits(t *testing.T) {
	a := &App{ctx: context.Background(), queue: make(chan func(), 64), agent: newUITestAgent(nil), editor: NewEditor()}
	a.editor.SetText("keep remove")
	a.editor.cursor = 4
	a.handleKey(tui.KeyEvent{Key: tui.KeyCtrl, Rune: 'k'})
	if got := a.editor.Text(); got != "keep" {
		t.Fatalf("ctrl+k text = %q", got)
	}

	a.handleKey(tui.KeyEvent{Key: tui.KeyCtrl, Rune: 'p'})
	if a.popup == nil || a.popup.kind != popupPalette {
		t.Fatal("ctrl+p did not open command center")
	}
	groups := map[string]bool{}
	last := ""
	for _, item := range a.popup.list.Items {
		if item.Group != last && groups[item.Group] {
			t.Errorf("%s group is split", item.Group)
		}
		last = item.Group
		groups[item.Group] = true
	}
	for _, want := range []string{"Workspace", "Session", "Agent", "Application"} {
		if !groups[want] {
			t.Errorf("missing %s group", want)
		}
	}
	if groups["Appearance"] {
		t.Error("removed theme feature left an Appearance group")
	}
}

func TestCommandCenterRefreshesWhenBusyStateFlips(t *testing.T) {
	a := &App{ctx: context.Background(), queue: make(chan func(), 64), agent: newUITestAgent(nil), editor: NewEditor()}
	a.phase.Store(int32(PhaseThinking))

	a.showCommandCenter()
	if item := findPopupItem(a.popup, "builtin:/model"); item == nil || !item.Disabled {
		t.Fatal("/model not disabled while busy")
	}
	if findPopupItem(a.popup, "action:interrupt") == nil {
		t.Fatal("interrupt action missing while busy")
	}

	a.popup.SetQuery("model")
	a.popup.SelectID("builtin:/model")

	a.phase.Store(int32(PhaseIdle))
	a.refreshPicker()

	if a.popup == nil || a.popup.list.Query != "model" {
		t.Fatal("query not preserved across refresh")
	}
	if item := findPopupItem(a.popup, "builtin:/model"); item == nil || item.Disabled {
		t.Fatal("/model still disabled after the turn finished")
	}
	if findPopupItem(a.popup, "action:interrupt") != nil {
		t.Fatal("interrupt action still listed while idle")
	}
	if item, ok := a.popup.Current(); !ok || item.ID != "builtin:/model" {
		t.Fatalf("selection not preserved: %+v, %v", item, ok)
	}
}

func TestEffortIsNotAStandaloneBuiltinCommand(t *testing.T) {
	a := &App{ctx: context.Background(), queue: make(chan func(), 64), agent: newUITestAgent(nil), editor: NewEditor()}
	if command := a.findBuiltin("/effort"); command != nil {
		t.Fatalf("found removed command: %+v", command)
	}
	a.showCommandCenter()
	if item := findPopupItem(a.popup, "builtin:/effort"); item != nil {
		t.Fatalf("command center contains removed command: %+v", item)
	}
}

func TestCommandCenterShowsAgentModes(t *testing.T) {
	a := &App{ctx: context.Background(), queue: make(chan func(), 64), agent: newUITestAgent(nil), editor: NewEditor()}
	a.showCommandCenter()
	if item := findPopupItem(a.popup, "builtin:/unattended"); item == nil || item.Group != "Agent" || item.Shortcut != "shift+tab" || item.Checked {
		t.Fatalf("unattended mode command = %+v", item)
	}
	if agentItem := findPopupItem(a.popup, "builtin:/agent"); agentItem == nil || agentItem.Shortcut != "tab" || !agentItem.Checked {
		t.Fatalf("current agent mode command = %+v", agentItem)
	}
}

func findPopupItem(p *Popup, id string) *PopupItem {
	for i := range p.list.Items {
		if p.list.Items[i].ID == id {
			return &p.list.Items[i]
		}
	}
	return nil
}
