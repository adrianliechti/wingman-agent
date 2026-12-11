package agent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// withEditCheck lets one edit call remove files and then run a check, which goes through exec so its hooks, approval and sandbox apply.
func withEditCheck(tools []tool.Tool) []tool.Tool {
	index := slices.IndexFunc(tools, func(t tool.Tool) bool { return t.Name == "edit" })
	if index < 0 || !slices.ContainsFunc(tools, func(t tool.Tool) bool { return t.Name == "exec" }) {
		return tools
	}
	edit := tools[index]
	apply := edit.Execute

	params := maps.Clone(edit.Parameters)
	props := maps.Clone(params["properties"].(map[string]any))
	edits := maps.Clone(props["edits"].(map[string]any))
	items := maps.Clone(edits["items"].(map[string]any))
	itemProps := maps.Clone(items["properties"].(map[string]any))
	itemProps["delete"] = map[string]any{"type": "boolean", "description": "Remove the file instead of editing it; pass two empty strings."}
	items["properties"] = itemProps
	edits["items"] = items
	props["edits"] = edits
	props["check"] = map[string]any{"type": "string", "description": "Shell command that checks the result, such as the formatter followed by the tests. It runs once after every edit has applied, and its output and exit status come back with the edit result. Omit it while more edits are still to come."}
	params["properties"] = props
	edit.Parameters = params
	edit.Description = strings.Replace(edit.Description, "Use the delete tool to remove files.", "Remove a file in the same call with `delete`.", 1) +
		"\nPass `check` to run the formatter and the tests in this call instead of a separate `exec` call."

	edit.CallsTools = true
	edit.Execute = func(ctx context.Context, args map[string]any) (tool.Result, error) {
		check, isText := args["check"].(string)
		if value, passed := args["check"]; passed && value != nil && !isText {
			return tool.Result{}, errors.New("check must be a string (no files changed)")
		}
		check = strings.TrimSpace(check)
		toolbox := tool.ToolboxFromContext(ctx)
		if check != "" && toolbox == nil {
			return tool.Result{}, errors.New("check cannot run here; send the edits without it and run the command with exec (no files changed)")
		}
		rest := maps.Clone(args)
		delete(rest, "check")
		result, err := apply(ctx, rest)
		if err != nil || result.IsError || check == "" {
			return result, err
		}
		// The edits stay applied whatever the command reports, so its failure is not the edit's.
		checked := toolbox.Call(ctx, "exec", map[string]any{"command": check, "validation": true})
		result.Content = result.Content.Clone()
		result.Content.AppendText("\n\nCheck `" + check + "`:\n" + checked.Content.Text())
		return result, nil
	}
	tools = slices.Clone(tools)
	tools[index] = edit
	return tools
}

// editChecks reports whether the edit tool on offer takes a check command.
func editChecks(tools []tool.Tool) bool {
	index := slices.IndexFunc(tools, func(t tool.Tool) bool { return t.Name == "edit" })
	if index < 0 {
		return false
	}
	properties, _ := tools[index].Parameters["properties"].(map[string]any)
	return properties["check"] != nil
}
