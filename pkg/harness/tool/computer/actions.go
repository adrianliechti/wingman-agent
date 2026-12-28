// Package computer runs the Responses computer actions on a surface shared
// by the user. Coordinates always refer to the last returned screenshot.
package computer

import (
	"errors"
	"fmt"
	"image"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

const maxActions = 16

// The function form uses the same action objects on endpoints that don't
// implement the native Responses computer declaration.
func parameters(viewOnly bool) map[string]any {
	type schema = map[string]any
	number := schema{"type": "integer"}
	point := schema{"type": "object", "additionalProperties": false,
		"required": []string{"x", "y"}, "properties": schema{"x": number, "y": number}}
	properties := schema{
		"type": schema{"type": "string", "enum": []string{"screenshot", "click", "double_click", "move", "drag", "scroll", "keypress", "type", "wait"}},
		"x":    number, "y": number, "scroll_x": number, "scroll_y": number,
		"button": schema{"type": "string", "enum": []string{"left", "right", "wheel", "back", "forward"}, "description": "Required for click."},
		"keys":   schema{"type": "array", "items": schema{"type": "string"}, "description": "Modifiers and key for keypress, e.g. [CTRL, A]. Only modifiers for pointer actions."},
		"text":   schema{"type": "string", "description": "Text to insert for type."},
		"path":   schema{"type": "array", "items": point, "minItems": 2, "maxItems": 256},
	}
	if viewOnly {
		properties = schema{"type": schema{"type": "string", "enum": []string{"screenshot", "wait"}}}
	}
	return schema{"type": "object", "additionalProperties": false, "required": []string{"actions"},
		"properties": schema{"actions": schema{"type": "array", "minItems": 1, "maxItems": maxActions,
			"items": schema{"type": "object", "additionalProperties": false, "required": []string{"type"}, "properties": properties},
		}}}
}

type Action struct {
	Type   string
	Point  image.Point
	Path   []image.Point
	Scroll image.Point
	Button string
	Keys   []string
	Text   string
}

// steps describes actions for the user. Typed text is counted, not shown.
func steps(actions []Action, size image.Point) []Step {
	out := make([]Step, len(actions))
	for i, a := range actions {
		step := Step{Type: a.Type, Label: a.label(), Keys: a.Keys}
		points := a.Path
		switch a.Type {
		case "click", "double_click", "move", "scroll":
			points = []image.Point{a.Point}
		}
		for _, p := range points {
			step.Points = append(step.Points, [2]float64{float64(p.X) / float64(size.X), float64(p.Y) / float64(size.Y)})
		}
		out[i] = step
	}
	return out
}

func (a Action) label() string {
	switch a.Type {
	case "open_app": // Locally resolved. Never accepted by parseAction.
		return "Open " + strings.TrimSuffix(path.Base(a.Text), ".app")
	case "click":
		return map[string]string{"left": "Click", "right": "Right-click", "wheel": "Middle-click", "back": "Click back", "forward": "Click forward"}[a.Button]
	case "double_click":
		return "Double-click"
	case "move":
		return "Move pointer"
	case "drag":
		return "Drag"
	case "scroll":
		switch x, y := a.Scroll.X, a.Scroll.Y; {
		case max(x, -x) > max(y, -y) && x > 0:
			return "Scroll right"
		case max(x, -x) > max(y, -y):
			return "Scroll left"
		case y < 0:
			return "Scroll up"
		default:
			return "Scroll down"
		}
	case "type":
		if n := utf8.RuneCountInString(a.Text); n != 1 {
			return fmt.Sprintf("Type %d characters", n)
		}
		return "Type 1 character"
	case "keypress":
		return "Press"
	case "wait":
		return "Wait"
	default:
		return "Take screenshot"
	}
}

var actionFields = map[string][]string{
	"screenshot": {}, "wait": {},
	"type": {"text"}, "keypress": {"keys"},
	"click": {"x", "y", "button", "keys"}, "double_click": {"x", "y", "keys"},
	"move": {"x", "y", "keys"}, "drag": {"path", "keys"},
	"scroll": {"x", "y", "scroll_x", "scroll_y", "keys"},
}

// Decode the entire batch before review or input. A missing coordinate must
// never silently turn into a click at the origin.
func parse(args map[string]any, size image.Point) ([]Action, error) {
	values, ok := args["actions"].([]any)
	if !ok || len(values) == 0 || len(values) > maxActions {
		return nil, fmt.Errorf("expected 1–%d computer actions", maxActions)
	}
	if checks := args["pending_safety_checks"]; checks != nil {
		if list, ok := checks.([]any); !ok || len(list) > 0 {
			return nil, errors.New("pending computer safety check, stop and ask the user to take over")
		}
	}
	var actions []Action
	for i, value := range values {
		obj, _ := value.(map[string]any)
		a, err := parseAction(obj, size)
		if err != nil {
			return nil, fmt.Errorf("computer action %d: %w", i+1, err)
		}
		actions = append(actions, a)
	}
	return actions, nil
}

func parseAction(obj map[string]any, size image.Point) (Action, error) {
	var a Action
	a.Type, _ = obj["type"].(string)
	fields, known := actionFields[a.Type]
	if !known {
		return a, fmt.Errorf("unsupported computer action %q", a.Type)
	}
	for k := range obj {
		if k != "type" && !slices.Contains(fields, k) {
			return a, fmt.Errorf("unexpected field %q for %s", k, a.Type)
		}
	}
	point := func(obj map[string]any) (image.Point, error) {
		if size.X <= 0 || size.Y <= 0 {
			return image.Point{}, errors.New("take a fresh screenshot before interacting with this target")
		}
		x, hasX := tool.IntArg(obj, "x")
		y, hasY := tool.IntArg(obj, "y")
		if !hasX || !hasY || x < 0 || y < 0 || x >= size.X || y >= size.Y {
			return image.Point{}, fmt.Errorf("expected integer x and y inside the %d × %d screenshot", size.X, size.Y)
		}
		return image.Pt(x, y), nil
	}
	var err error
	switch a.Type {
	case "screenshot", "wait":
	case "click", "double_click", "move", "scroll":
		if a.Point, err = point(obj); err != nil {
			return a, err
		}
		if a.Type == "click" {
			a.Button, _ = obj["button"].(string)
			switch a.Button {
			case "left", "right", "wheel", "back", "forward":
			default:
				return a, errors.New("invalid click button")
			}
		}
		if a.Type == "scroll" {
			x, okX := tool.IntArg(obj, "scroll_x")
			y, okY := tool.IntArg(obj, "scroll_y")
			if !okX || !okY || x < -10000 || x > 10000 || y < -10000 || y > 10000 {
				return a, errors.New("expected integer scroll_x and scroll_y between -10000 and 10000")
			}
			a.Scroll = image.Pt(x, y)
		}
	case "drag":
		path, _ := obj["path"].([]any)
		if len(path) < 2 || len(path) > 256 {
			return a, errors.New("drag requires a path of 2–256 points")
		}
		for _, entry := range path {
			obj, _ := entry.(map[string]any)
			if len(obj) != 2 {
				return a, errors.New("expected x and y for each drag point")
			}
			p, err := point(obj)
			if err != nil {
				return a, err
			}
			a.Path = append(a.Path, p)
		}
		a.Point = a.Path[0]
	case "type":
		a.Text, _ = obj["text"].(string)
		if a.Text == "" || len(a.Text) > 4096 || strings.ContainsRune(a.Text, 0) {
			return a, errors.New("type requires 1–4096 bytes of text")
		}
	}
	keys, ok := obj["keys"].([]any)
	if (!ok && obj["keys"] != nil) || len(keys) > 5 || (a.Type == "keypress" && len(keys) == 0) {
		return a, errors.New("invalid keys")
	}
	for i, raw := range keys {
		key, _ := raw.(string)
		key = strings.ToLower(key)
		if a.Type == "keypress" && i == len(keys)-1 {
			switch key {
			case "enter", "tab", "space", "escape", "backspace", "delete", "home", "end", "pageup", "pagedown",
				"left", "right", "up", "down", "arrowleft", "arrowright", "arrowup", "arrowdown":
				key = strings.TrimPrefix(key, "arrow")
			case "esc":
				key = "escape"
			case "return":
				key = "enter"
			default:
				if len(key) != 1 || !(key >= "a" && key <= "z" || key >= "0" && key <= "9") {
					return a, fmt.Errorf("unsupported key %q", key)
				}
			}
		} else {
			switch key {
			case "ctrl", "control":
				key = "ctrl"
			case "alt", "option":
				key = "alt"
			case "meta", "command", "cmd":
				key = "cmd"
			case "shift":
			default:
				return a, fmt.Errorf("unsupported modifier %q", key)
			}
		}
		a.Keys = append(a.Keys, key)
	}
	return a, nil
}
