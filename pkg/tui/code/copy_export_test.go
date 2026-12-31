package code

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestCopyPickerCopiesSelectedBlockFromSource(t *testing.T) {
	const response = "An example:\n\n```go\n\tprintln(\"hello\")  \n```\n\n> useful quote\n"
	var copied string
	a := &App{
		agent:          newUITestAgent([]harness.Message{{Role: harness.RoleAssistant, Content: []harness.Content{{Text: response}}}}),
		clipboardWrite: func(text string) (bool, error) { copied = text; return true, nil },
		queue:          make(chan func(), 1),
	}
	a.showCopyPicker()
	if a.popup == nil || len(a.popup.list.Items) != 3 {
		t.Fatal("copy menu did not expose response, code, and quote")
	}
	a.handleKey(tui.KeyEvent{Key: tui.KeyDown})
	a.handleKey(tui.KeyEvent{Key: tui.KeyEnter})
	finishCopy(t, a)
	if copied != "\tprintln(\"hello\")  \n" || a.popup != nil {
		t.Fatalf("selected copy = %q; popup = %v", copied, a.popup)
	}
	if command := a.findBuiltin("/export \"my conversation.md\""); command == nil || command.Name != "/export" {
		t.Fatal("export command did not accept a file path")
	}
	if a.findBuiltin("/exported.md") != nil {
		t.Fatal("export command captured an unrelated prompt")
	}
}

func TestTranscriptExportIncludesVisibleSourceAndOmitsHiddenContext(t *testing.T) {
	messages := []harness.Message{
		{Role: harness.RoleSystem, Content: []harness.Content{{Text: "system secret"}}},
		{Role: harness.RoleUser, Hidden: true, Content: []harness.Content{{Text: "hidden message"}}},
		{Role: harness.RoleUser, Content: []harness.Content{{Text: "question"}, {Text: "hidden context", Hidden: true}, {File: &harness.File{Name: "image.png", Data: "base64 secret"}}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{
			{Reasoning: &harness.Reasoning{Summary: "Checking the code", Content: "encrypted secret"}},
			{Text: "**Original** Markdown\n\n```go\nmain()\n```"},
			{ToolCall: &harness.ToolCall{ID: "call1", Name: "shell", Args: "{}"}},
		}},
		{Role: harness.RoleUser, Content: []harness.Content{
			{ToolResult: &harness.ToolResult{ID: "call1", Name: "shell", Args: "{}", Content: tool.TextContent("```inside output\n\n")}},
			{ToolResult: &harness.ToolResult{Name: "hidden_tool", Content: tool.TextContent("hidden tool secret")}},
		}},
		{Role: harness.RoleAssistant, Content: []harness.Content{{Refusal: "Cannot do that."}}},
	}
	document := transcriptMarkdown(messages, func(name string) bool { return name == "hidden_tool" })
	for _, want := range []string{"## User", "question", "Attachment: image.png", "## Assistant", "Checking the code", "**Original** Markdown", "### Tool: shell", "````text\n```inside output\n\n````", "Cannot do that."} {
		if !strings.Contains(document, want) {
			t.Errorf("export omitted %q: %q", want, document)
		}
	}
	for _, secret := range []string{"secret", "hidden message", "hidden context", "hidden_tool"} {
		if strings.Contains(document, secret) {
			t.Errorf("export included hidden content %q", secret)
		}
	}
	if strings.Count(document, "### Tool: shell") != 1 {
		t.Fatal("tool call and result were exported twice")
	}
	if transcriptMarkdown(messages[:2], nil) != "" {
		t.Fatal("hidden-only transcript was not empty")
	}
}

func TestTranscriptFileExportPreservesExistingFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation with spaces.md")
	if err := writeTranscriptFile(path, "first document"); err != nil {
		t.Fatal(err)
	}
	if err := writeTranscriptFile(path, "replacement"); !os.IsExist(err) {
		t.Fatalf("overwriting existing file returned %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "first document" {
		t.Fatalf("existing export changed: %q, %v", data, err)
	}
}
