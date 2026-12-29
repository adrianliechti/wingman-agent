package tool

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Presentation is the display-ready form of a tool call. Tool producers use
// Present before handing a call to a UI so renderers do not need to infer tool
// semantics from implementation names and raw JSON.
type Presentation struct {
	Title     string
	Kind      string
	Args      string
	Hint      string
	Locations []Location
}

// Location is a file a tool call touches, optionally at a line.
type Location struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

type presentationSpec struct {
	names       []string
	title       string
	kind        string
	omit        []string
	primary     []string
	listPrimary string
	path        []string
	line        string
	derivedHint string
}

var presentationSpecs = indexPresentationSpecs([]presentationSpec{
	{
		names: []string{"read", "Read file"},
		title: "Read file", kind: "read",
		omit: []string{"file_path", "path", "offset"},
		path: []string{"file_path", "path"}, line: "offset",
	},
	{
		names: []string{"write", "Write file"},
		title: "Write file", kind: "edit",
		omit: []string{"file_path", "path", "content"},
		path: []string{"file_path", "path"},
	},
	{
		names: []string{"edit", "Edit file"},
		title: "Edit file", kind: "edit",
		omit: []string{
			"file_path", "path", "old_string", "new_string", "oldText", "newText",
			"replace_all", "replaceAll", "edits",
		},
		path: []string{"file_path", "path"}, derivedHint: "edit",
	},
	{
		names: []string{"delete", "Delete files"},
		title: "Delete files", kind: "delete",
		listPrimary: "file_paths",
	},
	{
		names: []string{"grep", "Search files"},
		title: "Search files", kind: "search", omit: []string{"path"},
		primary: []string{"query", "pattern"}, path: []string{"path"},
	},
	{
		names: []string{"glob", "Find files"},
		title: "Find files", kind: "search", omit: []string{"path"},
		primary: []string{"pattern", "query"}, path: []string{"path"},
	},
	{
		names: []string{"lsp", "Inspect code"},
		title: "Inspect code", kind: "read", omit: []string{"file_path", "line"},
		primary: []string{"query", "symbol", "operation"},
		path:    []string{"file_path"}, line: "line",
	},
	{
		names: []string{"view_image", "View image"},
		title: "View image", kind: "read", omit: []string{"file_path", "path"},
		path: []string{"file_path", "path"},
	},
	{
		names: []string{"exec", "shell", "exec_command", "Run command"},
		title: "Run command", kind: "execute", primary: []string{"command", "cmd"},
	},
	{
		names: []string{"code", "Run script"},
		title: "Run script", kind: "execute", primary: []string{"code"},
	},
	{
		names: []string{"exec_session", "Continue command"},
		title: "Continue command", kind: "execute",
		omit: []string{"session_id", "input"}, derivedHint: "extract",
	},
	{
		names: []string{"browser", "Browser"},
		title: "Browser", kind: "browser", primary: []string{"action"}, omit: []string{"text"},
	},
	{
		names: []string{"computer", "Computer Use"},
		title: "Computer Use", kind: "computer",
		derivedHint: "computer",
	},
	{
		names: []string{"fetch", "Open page"},
		title: "Open page", kind: "fetch", primary: []string{"url"},
	},
	{
		names: []string{"search_web", "web_search", "Web search"},
		title: "Web search", kind: "fetch", primary: []string{"query", "pattern"},
		listPrimary: "queries",
	},
	{
		names: []string{"Find in page"}, title: "Find in page",
		primary: []string{"pattern"},
	},
	{
		names: []string{"agent", "spawn_agent", "Delegate task"},
		title: "Delegate task", primary: []string{"description", "prompt"},
	},
	{
		names: []string{"followup_task", "Follow up with agent"},
		title: "Follow up with agent", primary: []string{"message"},
	},
	{
		names: []string{"send_message", "Message agent"},
		title: "Message agent", primary: []string{"message"},
	},
	{
		names: []string{"agent_output", "task_output", "Read agent output"},
		title: "Read agent output", omit: []string{"id"}, derivedHint: "extract",
	},
	{
		names: []string{"agent_send", "task_send"},
		title: "Follow up with agent", omit: []string{"id", "message"}, derivedHint: "extract",
	},
	{
		names: []string{"agent_message"},
		title: "Message agent", omit: []string{"to", "message"}, derivedHint: "extract",
	},
	{names: []string{"chat_list"}, title: "Search chats", primary: []string{"query"}},
	{names: []string{"chat_read"}, title: "Read chat", primary: []string{"id"}},
	{
		names: []string{"agent_apply"},
		title: "Apply agent changes", omit: []string{"id"}, derivedHint: "extract",
	},
	{
		names: []string{"agent_stop", "task_stop", "Stop agent"},
		title: "Stop agent", omit: []string{"id"}, derivedHint: "extract",
	},
	{names: []string{"wait_agent", "Wait for agents"}, title: "Wait for agents"},
	{names: []string{"list_agents", "List agents"}, title: "List agents"},
	{
		names: []string{"interrupt_agent", "Interrupt agent"},
		title: "Interrupt agent", primary: []string{"target"},
	},
	{
		names: []string{"elicit", "ask", "request_user_input", "Request input"},
		title: "Request input", derivedHint: "elicit",
	},
	{
		names: []string{"create_goal", "Create goal"},
		title: "Create goal", primary: []string{"objective"},
	},
	{
		names: []string{"update_goal", "Update goal"},
		title: "Update goal", primary: []string{"status"},
	},
	{names: []string{"get_goal", "Read goal"}, title: "Read goal"},
	{
		names: []string{"image_gen__imagegen", "Generate image"},
		title: "Generate image", primary: []string{"prompt"},
	},
	{
		names: []string{"Load skill"}, title: "Load skill",
		primary: []string{"skill", "name"},
	},
	{
		names: []string{"schedule", "Scheduled tasks"},
		title: "Scheduled tasks", primary: []string{"prompt", "id", "action"},
	},
	{
		names: []string{"schedule_task", "Schedule task"},
		title: "Schedule task", primary: []string{"name", "prompt"},
	},
	{names: []string{"list_tasks", "List scheduled tasks"}, title: "List scheduled tasks"},
	{
		names: []string{"pause_task", "Pause scheduled task"},
		title: "Pause scheduled task", primary: []string{"id"},
	},
	{
		names: []string{"resume_task", "Resume scheduled task"},
		title: "Resume scheduled task", primary: []string{"id"},
	},
	{
		names: []string{"remove_task", "Remove scheduled task"},
		title: "Remove scheduled task", primary: []string{"id"},
	},
	{
		names: []string{"report", "Report result"},
		title: "Report result", omit: []string{"result"},
	},
})

func indexPresentationSpecs(specs []presentationSpec) map[string]presentationSpec {
	index := make(map[string]presentationSpec)
	for _, spec := range specs {
		for _, name := range spec.names {
			index[name] = spec
		}
	}
	return index
}

var defaultPrimaryArgs = []string{
	"description", "query", "pattern", "command", "prompt", "question", "url", "name",
}

// Present turns execution-oriented tool data into a compact presentation.
// hasLocation means the producer already supplied a richer location and only
// needs path arguments removed from the visible input.
func Present(name, kind, argsJSON string, hasLocation bool) Presentation {
	spec := presentationSpecs[name]
	title := spec.title
	if title == "" {
		title = name
	}
	if kind == "" {
		kind = spec.kind
	}
	p := Presentation{Title: title, Kind: kind, Args: argsJSON}
	if spec.derivedHint == "computer" {
		// Typed text belongs in the approval prompt. Never show raw input in a
		// tool preview, even while the streamed argument JSON is incomplete.
		p.Args = ""
		var call struct{ Actions []struct{ Type string } }
		if json.Unmarshal([]byte(argsJSON), &call) == nil {
			var labels []string
			for _, a := range call.Actions {
				labels = append(labels, strings.ReplaceAll(a.Type, "_", " "))
			}
			p.Hint = strings.Join(labels, ", ")
		}
		return p
	}

	var args map[string]any
	if strings.TrimSpace(argsJSON) == "" {
		args = map[string]any{}
	} else if json.Unmarshal([]byte(argsJSON), &args) != nil {
		p.Hint = ExtractHint(argsJSON, name)
		return p
	}
	// Both the built-in task continuation and external follow-up tools use
	// this display title. Restored built-in calls retain their task id.
	if name == "Follow up with agent" && args["id"] != nil {
		spec = presentationSpecs["agent_send"]
	}

	if !hasLocation {
		path, line := presentationLocation(spec, args)
		if name == "glob" || name == "Find files" {
			if pattern, ok := args["pattern"].(string); ok && filepath.IsAbs(pattern) {
				dir, _ := doublestar.SplitPattern(filepath.ToSlash(pattern))
				path = filepath.FromSlash(dir)
			}
		}
		if path != "" {
			p.Locations = []Location{{Path: path, Line: line}}
		} else if name == "edit" || name == "Edit file" {
			for _, path := range batchEditPaths(args) {
				p.Locations = append(p.Locations, Location{Path: path})
			}
		} else if name == "delete" || name == "Delete files" {
			for _, path := range deletePaths(args) {
				p.Locations = append(p.Locations, Location{Path: path})
			}
		}
		hasLocation = len(p.Locations) > 0
	}
	omit := spec.omit
	if hasLocation && len(omit) == 0 {
		omit = []string{"file_path", "path", "file"}
	}
	for _, key := range omit {
		delete(args, key)
	}

	primary := spec.primary
	if len(primary) == 0 {
		primary = defaultPrimaryArgs
	}
	for _, key := range primary {
		if value := presentationHintValue(args[key]); value != "" {
			p.Hint = value
			delete(args, key)
			break
		}
	}
	if p.Hint == "" && spec.listPrimary != "" {
		if value := presentationHintValue(args[spec.listPrimary]); value != "" {
			p.Hint = value
			delete(args, spec.listPrimary)
		}
	}
	if p.Hint == "" {
		switch spec.derivedHint {
		case "elicit":
			p.Hint = ElicitHint(args)
		case "extract":
			p.Hint = ExtractHint(argsJSON, name)
		case "edit":
			p.Hint = batchEditHint(argsJSON)
		}
	}

	if len(args) == 0 {
		p.Args = ""
	} else if raw, err := json.Marshal(args); err == nil {
		p.Args = string(raw)
	}
	return p
}

// batchEditPaths returns each distinct file a batch edit touches, in order.
func batchEditPaths(args map[string]any) []string {
	edits, _ := args["edits"].([]any)
	var paths []string
	for _, value := range edits {
		entry, _ := value.(map[string]any)
		if path, _ := entry["file_path"].(string); path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
		if moveTo, _ := entry["move_to"].(string); moveTo != "" && !slices.Contains(paths, moveTo) {
			paths = append(paths, moveTo)
		}
	}
	return paths
}

// deletePaths returns each distinct file a delete call names, in order.
func deletePaths(args map[string]any) []string {
	values, _ := args["file_paths"].([]any)
	var paths []string
	for _, value := range values {
		if path, _ := value.(string); path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

func batchEditHint(argsJSON string) string {
	args, ok := parseArgs(argsJSON)
	if !ok {
		return ""
	}
	edits, ok := args["edits"].([]any)
	if !ok || len(edits) == 0 {
		return ""
	}
	files := batchEditPaths(args)
	label := "edit"
	if len(edits) != 1 {
		label = "edits"
	}
	if len(files) == 0 {
		return fmt.Sprintf("%d %s", len(edits), label)
	}
	fileLabel := "file"
	if len(files) != 1 {
		fileLabel = "files"
	}
	return fmt.Sprintf("%d %s · %d %s", len(edits), label, len(files), fileLabel)
}

func presentationHintValue(value any) string {
	if text, ok := value.(string); ok {
		return strings.Join(strings.Fields(text), " ")
	}
	values, ok := value.([]any)
	if !ok {
		return ""
	}
	var labels []string
	for _, value := range values {
		text, _ := value.(string)
		if text = strings.Join(strings.Fields(text), " "); text != "" {
			labels = append(labels, text)
		}
	}
	if len(labels) > 2 {
		return strings.Join(labels[:2], " · ") + " +" + strconv.Itoa(len(labels)-2)
	}
	return strings.Join(labels, " · ")
}

func presentationLocation(spec presentationSpec, args map[string]any) (string, int) {
	var path string
	for _, key := range spec.path {
		path, _ = args[key].(string)
		if path != "" {
			break
		}
	}
	if strings.TrimSpace(path) == "" {
		return "", 0
	}
	line, _ := IntArg(args, spec.line)
	return path, line
}
