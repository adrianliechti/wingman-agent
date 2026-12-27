package main

import (
	"context"
	"errors"
	"image"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

// desktopTarget is a display or a window. Lists hold windows front to back.
type desktopTarget struct {
	ID       uint64
	PID      int32
	Label    string
	App      string
	Bounds   image.Rectangle
	Display  bool
	Blocked  bool
	Own      bool
	Active   bool
	Floating bool // in front without being active: the Windows taskbar, suggestions under a text field
}

// Windows animate while they open and close. A click aimed at a frame from
// the middle of that would be refused, so wait for them to stop moving.
func settledTargets(ctx context.Context, list func() ([]desktopTarget, error)) ([]desktopTarget, error) {
	windows, err := list()
	for range 12 {
		if err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(80 * time.Millisecond):
		}
		previous := windows
		windows, err = list()
		if slices.EqualFunc(previous, windows, func(a, b desktopTarget) bool { return a.ID == b.ID && a.Bounds == b.Bounds }) {
			break
		}
	}
	return windows, err
}

// A display allows switching apps between screenshots. Resolve clicks in
// front-to-back order and bind the entire approved batch to one app window.
// Never send keystrokes to an app behind the target.
func displayRecipient(windows []desktopTarget, view computer.View, a computer.Action) (desktopTarget, error) {
	display := image.Rectangle{Min: view.Origin, Max: view.Origin.Add(view.Size)}
	for _, window := range windows {
		if window.Display || !window.Bounds.Overlaps(display) {
			continue
		}
		if a.Type == "type" || a.Type == "keypress" {
			if window.Floating && !window.Active {
				continue
			}
			// Never guess a keyboard recipient behind Wingman or on another
			// display. The caller can click a visible field to establish focus.
			if !window.Active || window.Own {
				return desktopTarget{}, errors.New("click a visible window on this display before typing, or share that window directly")
			}
		} else if !a.Point.Add(view.Origin).In(window.Bounds) {
			continue
		}
		if window.Blocked || window.PID <= 0 {
			break
		}
		return window, nil
	}
	return desktopTarget{}, errors.New("select a visible application window on the shared display")
}

func batchRecipient(windows []desktopTarget, view computer.View, actions []computer.Action) (desktopTarget, error) {
	var dest desktopTarget
	for _, a := range actions {
		switch a.Type {
		case "screenshot", "wait":
			continue
		case "type", "keypress":
			if dest.ID != 0 {
				continue // the preceding action will have focused dest
			}
		}
		window, err := displayRecipient(windows, view, a)
		if err != nil {
			return desktopTarget{}, err
		}
		if dest.ID != 0 && dest.ID != window.ID {
			return desktopTarget{}, errors.New("use one application window per computer call")
		}
		dest = window
		for _, point := range a.Path {
			a.Point = point
			if hit, err := displayRecipient(windows, view, a); err != nil || hit.ID != dest.ID {
				return desktopTarget{}, errors.New("keep the drag inside one visible window")
			}
		}
	}
	return dest, nil
}

// launchName reads the only batch that may open an app: the system's search
// shortcut, a plain app name and ENTER.
func launchName(actions []computer.Action, shortcut ...string) (string, error) {
	var input []computer.Action
	for _, a := range actions {
		if a.Type != "screenshot" && a.Type != "wait" {
			input = append(input, a)
		}
	}
	if len(input) != 3 || !slices.Equal(input[0].Keys, shortcut) ||
		input[1].Type != "type" || !slices.Equal(input[2].Keys, []string{"enter"}) {
		return "", errors.New("to open an app, take a fresh screenshot, then send only " + strings.ToUpper(strings.Join(shortcut, "+")) + ", type the exact app name and press ENTER in one batch")
	}
	name := input[1].Text
	if len(name) > 255 || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "/:\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", errors.New("expected the name of an installed application")
	}
	return name, nil
}
