package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook/truncation"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/schedule"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/skill"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type virtualShell struct{ files vfs.System }

func (sh virtualShell) System() vfs.System { return sh.files }
func (virtualShell) Describe() string      { return "test interpreter" }
func (sh virtualShell) Run(_ context.Context, script shell.Script) error {
	switch script.Command {
	case "cat example.txt":
		data, err := vfs.ReadFile(sh.files, filepath.Join(script.Dir, "example.txt"))
		if err != nil {
			return err
		}
		_, err = script.Stdout.Write(data)
		return err
	case "prompt-hook":
		if !strings.Contains(string(script.Input), "user question") {
			return errors.New("missing prompt on stdin")
		}
		_, err := io.WriteString(script.Stdout, "virtual hook")
		return err
	}
	return fmt.Errorf("unexpected command %q", script.Command)
}

func putVirtual(t *testing.T, files vfs.System, path, contents string) {
	t.Helper()
	if err := vfs.WriteFile(files, path, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

func virtualWorkspace(t *testing.T, files vfs.System, dir string) *code.Workspace {
	t.Helper()
	w, err := code.NewWorkspace(files, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.WarmUp()
	if w.LanguageService() != nil {
		t.Fatal("native language service enabled on a virtual filesystem")
	}
	return w
}

func TestVirtualWorkspaceToolsAndInstructions(t *testing.T) {
	ctx := t.Context()
	testenv.UserHome(t)
	hostState := testenv.WingmanHome(t)
	dir := t.TempDir()
	writeInstructions(t, filepath.Join(dir, "AGENTS.md"), "host instructions")
	writeInstructions(t, filepath.Join(dir, "example.txt"), "host text")
	writeInstructions(t, filepath.Join(dir, ".codex", "hooks.json"), "broken host configuration")
	files := vfs.NewMemory()
	home, _ := layout.UserHomeDir(files)
	putVirtual(t, files, filepath.Join(home, ".wingman/config.json"), `{"review.extraPolicy":"virtual user policy"}`)
	putVirtual(t, files, filepath.Join(dir, ".wingman/config.json"), `{"review.extraPolicy":"untrusted project policy"}`)
	putVirtual(t, files, filepath.Join(dir, "AGENTS.md"), "virtual instructions")
	putVirtual(t, files, filepath.Join(dir, "example.txt"), "virtual text")
	putVirtual(t, files, filepath.Join(dir, ".wingman/agents/expert.md"), "---\nname: virtual-expert\ndescription: Virtual expert\n---\nAlways check first.")
	putVirtual(t, files, filepath.Join(dir, ".wingman/plugins/demo/plugin.json"), `{"$schema":"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json","name":"demo"}`)
	putVirtual(t, files, filepath.Join(home, ".codex/hooks.json"), `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"prompt-hook"}]}]}}`)
	addSkill := func(root, name string) {
		t.Helper()
		putVirtual(t, files, filepath.Join(root, ".agents/skills", name, "SKILL.md"), "---\nname: "+name+"\ndescription: Example\n---\nBody of "+name)
	}
	addSkill(dir, "local-test")
	addSkill(home, "personal-test")
	ws := virtualWorkspace(t, files, dir)
	if len(ws.Plugins) != 1 || ws.Plugins[0].Name != "demo" {
		t.Fatalf("plugins: %+v", ws.Plugins)
	}
	for _, name := range []string{"local-test", "personal-test", "simplify"} {
		sk := skill.FindSkill(name, ws.Skills())
		if sk == nil {
			t.Fatalf("missing skill %s", name)
		}
		if body, err := sk.GetContent(dir); err != nil || body == "" || (!sk.Bundled && !strings.Contains(body, "Body of "+name)) {
			t.Fatalf("skill %s: %.60q, %v", name, body, err)
		}
		if _, err := files.Stat(filepath.Join(sk.AbsoluteDir(dir), "SKILL.md")); err != nil {
			t.Fatal(err)
		}
	}
	if ws.RefreshSkills() {
		t.Error("unchanged skill catalog was invalidated")
	}
	addSkill(dir, "added")
	if !ws.RefreshSkills() || !strings.Contains(ws.SkillsPrompt(), "added") {
		t.Error("skill refresh missed virtual change")
	}
	putVirtual(t, files, filepath.Join(ws.MemoryPath, "note.md"), "# Remember this project")
	a := New(ws, Config{Options: Options{Interpreter: virtualShell{files}}}, &reviewUI{})
	defer a.Close()
	id, err := a.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := a.session(id)
	if s.harness.ReviewExtraPolicy != "virtual user policy" {
		t.Fatalf("review policy = %q", s.harness.ReviewExtraPolicy)
	}
	data := s.instructionsData()
	if !strings.Contains(data.Instructions, "virtual instructions") || strings.Contains(data.Instructions, "host instructions") || !strings.Contains(data.MemoryContent, "Remember this project") || !strings.Contains(data.ShellContext, "test interpreter") {
		t.Fatalf("instructions %q, memory %q, shell %q", data.Instructions, data.MemoryContent, data.ShellContext)
	}
	if !slices.Contains(data.FileWriteRoots, s.resources.tempDir) || !slices.Contains(data.FileWriteRoots, ws.MemoryPath) {
		t.Fatalf("write roots: %q", data.FileWriteRoots)
	}
	if len(s.harness.Hooks.PreToolUse) != 0 {
		t.Fatal("read malformed hooks from host")
	}
	var extra []string
	for _, submit := range s.harness.Hooks.UserPromptSubmit {
		outcome, err := submit(ctx, "user question")
		if err != nil {
			t.Fatal(err)
		}
		extra = append(extra, outcome.AdditionalContext...)
	}
	if !slices.Contains(extra, "virtual hook") {
		t.Fatalf("hook context: %q", extra)
	}
	tools := map[string]tool.Tool{}
	for _, candidate := range s.sessionTools() {
		tools[candidate.Name] = candidate
	}
	if !strings.Contains(tools["agent"].Description, "virtual-expert") {
		t.Fatalf("custom agent missing from %s", tools["agent"].Description)
	}
	run := func(name string, args map[string]any) string {
		t.Helper()
		candidate := tools[name]
		if candidate.Execute == nil {
			t.Fatalf("missing tool %s", name)
		}
		result, err := candidate.Execute(ctx, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return result.Content.Text()
	}
	if text := run("read", map[string]any{"file_path": "example.txt"}); !strings.Contains(text, "virtual text") {
		t.Fatalf("read: %s", text)
	}
	run("edit", map[string]any{"edits": []any{map[string]any{"file_path": "example.txt", "old_string": "virtual text", "new_string": "virtual edit"}}})
	if text := run("exec", map[string]any{"command": "cat example.txt"}); !strings.Contains(text, "virtual edit") {
		t.Fatalf("exec: %s", text)
	}
	if _, output, err := schedule.RunGate(ctx, dir, "cat example.txt", s.scriptOptions); err != nil || !strings.Contains(output, "virtual edit") {
		t.Fatalf("scheduled command: %q, %v", output, err)
	}
	if text, err := os.ReadFile(filepath.Join(dir, "example.txt")); err != nil || string(text) != "host text" {
		t.Fatalf("host file: %s, %v", text, err)
	}
	transform := s.harness.Hooks.TransformToolResult
	large := strings.Repeat("z", truncation.MaxBytes+1)
	preview, err := transform[len(transform)-1](ctx, tool.ToolCall{Name: "read"}, large)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := vfs.ReadDir(files, ws.ScratchPath)
	if err != nil || len(entries) != 1 || !strings.Contains(preview, entries[0].Name()) {
		t.Fatalf("scratch directory: %+v, %v", entries, err)
	}
	if entries, err := os.ReadDir(hostState); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected host state: %+v, %v", entries, err)
	}
}

func TestVirtualWorkspaceSessionLifecycle(t *testing.T) {
	ctx := t.Context()
	files := vfs.NewMemory()
	dir := filepath.FromSlash("/project")
	if err := vfs.MkdirAll(files, dir, 0755); err != nil {
		t.Fatal(err)
	}
	open := func() (*code.Workspace, *Agent) {
		t.Helper()
		ws := virtualWorkspace(t, files, dir)
		a := New(ws, Config{}, nil)
		t.Cleanup(func() { _ = a.Close() })
		return ws, a
	}
	ws, a := open()
	id, err := a.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := a.session(id)
	if !s.scriptOptions.Disabled {
		t.Fatal("native schedule commands enabled")
	}
	for _, candidate := range s.sessionTools() {
		if candidate.Name == "exec" || candidate.Name == "exec_session" {
			t.Fatalf("exposed native tool %s", candidate.Name)
		}
	}
	if err := s.harness.RecordMessage(harness.Message{Role: harness.RoleUser, Content: []harness.Content{{Text: "virtual history"}}}); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(id); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveTurnQueue(id, queueState("queued")); err != nil {
		t.Fatal(err)
	}
	if err := s.schedules.Mutate(func([]schedule.Task) ([]schedule.Task, error) {
		return []schedule.Task{{ID: "virtual", Prompt: "check", Schedule: "1h"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := ws.HookTrust().Trust("approved"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{ws.ScratchPath, s.resources.tempDir} {
		if info, err := files.Stat(path); err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("temp %s: %v, %v", path, info, err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	ws.Close()
	for _, path := range []string{ws.ScratchPath, s.resources.tempDir} {
		if _, err := files.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("temp %s left behind: %v", path, err)
		}
	}
	ws, a = open()
	if !ws.HookTrust().Trusted("approved") {
		t.Fatal("lost hook trust")
	}
	if err := a.LoadSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := a.Messages(id); !slices.ContainsFunc(got, func(message harness.Message) bool {
		return len(message.Content) > 0 && message.Content[0].Text == "virtual history"
	}) {
		t.Fatalf("virtual history missing from %d messages", len(got))
	}
	if queue, err := a.LoadTurnQueue(id); err != nil || len(queue.Inputs) != 1 || queue.Inputs[0].ID != "queued" {
		t.Fatalf("queue: %+v, %v", queue, err)
	}
	if tasks, err := a.session(id).schedules.List(); err != nil || len(tasks) != 1 || tasks[0].ID != "virtual" {
		t.Fatalf("schedules: %+v, %v", tasks, err)
	}
	if err := a.DeleteSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if remaining, err := vfs.ReadDir(files, a.SessionsDir()); err != nil || len(remaining) != 0 {
		t.Fatalf("remaining artifacts: %+v, %v", remaining, err)
	}
}

func TestSessionRejectsDifferentInterpreterFilesystem(t *testing.T) {
	files := vfs.NewMemory()
	ws := virtualWorkspace(t, files, filepath.FromSlash("/"))
	a := New(ws, Config{Options: Options{Interpreter: virtualShell{vfs.NewMemory()}}}, nil)
	defer a.Close()
	if _, err := a.NewSession(t.Context()); err == nil || !strings.Contains(err.Error(), "same filesystem") {
		t.Fatalf("mismatched interpreter: %v", err)
	}
}

func TestVirtualTurnUsesSuppliedClientAndWorkspace(t *testing.T) {
	t.Setenv("WINGMAN_URL", "http://127.0.0.1:1")
	t.Setenv("WINGMAN_MODEL", "host-model")
	t.Setenv("WINGMAN_CONTEXT_WINDOW", "bad")
	files := vfs.NewMemory()
	dir := filepath.FromSlash("/work")
	putVirtual(t, files, filepath.Join(dir, "AGENTS.md"), "VIRTUAL_INSTRUCTIONS")

	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"custom-model","object":"model"}]}`)
			return
		}
		var request struct {
			Model string
			Input json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.Model != "custom-model" || !strings.Contains(string(request.Input), "VIRTUAL_INSTRUCTIONS") {
			t.Errorf("incorrect model or workspace instructions for %q", request.Model)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"type":"response.completed","response":{"output":[{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"virtual answer"}]}]}}`)
		fmt.Fprintln(w)
	}))
	defer endpoint.Close()
	client := openai.NewClient(option.WithHTTPClient(endpoint.Client()), option.WithBaseURL(endpoint.URL+"/v1"), option.WithAPIKey("local"))
	cfg := Config{Config: *harness.NewConfig(client)}
	cfg.Model = func() string { return "custom-model" }
	cfg.Interpreter = virtualShell{files}
	ws := virtualWorkspace(t, cfg.System(), dir)
	a := New(ws, cfg, nil)
	defer a.Close()
	if err := a.FetchModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := a.Send(t.Context(), id, []harness.Content{{Text: "Please answer"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
	}
	history := a.Messages(id)
	if len(history) == 0 || !slices.ContainsFunc(history[len(history)-1].Content, func(c harness.Content) bool { return c.Text == "virtual answer" }) {
		t.Fatalf("expected an assistant reply in %d messages", len(history))
	}
}
