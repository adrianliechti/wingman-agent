package main

import (
	"bytes"
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/model"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestExecOptions(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want scriptOptions
	}{
		{[]string{"e", "help"}, scriptOptions{Agent: code.BuiltinAgentName, Prompt: "help"}},
		{[]string{"exec", "--", "resume"}, scriptOptions{Agent: code.BuiltinAgentName, Prompt: "resume"}},
		{
			[]string{"exec", "--agent", "codex", "fix it", "--json", "--debug", "--model", "gpt-test", "--effort", "high", "--schema", "schema.json"},
			scriptOptions{Agent: "codex", Prompt: "fix it", JSON: true, Debug: true, Model: "gpt-test", Effort: "high", Schema: "schema.json"},
		},
		{
			[]string{"e", "--json", "-m", "model", "resume", "--last", "--", "--help"},
			scriptOptions{Agent: code.BuiltinAgentName, Model: "model", JSON: true, Resume: true, SessionID: "latest", Prompt: "--help"},
		},
		{
			[]string{"exec", "resume", "session", "--agent", "codex", "next"},
			scriptOptions{Agent: "codex", Resume: true, SessionID: "session", Prompt: "next"},
		},
		{
			[]string{"exec", "resume", "session"},
			scriptOptions{Agent: code.BuiltinAgentName, Resume: true, SessionID: "session"},
		},
	} {
		cmd, err := command().Parse(tc.args)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := scriptOptionsFrom(cmd); err != nil || got != tc.want {
			t.Errorf("%q: got %+v, %v, want %+v", tc.args, got, err, tc.want)
		}
	}
}

func TestInvalidExecOptions(t *testing.T) {
	for _, args := range [][]string{
		{"exec", "one", "two"},
		{"exec", "--last", "hello"},
		{"exec", "resume"},
		{"exec", "resume", "--last", "--ephemeral"},
		{"exec", "--ephemeral", "resume", "--last"},
		{"exec", "resume", "--last", "one", "two"},
		{"exec", "resume", "session", "one", "two"},
		{"exec", "--agent", " "},
	} {
		cmd, err := command().Parse(args)
		if err == nil {
			_, err = scriptOptionsFrom(cmd)
		}
		if err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestScriptPromptCombinesPipedContextAndInstruction(t *testing.T) {
	got, err := scriptPrompt("explain the failure", strings.NewReader("build failed\n"), true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != "build failed\n\nexplain the failure" {
		t.Fatalf("scriptPrompt() = %q", got)
	}
}

func TestScriptPromptDashReadsFullPrompt(t *testing.T) {
	got, err := scriptPrompt("-", strings.NewReader("do the thing\n"), true, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != "do the thing" {
		t.Fatalf("scriptPrompt() = %q", got)
	}
}

func TestScriptPromptAllowsEmptyResume(t *testing.T) {
	got, err := scriptPrompt("", strings.NewReader(""), false, true)
	if err != nil || got != "Continue." {
		t.Fatalf("scriptPrompt() = %q, %v", got, err)
	}
}

func TestScriptPromptRejectsOversizedInput(t *testing.T) {
	input := ioLimitByteReader{remaining: maxScriptStdinBytes + 1}
	if _, err := scriptPrompt("explain", &input, true, false); err == nil || !strings.Contains(err.Error(), "10 MiB") {
		t.Fatalf("scriptPrompt() error = %v", err)
	}
}

type ioLimitByteReader struct {
	remaining int
}

func (r *ioLimitByteReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, errors.New("unexpected read after limit")
	}
	n := min(len(p), r.remaining)
	for i := range p[:n] {
		p[i] = 'x'
	}
	r.remaining -= n
	return n, nil
}

func TestScriptTextCollectorDiscardsFailedAttempt(t *testing.T) {
	c := &scriptTextCollector{}
	c.Add(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "discard me"}}})
	c.Reset()
	c.Add(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "keep"}}})
	c.Commit()
	c.Add(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: " this"}}})

	if got := c.Text(); got != "keep this" {
		t.Fatalf("Text() = %q, want %q", got, "keep this")
	}
}

func TestScriptRefusalIsVisibleInStreamAndHistory(t *testing.T) {
	message := harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Refusal: "I cannot help with that."}}}
	collector := &scriptTextCollector{}
	collector.Add(message)
	collector.Commit()
	if got := collector.Text(); got != "I cannot help with that." {
		t.Fatalf("streamed refusal = %q", got)
	}
	if got := finalAssistantText([]harness.Message{message}); got != "I cannot help with that." {
		t.Fatalf("retained refusal = %q", got)
	}
}

func TestScriptReporterShowsToolProgressOnlyInDebugMode(t *testing.T) {
	args := "{\n  \"file_path\": \"pkg/agent/models.go\",\n  \"offset\": 10\n}"
	toolCall := harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{ToolCall: &harness.ToolCall{
		ID: "call-1", Name: "read", Args: args,
	}}}}
	toolResult := harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{ToolResult: &harness.ToolResult{
		ID: "call-1", Name: "read", Args: args, Content: tool.TextContent("first line\nsecond line"),
	}}}}

	for _, tt := range []struct {
		debug bool
		want  string
	}{
		{debug: false, want: ""},
		{debug: true, want: "→ read /pkg/agent/models.go\n" +
			"  {\n" +
			"    \"file_path\": \"pkg/agent/models.go\",\n" +
			"    \"offset\": 10\n" +
			"  }\n" +
			"\n" +
			"✓ read /pkg/agent/models.go\n" +
			"  first line\n" +
			"  second line\n" +
			"\n"},
	} {
		var errOut bytes.Buffer
		reporter := newScriptReporter(tt.debug, &errOut)
		reporter.add(toolCall)
		reporter.commit()
		reporter.add(toolResult)
		if errOut.String() != tt.want {
			t.Fatalf("debug=%v stderr=%q, want %q", tt.debug, errOut.String(), tt.want)
		}
	}
}

func TestScriptReporterDropsUncommittedPartialTool(t *testing.T) {
	var errOut bytes.Buffer
	reporter := newScriptReporter(true, &errOut)
	reporter.add(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{
		ToolCall: &harness.ToolCall{ID: "call-1", Name: "write", Args: `{"file_path":"partial`, Partial: true},
	}}})
	reporter.commit()

	if errOut.Len() != 0 {
		t.Fatalf("partial tool was reported as executed: %q", errOut.String())
	}

	reporter.add(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{
		ToolCall: &harness.ToolCall{ID: "call-1", Name: "write", Args: `{"file_path":"main.go"}`},
	}}})
	reporter.add(harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{
		ToolResult: &harness.ToolResult{ID: "call-1", Name: "write", Args: `{"file_path":"main.go"}`, Content: tool.TextContent("ok")},
	}}})
	if got := errOut.String(); strings.Count(got, "→ write /main.go") != 1 || !strings.Contains(got, "✓ write /main.go") {
		t.Fatalf("definitive tool reporting = %q", got)
	}
}

func TestFinalAssistantTextUsesLatestTurn(t *testing.T) {
	messages := []harness.Message{
		{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "old"}}},
		{Role: harness.RoleUser, Content: []harness.Content{{Text: "new question"}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{{ToolResult: &harness.ToolResult{Name: "read"}}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "new"}, {Text: " answer"}}},
	}
	if got := finalAssistantText(messages); got != "new answer" {
		t.Fatalf("finalAssistantText() = %q", got)
	}

	if got := finalAssistantText(messages[:3]); got != "" {
		t.Fatalf("finalAssistantText() crossed the latest user boundary: %q", got)
	}
}

func TestExecuteScriptReturnsFinalJSONAndConfiguresSession(t *testing.T) {
	a := newFakeScriptAgent()
	a.response = `{"message":"hello back"}`
	opts := scriptOptions{
		Agent: "wingman", Prompt: "hello", JSON: true,
		Model: "test-model", Effort: "high",
	}

	var out, errOut bytes.Buffer
	if err := executeScript(context.Background(), a, opts, "hello", &out, &errOut); err != nil {
		t.Fatal(err)
	}

	if out.String() != "{\"message\":\"hello back\"}\n" {
		t.Fatalf("stdout = %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("JSON mode wrote stderr: %q", errOut.String())
	}
	if a.currentMode != code.UnattendedModeID || a.model != "test-model" || a.effort != "high" {
		t.Fatalf("session configuration: mode=%q model=%q effort=%q", a.currentMode, a.model, a.effort)
	}
	if a.sendCount != 2 || a.jsonCalls != 1 || len(a.inputs[0]) != 1 || a.inputs[0][0].Text != "hello" {
		t.Fatalf("sendCount=%d jsonCalls=%d inputs=%#v", a.sendCount, a.jsonCalls, a.inputs)
	}
}

func TestExecuteScriptWritesOnlyFinalOutputForSimpleTurn(t *testing.T) {
	a := newFakeScriptAgent()
	var out, errOut bytes.Buffer
	opts := scriptOptions{Prompt: "hello"}
	if err := executeScript(context.Background(), a, opts, "hello", &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "hello back\n" {
		t.Fatalf("stdout = %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if a.saved != "new-session" {
		t.Fatalf("saved session = %q", a.saved)
	}
}

func TestExecuteScriptDeletesEphemeralSession(t *testing.T) {
	a := newFakeScriptAgent()
	opts := scriptOptions{Prompt: "hello", Ephemeral: true}
	if err := executeScript(context.Background(), a, opts, "hello", &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if a.deleted != "new-session" || a.saved != "" {
		t.Fatalf("deleted=%q saved=%q", a.deleted, a.saved)
	}
}

func TestExecuteScriptValidatesOutputSchema(t *testing.T) {
	dir := t.TempDir()
	schemaPath := filepath.Join(dir, "schema.json")
	schema := `{
		"type":"object",
		"properties":{"name":{"type":"string"}},
		"required":["name"],
		"additionalProperties":false
	}`
	if err := os.WriteFile(schemaPath, []byte(schema), 0644); err != nil {
		t.Fatal(err)
	}

	a := newFakeScriptAgent()
	a.response = `{"name":"wingman"}`
	opts := scriptOptions{Prompt: "metadata", JSON: true, Schema: schemaPath}
	var out bytes.Buffer
	if err := executeScript(context.Background(), a, opts, "metadata", &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "{\"name\":\"wingman\"}\n" {
		t.Fatalf("stdout = %q", out.String())
	}
	if a.sendCount != 2 || a.schemaCalls != 1 || a.jsonCalls != 0 {
		t.Fatalf("sendCount=%d schemaCalls=%d jsonCalls=%d", a.sendCount, a.schemaCalls, a.jsonCalls)
	}
	if len(a.inputs) != 2 || len(a.inputs[0]) != 1 || len(a.inputs[1]) != 2 || !a.inputs[1][1].Hidden || !strings.Contains(a.inputs[1][1].Text, "<output-schema>") {
		t.Fatalf("schema finalization inputs = %#v", a.inputs)
	}
}

func TestExecuteScriptRejectsOutputThatDoesNotMatchSchema(t *testing.T) {
	dir := t.TempDir()
	schemaPath := filepath.Join(dir, "schema.json")
	if err := os.WriteFile(schemaPath, []byte(`{"type":"object","required":["name"]}`), 0644); err != nil {
		t.Fatal(err)
	}

	a := newFakeScriptAgent()
	a.response = `{"other":true}`
	opts := scriptOptions{Prompt: "metadata", Schema: schemaPath}
	var out bytes.Buffer
	err := executeScript(context.Background(), a, opts, "metadata", &out, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "does not match output schema") {
		t.Fatalf("executeScript() error = %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on validation failure", out.String())
	}
}

func TestLoadScriptOutputSchemaRejectsInvalidSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schema.json")
	if err := os.WriteFile(path, []byte(`{"$ref":"#/$defs/missing"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadScriptOutputSchema(path, ""); err == nil {
		t.Fatal("loadScriptOutputSchema() accepted an invalid schema")
	}
}

func TestExecuteScriptFailsWhenModeIsUnavailable(t *testing.T) {
	a := &fakeScriptAgent{currentMode: code.AgentModeID}
	opts := scriptOptions{Prompt: "hello"}
	err := executeScript(context.Background(), a, opts, "hello", &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "does not support session modes") {
		t.Fatalf("executeScript() error = %v", err)
	}
}

func newFakeScriptAgent() *fakeScriptAgent {
	return &fakeScriptAgent{
		modes: []code.Mode{
			{ID: code.AgentModeID},
			{ID: code.PlanModeID},
			{ID: code.UnattendedModeID},
		},
		currentMode: code.AgentModeID,
	}
}

type fakeScriptAgent struct {
	messages    []harness.Message
	input       []harness.Content
	modes       []code.Mode
	currentMode string
	model       string
	effort      string
	usage       harness.Usage
	loaded      string
	deleted     string
	response    string
	sendCount   int
	schemaCalls int
	jsonCalls   int
	inputs      [][]harness.Content
	saved       string
}

type unattendedScriptAgent struct {
	*fakeScriptAgent
	unattended bool
}

func (a *unattendedScriptAgent) Unattended(string) bool { return a.unattended }
func (a *unattendedScriptAgent) SetUnattended(_ context.Context, _ string, enabled bool) error {
	a.unattended = enabled
	return nil
}

func TestScriptEnablesIndependentUnattendedPolicy(t *testing.T) {
	a := &unattendedScriptAgent{fakeScriptAgent: &fakeScriptAgent{
		modes:       []code.Mode{{ID: code.AgentModeID}, {ID: code.PlanModeID}},
		currentMode: code.PlanModeID, model: "selected", effort: "medium",
	}}
	if err := setScriptMode(t.Context(), a, "sid", code.UnattendedModeID); err != nil {
		t.Fatal(err)
	}
	if !a.unattended || a.currentMode != code.AgentModeID || a.model != "selected" || a.effort != "medium" {
		t.Fatalf("exec policy lost execution mode or selection: %+v", a)
	}
}

func (a *fakeScriptAgent) Name() string                          { return "fake" }
func (a *fakeScriptAgent) Workspace() *code.Workspace            { return nil }
func (a *fakeScriptAgent) Models(string) ([]model.Model, string) { return nil, a.model }
func (a *fakeScriptAgent) SetModel(_ context.Context, _ string, id string) error {
	a.model = id
	return nil
}
func (a *fakeScriptAgent) Effort(string) (string, []string) { return a.effort, nil }
func (a *fakeScriptAgent) SetEffort(_ context.Context, _, value string) error {
	a.effort = value
	return nil
}
func (a *fakeScriptAgent) Modes(string) ([]code.Mode, string) {
	return append([]code.Mode(nil), a.modes...), a.currentMode
}
func (a *fakeScriptAgent) SetMode(_ context.Context, _, mode string) error {
	a.currentMode = mode
	return nil
}
func (a *fakeScriptAgent) ListSessions(context.Context) ([]code.SessionInfo, error) {
	return []code.SessionInfo{{ID: "old"}, {ID: "latest", UpdatedAt: time.Now()}}, nil
}
func (a *fakeScriptAgent) NewSession(context.Context) (string, error) { return "new-session", nil }
func (a *fakeScriptAgent) LoadSession(_ context.Context, id string) error {
	a.loaded = id
	return nil
}
func (a *fakeScriptAgent) DeleteSession(_ context.Context, id string) error {
	a.deleted = id
	return nil
}
func (a *fakeScriptAgent) Save(id string) error {
	a.saved = id
	return nil
}
func (a *fakeScriptAgent) Messages(string) []harness.Message {
	return harness.CloneMessages(a.messages)
}
func (a *fakeScriptAgent) Usage(string) harness.Usage { return a.usage }
func (a *fakeScriptAgent) Send(ctx context.Context, _ string, input []harness.Content) (iter.Seq2[harness.Message, error], error) {
	a.sendCount++
	if schema, ok := harness.OutputSchemaFromContext(ctx); ok {
		a.schemaCalls++
		if len(schema) == 0 {
			a.jsonCalls++
		}
	}
	a.input = harness.CloneContent(input)
	a.inputs = append(a.inputs, harness.CloneContent(input))
	a.messages = append(a.messages, harness.Message{Role: harness.RoleUser, Content: harness.CloneContent(input)})
	return func(yield func(harness.Message, error) bool) {
		response := a.response
		if response == "" {
			response = "hello back"
		}
		message := harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: response}}}
		if yield(message, nil) {
			a.messages = append(a.messages, message)
			a.usage = harness.Usage{InputTokens: 4, OutputTokens: 2}
		}
	}, nil
}
func (a *fakeScriptAgent) Cancel(string) {}
func (a *fakeScriptAgent) Close() error  { return nil }

func scriptWorkspace(t *testing.T, global, project string) *code.Workspace {
	t.Helper()
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("WINGMAN_HOME", home)
	for path, config := range map[string]string{filepath.Join(home, "mcp.json"): global, filepath.Join(dir, "mcp.json"): project} {
		if config != "" {
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	ws, err := code.NewWorkspace(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ws.Close)
	return ws
}

const missingMCPServer = `{"mcpServers": {"broken": {"command": "/nonexistent/mcp-server"}}}`

func TestConnectMCPReportsAnUnavailableServerAndGoesOn(t *testing.T) {
	var errOut bytes.Buffer
	note, err := connectMCP(t.Context(), scriptWorkspace(t, missingMCPServer, ""), &errOut)
	if err != nil {
		t.Fatalf("an unavailable server stopped the run: %v", err)
	}
	if !strings.HasPrefix(note, "Some MCP servers are unavailable: broken: ") {
		t.Fatalf("note for the model = %q", note)
	}
	if got := errOut.String(); !strings.HasPrefix(got, "warning: some MCP servers are unavailable:\n  broken: ") || strings.Contains(got, "approved") {
		t.Fatalf("warning = %q", got)
	}
}

func TestConnectMCPExplainsApprovalOnce(t *testing.T) {
	var errOut bytes.Buffer
	note, err := connectMCP(t.Context(), scriptWorkspace(t, "", missingMCPServer), &errOut)
	if err != nil {
		t.Fatal(err)
	}
	// The agent tells the model about a server awaiting approval at each turn.
	if note != "" {
		t.Fatalf("note repeats the agent's own: %q", note)
	}
	if got := errOut.String(); !strings.Contains(got, "broken needs approval of") || !strings.Contains(got, "opening the project in wingman once") {
		t.Fatalf("warning = %q", got)
	}
}

func TestConnectMCPIsQuietWithoutServersAndStopsWhenCancelled(t *testing.T) {
	var errOut bytes.Buffer
	if note, err := connectMCP(t.Context(), scriptWorkspace(t, "", ""), &errOut); err != nil || note != "" || errOut.Len() != 0 {
		t.Fatalf("no servers: note=%q err=%v stderr=%q", note, err, errOut.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := connectMCP(ctx, scriptWorkspace(t, missingMCPServer, ""), &errOut); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: err=%v", err)
	}
}

func TestExecuteScriptGivesTheModelItsContextNote(t *testing.T) {
	a := newFakeScriptAgent()
	a.response = "done"
	opts := scriptOptions{Agent: "wingman", Prompt: "hello", Context: "Some MCP servers are unavailable: broken"}
	var out, errOut bytes.Buffer
	if err := executeScript(context.Background(), a, opts, "hello", &out, &errOut); err != nil {
		t.Fatal(err)
	}
	first := a.inputs[0]
	if len(first) != 2 || first[0].Text != "hello" || first[0].Hidden || first[1].Text != opts.Context || !first[1].Hidden {
		t.Fatalf("first turn = %#v", first)
	}
}
