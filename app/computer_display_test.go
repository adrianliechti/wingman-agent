package main

import (
	"image"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

func TestFloatingWindowsDoNotTakeKeys(t *testing.T) {
	view := computer.View{Size: image.Pt(800, 600)}
	windows := []desktopTarget{
		{ID: 1, PID: 1, Floating: true, Bounds: image.Rect(0, 560, 800, 600)},
		{ID: 2, PID: 2, Active: true, Bounds: image.Rect(0, 0, 800, 560)},
	}
	typing := computer.Action{Type: "type", Text: "a"}
	if got, err := displayRecipient(windows, view, typing); err != nil || got.ID != 2 {
		t.Fatalf("got %+v: %v", got, err)
	}
	click := computer.Action{Type: "click", Point: image.Pt(10, 580)}
	if got, err := displayRecipient(windows, view, click); err != nil || got.ID != 1 {
		t.Fatalf("got %+v: %v", got, err)
	}
	windows[1].Active = false
	if _, err := displayRecipient(windows, view, typing); err == nil {
		t.Fatal("typed into an inactive window")
	}
}
