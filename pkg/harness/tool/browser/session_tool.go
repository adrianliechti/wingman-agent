//go:build !js

package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/fetch"
)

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
