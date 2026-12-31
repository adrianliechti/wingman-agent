package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/code/prompt"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestSessionContextDescribesConfiguredAccess(t *testing.T) {
	t.Setenv("WINGMAN_SANDBOX_ACTIVE", "")
	for _, tc := range []struct {
		name    string
		options Options
	}{
		{name: "sandboxed"},
		{name: "network enabled", options: Options{SandboxNetwork: true}},
		{name: "unsandboxed", options: Options{DisableSandbox: true}},
		{name: "shell disabled", options: Options{DisableShell: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.options.DisableSandbox && !tc.options.DisableShell {
				needSandbox(t)
			}
			a := New(newOptionsTestWorkspace(t), Config{Options: tc.options}, nil)
			t.Cleanup(func() { _ = a.Close() })
			id, err := a.NewSession(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s := a.session(id)
			check := func(got string, hasExec, hasEdit bool) {
				t.Helper()
				if !strings.Contains(got, "File tools read and search ordinary local files") || strings.Contains(got, "File-tool readable roots:") {
					t.Error("session context omits the read scope of the file tools")
				}
				for _, path := range []string{a.workspace.RootPath, s.resources.tempDir} {
					if strings.Contains(got, "`"+path+"`") != hasEdit {
						t.Errorf("writable path %q does not follow available tools", path)
					}
				}
				if strings.Contains(got, "- Shell sandbox:") != hasExec {
					t.Error("shell context does not follow available tools")
				}
				if strings.Contains(got, "File-tool writable roots:") != hasEdit {
					t.Error("file write context does not follow available tools")
				}
				if hasExec {
					if tc.options.DisableSandbox {
						if !strings.Contains(got, "disabled by host configuration") || strings.Contains(got, "Shell writable roots:") {
							t.Error("unsandboxed context describes a restricted shell")
						}
					} else {
						if !strings.Contains(got, "TMPDIR = TEMP = TMP = `"+s.resources.tempDir+"`") {
							t.Error("context omits actual private temporary directory")
						}
						if strings.Contains(got, "Shell IP network: enabled") != tc.options.SandboxNetwork {
							t.Error("context network access does not match execution options")
						}
					}
				}
			}
			check(s.contextInstructions(), !tc.options.DisableShell, true)
			check(s.subagentContext(s.harness.AvailableTools()), !tc.options.DisableShell, true)
			check(s.subagentContext([]tool.Tool{{Name: "read"}}), false, false)
			if !tc.options.DisableShell && !tc.options.DisableSandbox {
				// Verification agents can run commands without receiving the edit tool.
				got := s.subagentContext([]tool.Tool{{Name: "exec"}})
				if !strings.Contains(got, "Shell writable roots: `") || strings.Contains(got, "File-tool writable roots:") {
					t.Errorf("shell-only agent needs explicit writable roots: %s", got)
				}
			}
		})
	}
}

// File tools read like the shell, any path; they write only to the workspace, memory, and the session's temp.
func TestSessionFileToolsReadAnyPathAndWriteOnlyToTheirRoots(t *testing.T) {
	a := New(newOptionsTestWorkspace(t), Config{Options: Options{DisableShell: true}}, nil)
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := a.session(id)
	call := func(name string, args map[string]any) (string, error) {
		t.Helper()
		for _, candidate := range s.harness.AvailableTools() {
			if candidate.Name == name {
				result, err := candidate.Execute(t.Context(), args)
				return result.Content.Text(), err
			}
		}
		t.Fatalf("session has no %s tool", name)
		return "", nil
	}

	sibling := t.TempDir()
	notes := filepath.Join(sibling, "notes.md")
	if err := os.WriteFile(notes, []byte("sibling notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var bundled string
	for _, sk := range a.workspace.Skills() {
		if sk.Bundled {
			bundled = filepath.Join(sk.AbsoluteDir(a.workspace.RootPath), "SKILL.md")
			break
		}
	}
	if bundled == "" {
		t.Fatal("workspace has no bundled skill to read")
	}
	for _, read := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"read", map[string]any{"file_path": notes}, "sibling notes"},
		{"grep", map[string]any{"path": sibling, "pattern": "sibling"}, notes},
		{"glob", map[string]any{"path": sibling, "pattern": "*.md"}, notes},
		{"read", map[string]any{"file_path": bundled}, "name:"},
	} {
		if got, err := call(read.tool, read.args); err != nil || !strings.Contains(got, read.want) {
			t.Errorf("%s %v = %q, %v; want %q", read.tool, read.args, got, err, read.want)
		}
	}
	for _, path := range []string{notes, bundled, filepath.Join(sibling, "new.md")} {
		if got, err := call("edit", map[string]any{"edits": []any{map[string]any{"file_path": path, "old_string": "", "new_string": "changed"}}}); err == nil {
			t.Errorf("edit of %s outside the writable roots = %q", path, got)
		}
	}
	if _, err := call("delete", map[string]any{"file_paths": []any{notes}}); err == nil {
		t.Errorf("delete of %s outside the writable roots succeeded", notes)
	}
	if data, err := os.ReadFile(notes); err != nil || string(data) != "sibling notes\n" {
		t.Errorf("outside file = %q, %v", data, err)
	}
	scratch := filepath.Join(s.resources.tempDir, "scratch.md")
	if got, err := call("edit", map[string]any{"edits": []any{map[string]any{"file_path": scratch, "old_string": "", "new_string": "draft"}}}); err != nil {
		t.Errorf("edit in the session's temp = %q, %v", got, err)
	}
}

func TestSessionReadRootsMatchToolsAndPrompt(t *testing.T) {
	a := New(newOptionsTestWorkspace(t), Config{Options: Options{DisableShell: true}}, nil)
	t.Cleanup(func() { _ = a.Close() })
	allowed := t.TempDir()
	s := &sessionState{id: "restricted", parent: a, harness: &harness.Agent{Config: a.cfg.Clone()}, fileReadRoots: []string{allowed}}
	t.Cleanup(func() { _ = s.resources.Close() })
	s.configureHarness()
	if err := s.configureTools(); err != nil {
		t.Fatal(err)
	}
	listed := "File-tool readable roots: `" + a.workspace.RootPath + "`, `" + allowed + "`."
	if got := s.contextInstructions(); !strings.Contains(got, listed) {
		t.Errorf("context missing %q", listed)
	}
	outside := t.TempDir()
	for _, dir := range []string{allowed, outside} {
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, candidate := range s.harness.AvailableTools() {
		for _, dir := range []string{allowed, outside} {
			var args map[string]any
			switch candidate.Name {
			case "read":
				args = map[string]any{"file_path": filepath.Join(dir, "note.txt")}
			case "grep":
				args = map[string]any{"path": dir, "pattern": "hello"}
			case "glob":
				args = map[string]any{"path": dir, "pattern": "*.txt"}
			default:
				continue
			}
			if _, err := candidate.Execute(t.Context(), args); (dir == allowed) != (err == nil) {
				t.Errorf("%s in %s: %v", candidate.Name, dir, err)
			}
		}
	}
}

func TestSharedPromptReferencesRegisteredToolSchemas(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	ws.WarmUp()
	a := New(ws, Config{Options: optionsFromEnvironment()}, nil)
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := a.session(id)
	assertTools(t, a, id,
		[]string{"exec_command", "web_search", "search_web", "fetch", "lsp", "ask", "task_output", "task_send", "task_stop"},
		[]string{"exec", "chat_read", "elicit", "agent_output", "agent_send", "agent_stop"},
	)
	retiredNames := regexp.MustCompile(`\b(exec_command|web_search|search_web|task_output|task_send|task_stop)\b`)
	identifiers := map[string]bool{}
	var collectProperties func(any)
	collectProperties = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			if properties, ok := value["properties"].(map[string]any); ok {
				for name := range properties {
					identifiers[name] = true
				}
			}
			for _, child := range value {
				collectProperties(child)
			}
		case []any:
			for _, child := range value {
				collectProperties(child)
			}
		}
	}
	for _, candidate := range s.harness.AvailableTools() {
		identifiers[candidate.Name] = true
		collectProperties(candidate.Parameters)
		parameters, err := json.Marshal(candidate.Parameters)
		if err != nil {
			t.Fatal(err)
		}
		if stale := retiredNames.FindString(candidate.Description + string(parameters)); stale != "" {
			t.Errorf("%s still advertises retired tool %q", candidate.Name, stale)
		}
	}
	// Check the same conditional guidance the lead agent receives.
	tools := s.harness.AvailableTools()
	instructions := prompt.BuildBaseInstructions("", prompt.SectionData{ToolNames: promptToolNames(tools), EditCheck: editChecks(tools)})
	for _, match := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(instructions, -1) {
		if !identifiers[match[1]] {
			t.Errorf("shared prompt references unregistered tool or parameter %q", match[1])
		}
	}

	// Base instructions and tool schemas stay invariant across unattended/plan
	// mode switches to preserve prompt-cache prefixes; active restrictions move
	// to session context and tool execution guards.
	baseBefore := s.baseInstructions()
	assertTools(t, a, id, nil, []string{"elicit"})
	if err := a.SetUnattended(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	assertTools(t, a, id, nil, []string{"elicit", "read"})
	if s.baseInstructions() != baseBefore {
		t.Fatal("toggling unattended mutated cached base instructions")
	}
	if !strings.Contains(s.contextInstructions(), "# Unattended operation") {
		t.Fatal("unattended session context missing unattended policy")
	}
}

func TestPromptGuidanceFollowsConfiguredTools(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	for _, tc := range []struct {
		name    string
		options Options
	}{
		{name: "all", options: Options{DisableSandbox: noSandbox}},
		{name: "no shell", options: Options{DisableShell: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New(ws, Config{Options: tc.options}, nil)
			t.Cleanup(func() { _ = a.Close() })
			id, err := a.NewSession(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s := a.session(id)
			var baseline string
			for _, unattended := range []bool{false, true} {
				s.unattended.Store(unattended)
				got := s.baseInstructions()
				if baseline == "" {
					baseline = got
				} else if got != baseline {
					t.Error("unattended toggle invalidated base instructions cache prefix")
				}
				if strings.Contains(got, "rg pattern .") == tc.options.DisableShell {
					t.Error("shell search guidance does not match shell availability")
				}
				for name, want := range map[string]bool{
					"exec": !tc.options.DisableShell, "exec_session": !tc.options.DisableShell,
					"search_web": false, "fetch": false, "lsp": false,
					"edit": true, "agent": true,
				} {
					if strings.Contains(got, "`"+name+"`") != want {
						t.Errorf("prompt guidance for %s does not match configuration (unattended=%v)", name, unattended)
					}
				}
			}
			// Plan keeps the cached prefix and tool catalog. The active mode
			// explains that only recognized read-only commands can run.
			if err := a.SetMode(t.Context(), id, "plan"); err != nil {
				t.Fatal(err)
			}
			if s.baseInstructions() != baseline {
				t.Error("plan mode invalidated the cached base instructions")
			}
			if strings.Contains(s.contextInstructions(), "shell commands recognized as read-only") == tc.options.DisableShell {
				t.Error("plan shell restrictions do not match shell availability")
			}
		})
	}
}

func TestDelegatedRequestsIncludeRuntimeAndActiveMode(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	writeInstructions(t, filepath.Join(ws.RootPath, "AGENTS.md"), "Project rule for all agents.")
	type request struct {
		Instructions string `json:"instructions"`
		Tools        []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	requests := make(chan request, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- req
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"review complete\"}]}]}}\n\n")
	}))
	t.Cleanup(provider.Close)
	t.Setenv("WINGMAN_URL", provider.URL)
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConfirmUnphased = false
	a := New(ws, cfg, nil)
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := a.session(id)
	for _, tc := range []struct {
		name         string
		plan         bool
		unattended   bool
		role         string
		disableShell bool
	}{
		{name: "reviewer", role: "code-reviewer"},
		{name: "general purpose", role: "general-purpose"},
		{name: "plan", role: "code-reviewer", plan: true},
		{name: "unattended plan", role: "code-reviewer", plan: true, unattended: true},
		{name: "no shell", role: "verification", disableShell: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.setMode(modeAgent)
			if tc.plan {
				s.setMode(modePlan)
			}
			s.unattended.Store(tc.unattended)
			originalTools := s.tools
			if tc.disableShell {
				var filtered []tool.Tool
				for _, candidate := range s.tools {
					if candidate.Name == "exec" || candidate.Name == "exec_session" {
						continue
					}
					filtered = append(filtered, candidate)
				}
				s.tools = filtered
				t.Cleanup(func() { s.tools = originalTools })
			}
			called := false
			for _, candidate := range s.harness.AvailableTools() {
				if candidate.Name != "agent" {
					continue
				}
				called = true
				result, err := candidate.Execute(t.Context(), map[string]any{"agent_type": tc.role, "description": "Review", "prompt": "Review the assigned code without editing it."})
				if err != nil || result.IsError {
					t.Fatalf("delegation: result=%+v err=%v", result, err)
				}
			}
			if !called {
				t.Fatal("agent tool missing")
			}
			select {
			case req := <-requests:
				got := req.Instructions
				for _, heading := range []string{"Wingman runtime", "Project Guidelines", "Environment"} {
					if strings.Count(got, "# "+heading+"\n") != 1 {
						t.Errorf("child request duplicates or omits %s", heading)
					}
				}
				if strings.Contains(got, "# Plan mode") != tc.plan || strings.Contains(got, "# Unattended operation") != tc.unattended {
					t.Error("child request lost active mode restrictions")
				}
				for _, want := range []string{"Preserve unrelated user changes", "If blocked, distinguish finished work from what remains"} {
					if !strings.Contains(got, want) {
						t.Errorf("child request missing %q", want)
					}
				}
				available := map[string]bool{}
				for _, candidate := range req.Tools {
					available[candidate.Name] = true
				}
				for _, name := range []string{"agent", "agent_output", "elicit", "edit", "exec", "search_web", "fetch", "lsp"} {
					if strings.Contains(got, "`"+name+"`") != available[name] {
						t.Errorf("child prompt guidance for %s does not match serialized tools", name)
					}
				}
				if available["search_web"] || available["fetch"] || available["lsp"] || available["code"] {
					t.Error("child advertised retired built-in tools")
				}
				if available["agent"] || strings.Contains(got, "# Delegation") || strings.Contains(got, "shared delegation policy") {
					t.Error("child retained unavailable delegation capability")
				}
			default:
				t.Fatal("provider received no delegated request")
			}
		})
	}
}
