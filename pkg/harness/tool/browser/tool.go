package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/fetch"
)

// Controller binds a browser tab to the owning agent's review policy.
type Controller interface {
	Tool(*tool.Elicitation) tool.Tool
}

func (s *Session) Tool(elicit *tool.Elicitation) tool.Tool {
	return Tool(func(ctx context.Context, args map[string]any) (tool.Result, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(s.ctx, cancel)
		defer stop()
		var result tool.Result
		err := s.Use(ctx, func(a *agent.Session) error {
			var err error
			result, err = s.execute(ctx, a, elicit, args)
			return err
		})
		return result, err
	})
}

// Tool keeps the schema and effects identical for local and desktop tabs.
func Tool(execute func(context.Context, map[string]any) (tool.Result, error)) tool.Tool {
	properties := map[string]any{
		"action":    map[string]any{"type": "string", "enum": []string{"state", "read", "navigate", "click", "type", "select", "press", "scroll", "back", "forward", "screenshot"}},
		"url":       map[string]any{"type": "string", "description": "Known absolute HTTP(S) URL for navigate."},
		"id":        map[string]any{"type": "integer", "minimum": 1, "description": "Element for click, type or select. Optional for scroll."},
		"text":      map[string]any{"type": "string", "description": "Replacement text, selected option or key to press."},
		"submit":    map[string]any{"type": "boolean", "description": "Press Enter after typing."},
		"direction": map[string]any{"type": "string", "enum": []string{"up", "down"}, "description": "Scroll one page. Defaults to down."},
	}
	maps.Copy(properties, fetch.ReadParameters())
	return tool.Tool{
		Name:        "browser",
		Description: "Read the current tab as Markdown with links without navigating. Use find, offset and limit for excerpts. State gives element IDs, refreshed after interactions. Use screenshot for visual checks.",
		Parameters: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"action"},
			"properties": properties,
		},
		Effect: func(args map[string]any) tool.Effect {
			switch args["action"] {
			case nil:
				return tool.EffectDynamic
			case "state", "read", "screenshot":
				return tool.EffectReadOnly
			default:
				return tool.EffectMutates
			}
		},
		Execute: execute,
	}
}

// ViewOnly leaves a browser tool only what reads the tab. Opening a page can
// already change something on a site, so navigation is refused as well.
func ViewOnly(control tool.Tool) tool.Tool {
	actions := []string{"state", "read", "scroll", "screenshot"}
	parameters := maps.Clone(control.Parameters)
	properties := maps.Clone(parameters["properties"].(map[string]any))
	for _, name := range []string{"url", "text", "submit"} {
		delete(properties, name)
	}
	properties["action"] = map[string]any{"type": "string", "enum": actions}
	properties["id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Element to scroll."}
	parameters["properties"] = properties
	control.Parameters = parameters
	control.Description += " This tab is view only: ask the user to open pages, click and type."
	execute := control.Execute
	control.Execute = func(ctx context.Context, args map[string]any) (tool.Result, error) {
		if action, _ := args["action"].(string); !slices.Contains(actions, action) {
			return tool.Result{}, fmt.Errorf("browser %s is turned off, only %s are allowed. Ask the user to do it", action, strings.Join(actions, ", "))
		}
		return execute(ctx, args)
	}
	return control
}

func (s *Session) execute(ctx context.Context, a *agent.Session, elicit *tool.Elicitation, args map[string]any) (tool.Result, error) {
	action, _ := args["action"].(string)
	text, hasText := args["text"].(string)
	id, hasID, err := tool.PositiveIntArg(args, "id")
	if err != nil {
		return tool.Result{}, err
	}
	if (action == "click" || action == "type" || action == "select") && !hasID {
		return tool.Result{}, errors.New("id is required")
	}
	if (action == "type" || action == "select" || action == "press") && !hasText {
		return tool.Result{}, errors.New("text is required")
	}

	var outcome agent.Result
	switch action {
	case "state":
	case "read":
		if args["url"] != nil {
			return tool.Result{}, errors.New("read uses the current tab; use navigate to open a URL first")
		}
		return fetch.ReadPage(ctx, a.Active().Page, args)
	case "screenshot":
		data, _, err := a.Screenshot(ctx, agent.ScreenshotOptions{})
		if err != nil {
			return tool.Result{}, err
		}
		return tool.ReadImage(ctx, bytes.NewReader(data))
	case "navigate":
		raw, _ := args["url"].(string)
		u, key, err := parseURL(raw)
		if err != nil {
			return tool.Result{}, err
		}
		if !s.approved(key) {
			if err := approve(ctx, elicit, "Allow opening "+key+" in the browser until this tab closes? Its pages can use and lead to other sites, including local ones.\n"+u.String(), map[string]any{"type": "browser", "action": action, "url": u.String(), "origin": key, "scope": "all requests to this origin and its canonical HTTPS or www redirects until the tab closes; its pages can load from, send to and lead to any host, including local ones"}); err != nil {
				return tool.Result{}, err
			}
			s.allow(key)
		}
		outcome, err = a.Navigate(ctx, u.String(), false)
		if err != nil {
			return tool.Result{}, err
		}
	case "scroll":
		outcome, err = a.Scroll(ctx, id, args["direction"] != "up", 1)
	case "back":
		outcome, err = a.Back(ctx)
	case "forward":
		outcome, err = a.Forward(ctx)
	case "click", "type", "select", "press":
		page := a.Active().Page
		location := page.URL()
		if err := approve(ctx, elicit, fmt.Sprintf("Allow browser %s on %s?", action, location), map[string]any{"type": "browser", "action": action, "url": location, "input": args}); err != nil {
			return tool.Result{}, err
		}
		if page != a.Active().Page || page.URL() != location {
			return tool.Result{}, errors.New("the page changed during review; request state again")
		}
		switch action {
		case "click":
			outcome, err = a.Click(ctx, id)
		case "type":
			outcome, err = a.Type(ctx, id, text, args["submit"] == true)
		case "select":
			outcome, err = a.Select(ctx, id, text)
		case "press":
			outcome, err = a.Press(ctx, text)
		}
	default:
		return tool.Result{}, fmt.Errorf("unknown browser action %q", action)
	}
	if err != nil {
		return tool.Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return tool.Result{}, err
	}
	state, err := a.State(ctx, agent.StateOptions{})
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Text(strings.TrimSpace(outcome.String() + "\n" + state)), nil
}

func approve(ctx context.Context, e *tool.Elicitation, message string, action map[string]any) error {
	if e == nil {
		return errors.New("browser control unavailable")
	}
	verdict, err := e.Approve(ctx, tool.Approval{Message: message, Action: action})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return verdict.Err("browser action declined")
}
