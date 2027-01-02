package browser

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/fetch"
)

// Controller binds a browser tab to the owning agent's review policy.
type Controller interface {
	Tool(*tool.Elicitation) tool.Tool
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
