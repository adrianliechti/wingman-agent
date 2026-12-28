//go:build darwin && cgo

package main

import (
	"image"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

// Synthetic windows in front-to-back order. The shared monitor sits to
// the left of the main display. Never query or control any real application.
func TestDisplayInputTarget(t *testing.T) {
	view := computer.View{Target: "Display 2", Origin: image.Pt(-800, 0), Size: image.Pt(800, 600)}
	surface := &macSurface{desktopTarget: desktopTarget{Display: true, ID: 1}, windows: []desktopTarget{
		{ID: 1, Display: true, Bounds: image.Rect(-800, 0, 0, 600)},
		{ID: 2, PID: 12, Label: "Other display", Bounds: image.Rect(0, 0, 600, 600)},
		{ID: 3, PID: 13, Active: true, Label: "Keynote", Bounds: image.Rect(-760, 50, -420, 480)},
		{ID: 4, PID: 14, Blocked: true, Bounds: image.Rect(-410, 20, -300, 180)},
		{ID: 5, PID: 15, Label: "Notes", Bounds: image.Rect(-520, 10, -40, 500)},
	}}
	click := func(x, y int) computer.Action {
		return computer.Action{Type: "click", Point: image.Pt(x, y)}
	}
	keys := computer.Action{Type: "keypress", Keys: []string{"cmd", "a"}}
	typing := computer.Action{Type: "type", Text: "Title"}
	for _, tc := range []struct {
		name    string
		actions []computer.Action
		want    string
	}{
		{"overlap", []computer.Action{click(300, 160)}, "Keynote on Display 2"},
		{"keyboard", []computer.Action{keys, typing}, "Keynote on Display 2"},
		{"visible part of second app", []computer.Action{{Type: "wait"}, click(600, 200), keys, typing}, "Notes on Display 2"},
		{"cross-window batch", []computer.Action{click(80, 120), click(680, 125)}, ""},
		{"unavailable window blocks click-through", []computer.Action{click(450, 100)}, ""},
		{"empty area", []computer.Action{click(1, 1)}, ""},
		{"drag within window", []computer.Action{{Type: "drag", Point: image.Pt(60, 90), Path: []image.Point{{60, 90}, {310, 150}}}}, "Keynote on Display 2"},
		{"drag through another window", []computer.Action{{Type: "drag", Point: image.Pt(60, 90), Path: []image.Point{{60, 90}, {500, 300}, {100, 100}}}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := surface.InputTarget(view, tc.actions)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
	surface.windows = append([]desktopTarget{{ID: 6, PID: 16, Own: true, Blocked: true, Bounds: image.Rect(-710, 100, -560, 200)}}, surface.windows...)
	if _, err := surface.InputTarget(view, []computer.Action{click(150, 150)}); err == nil {
		t.Fatal("click passed through Wingman's approval window")
	}
	if _, err := surface.InputTarget(view, []computer.Action{typing}); err == nil {
		t.Fatal("keyboard input fell through Wingman into another app")
	}
	surface.windows = surface.windows[1:]
	surface.windows[2].Blocked = true
	if _, err := surface.InputTarget(view, []computer.Action{typing}); err == nil {
		t.Fatal("keyboard input fell through a blocked front window")
	}
}

func TestMacAppLaunch(t *testing.T) {
	shortcut := computer.Action{Type: "keypress", Keys: []string{"cmd", "space"}}
	enter := computer.Action{Type: "keypress", Keys: []string{"enter"}}
	typing := computer.Action{Type: "type", Text: "TextEdit"}
	wait := computer.Action{Type: "wait"}
	launch := []computer.Action{shortcut, wait, typing, enter, wait, {Type: "screenshot"}}
	display := &macSurface{desktopTarget: desktopTarget{Display: true}}
	for _, batch := range [][]computer.Action{
		{shortcut}, {shortcut, typing}, {typing, shortcut, enter},
		{shortcut, typing, enter, typing}, {shortcut, {Type: "type", Text: "/tmp/Test.app"}, enter},
		{shortcut, {Type: "type", Text: "https://example.com"}, enter},
		{{Type: "keypress", Keys: []string{"cmd", "tab"}}, typing},
	} {
		if _, err := display.PrepareInput(batch); err == nil {
			t.Fatalf("accepted unsafe system shortcut %#v", batch)
		}
	}
	if _, err := (&macSurface{}).PrepareInput(launch); err == nil {
		t.Fatal("window share accepted a launch")
	}
	actions, err := display.PrepareInput(launch)
	if err != nil || len(actions) != 2 || actions[0].Type != "open_app" || actions[0].Text != "/System/Applications/TextEdit.app" || actions[1].Type != "wait" {
		t.Fatalf("resolved actions: %+v %v", actions, err)
	}
	if _, err := display.InputTarget(computer.View{Target: "Display"}, actions); err != nil || display.recipient.ID != 0 {
		t.Fatal("routed Spotlight shortcut to an existing window")
	}
	if err := display.openApplication(t.Context(), "/Applications/Other.app"); err == nil {
		t.Fatal("allowed a replacement target")
	}
}
