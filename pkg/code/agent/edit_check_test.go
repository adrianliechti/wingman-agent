package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestWithEditCheckExtendsOnlyItsOwnCopy(t *testing.T) {
	applied := 0
	plain := []tool.Tool{
		{Name: "edit", Description: "Edit files. Use the delete tool to remove files.", Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{"edits": map[string]any{"type": "array", "items": map[string]any{
				"type": "object", "properties": map[string]any{"file_path": map[string]any{"type": "string"}},
			}}},
		}, Execute: func(_ context.Context, args map[string]any) (tool.Result, error) {
			if _, passed := args["check"]; passed {
				t.Error("the check reached the edit")
			}
			applied++
			return tool.Text("Applied 1 edit across 1 file."), nil
		}},
		{Name: "exec"},
	}
	checked := withEditCheck(plain)
	if editChecks(plain) || !editChecks(checked) || plain[0].CallsTools || !checked[0].CallsTools {
		t.Fatalf("plain=%t checked=%t", editChecks(plain), editChecks(checked))
	}
	schema, _ := json.Marshal(checked[0].Parameters)
	for _, want := range []string{`"check":{"description":"Shell command that checks the result`, `"delete":{"description":"Remove the file instead of editing it`} {
		if !strings.Contains(string(schema), want) {
			t.Fatalf("schema lacks %s: %s", want, schema)
		}
	}
	if original, _ := json.Marshal(plain[0].Parameters); strings.Contains(string(original), "check") || strings.Contains(string(original), "delete") {
		t.Fatalf("the shared schema changed: %s", original)
	}
	if want := "Edit files. Remove a file in the same call with `delete`.\nPass `check` to run the formatter and the tests in this call instead of a separate `exec` call."; checked[0].Description != want {
		t.Fatalf("description = %q", checked[0].Description)
	}
	// Without exec there is nothing to run a check with.
	if alone := withEditCheck(plain[:1]); editChecks(alone) {
		t.Fatal("edit offers a check without exec")
	}

	// Outside a model's call there is no toolbox, and nothing changes before that is known.
	if _, err := checked[0].Execute(t.Context(), map[string]any{"check": "go test ./..."}); err == nil || !strings.Contains(err.Error(), "(no files changed)") || applied != 0 {
		t.Fatalf("check without a toolbox: applied=%d err=%v", applied, err)
	}
	if _, err := checked[0].Execute(t.Context(), map[string]any{"check": []any{"go", "test"}}); err == nil || !strings.Contains(err.Error(), "check must be a string (no files changed)") || applied != 0 {
		t.Fatalf("check of another type: applied=%d err=%v", applied, err)
	}
	if result, err := checked[0].Execute(t.Context(), map[string]any{"check": "  "}); err != nil || result.Content.Text() != "Applied 1 edit across 1 file." || applied != 1 {
		t.Fatalf("blank check: %q %v", result.Content.Text(), err)
	}
}

type editCheckRequest struct {
	Instructions string            `json:"instructions"`
	Tools        json.RawMessage   `json:"tools"`
	Input        []json.RawMessage `json:"input"`
}

// editCheckSession answers each lead request with the next call, then with a final message.
func editCheckSession(t *testing.T, ui *reviewUI, calls ...map[string]any) (*Agent, string, func() []editCheckRequest) {
	t.Helper()
	ws := newOptionsTestWorkspace(t)
	for name, content := range map[string]string{"notes.txt": "one\n", "old.txt": "gone\n"} {
		writeInstructions(t, filepath.Join(ws.RootPath, filepath.FromSlash(name)), content)
	}
	var mu sync.Mutex
	var requests []editCheckRequest
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request editCheckRequest
		// The reviewer sends its input as one string; it is unavailable here, so approval falls to the user.
		if r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&request) != nil {
			http.Error(w, `{"error":{"message":"no reviewer"}}`, http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, request)
		n := len(requests)
		mu.Unlock()
		var output any = map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}
		if n <= len(calls) {
			arguments, _ := json.Marshal(calls[n-1]["arguments"])
			output = map[string]any{"type": "function_call", "status": "completed", "call_id": fmt.Sprintf("call-%d", n), "name": calls[n-1]["name"], "arguments": string(arguments)}
		}
		event, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{output}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", event)
	}))
	t.Cleanup(provider.Close)
	t.Setenv("WINGMAN_URL", provider.URL)
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConfirmUnphased = false
	var a *Agent
	if ui != nil {
		a = New(ws, cfg, ui)
	} else {
		a = New(ws, cfg, nil)
	}
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return a, id, func() []editCheckRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]editCheckRequest{}, requests...)
	}
}

func sendEditCheck(t *testing.T, a *Agent, id, prompt string) {
	t.Helper()
	stream, err := a.Send(t.Context(), id, []harness.Content{{Text: prompt}})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// lastOutput is the result of the most recent tool call in a request.
func lastOutput(t *testing.T, request editCheckRequest) string {
	t.Helper()
	var output string
	for _, raw := range request.Input {
		var item struct {
			Type   string `json:"type"`
			Output string `json:"output"`
		}
		if json.Unmarshal(raw, &item) == nil && item.Type == "function_call_output" {
			output = item.Output
		}
	}
	return output
}

var editCheckReads = map[string]any{"name": "read", "arguments": map[string]any{"file_path": "notes.txt"}}

func editCheckCall(check string) map[string]any {
	return map[string]any{"name": "edit", "arguments": map[string]any{
		"check": check,
		"edits": []any{
			map[string]any{"file_path": "notes.txt", "old_string": "one", "new_string": "two"},
			map[string]any{"file_path": "old.txt", "old_string": "", "new_string": "", "delete": true},
		},
	}}
}

const editCheckGuidance = "in `check` so the change and its check take one call"

func TestEditCheckRunsInTheSameCallE2E(t *testing.T) {
	a, id, requests := editCheckSession(t, nil, editCheckReads, editCheckCall("echo checked-ok"))
	sendEditCheck(t, a, id, "change the notes")
	sent := requests()
	if len(sent) != 3 {
		t.Fatalf("requests=%d, want 3", len(sent))
	}
	if !strings.Contains(sent[0].Instructions, editCheckGuidance) || strings.Contains(sent[0].Instructions, "Remove files with `delete`, naming each one.") {
		t.Fatal("the instructions do not describe the check")
	}
	if !strings.Contains(string(sent[0].Tools), `"check":{"description":"Shell command that checks the result`) {
		t.Fatalf("edit offers no check: %s", sent[0].Tools)
	}
	output := lastOutput(t, sent[2])
	for _, want := range []string{"Applied 2 edits across 2 files.", "\n\nCheck `echo checked-ok`:\n", "checked-ok", "Command completed"} {
		if !strings.Contains(output, want) {
			t.Fatalf("result lacks %q: %q", want, output)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(a.workspace.RootPath, "notes.txt")); string(data) != "two\n" {
		t.Fatalf("notes.txt = %q", data)
	}
	if _, err := os.Stat(filepath.Join(a.workspace.RootPath, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("old.txt was not removed: %v", err)
	}
	// The review holds the edit and the check that followed it.
	reviews, err := a.TurnReviews(t.Context(), id)
	if err != nil || len(reviews) != 1 {
		t.Fatalf("reviews = %+v, %v", reviews, err)
	}
	review := reviews[0]
	if len(review.Files) != 2 || len(review.Checks) != 1 || review.Checks[0].Command != "echo checked-ok" || review.Validation != "passed" {
		t.Fatalf("review = %+v", review)
	}
}

func TestEditCheckRunsFromAScriptE2E(t *testing.T) {
	script := `result = await edit(edits=[{"file_path": "notes.txt", "old_string": "one", "new_string": "two"}], check="echo checked-ok")
result`
	a, id, requests := editCheckSession(t, nil, editCheckReads, map[string]any{"name": "code", "arguments": map[string]any{"code": script}})
	sendEditCheck(t, a, id, "change the notes")
	sent := requests()
	if len(sent) != 3 {
		t.Fatalf("requests=%d, want 3", len(sent))
	}
	output := lastOutput(t, sent[2])
	for _, want := range []string{"Applied 1 edit across 1 file.", "Check `echo checked-ok`:", "checked-ok", "Command completed"} {
		if !strings.Contains(output, want) {
			t.Fatalf("result lacks %q: %q", want, output)
		}
	}
	reviews, err := a.TurnReviews(t.Context(), id)
	if err != nil || len(reviews) != 1 {
		t.Fatalf("reviews = %+v, %v", reviews, err)
	}
	if review := reviews[0]; len(review.Files) != 1 || len(review.Checks) != 1 || review.Validation != "passed" {
		t.Fatalf("review = %+v", review)
	}
}

func TestEditCheckNeedsTheApprovalExecNeedsE2E(t *testing.T) {
	ui := &reviewUI{decline: true}
	// Discarding work across the repository is reviewed even inside the sandbox.
	a, id, requests := editCheckSession(t, ui, editCheckReads, editCheckCall("git reset --hard"))
	sendEditCheck(t, a, id, "change the notes")
	sent := requests()
	if len(sent) != 3 {
		t.Fatalf("requests=%d, want 3", len(sent))
	}
	ui.mu.Lock()
	confirms := append([]string{}, ui.confirms...)
	ui.mu.Unlock()
	if len(confirms) != 1 || !strings.Contains(confirms[0], "git reset --hard") {
		t.Fatalf("confirms = %q", confirms)
	}
	// The edits stay applied and the result says the command did not run.
	output := lastOutput(t, sent[2])
	if !strings.Contains(output, "Applied 2 edits across 2 files.") || !strings.HasSuffix(output, "\n\nCheck `git reset --hard`:\nerror: command execution denied by user") {
		t.Fatalf("result = %q", output)
	}
	if data, _ := os.ReadFile(filepath.Join(a.workspace.RootPath, "notes.txt")); string(data) != "two\n" {
		t.Fatalf("notes.txt = %q", data)
	}
}

func TestEditCheckIsBlockedWithItsEditInPlanModeE2E(t *testing.T) {
	a, id, requests := editCheckSession(t, nil, editCheckReads, editCheckCall("echo checked-ok > ran.txt"))
	if err := a.SetMode(t.Context(), id, "plan"); err != nil {
		t.Fatal(err)
	}
	sendEditCheck(t, a, id, "change the notes")
	sent := requests()
	if len(sent) != 3 {
		t.Fatalf("requests=%d, want 3", len(sent))
	}
	if output := lastOutput(t, sent[2]); !strings.Contains(output, "plan mode only allows read-only tool calls") || strings.Contains(output, "Check `") {
		t.Fatalf("result = %q", output)
	}
	if data, _ := os.ReadFile(filepath.Join(a.workspace.RootPath, "notes.txt")); string(data) != "one\n" {
		t.Fatalf("notes.txt = %q", data)
	}
	if _, err := os.Stat(filepath.Join(a.workspace.RootPath, "ran.txt")); !os.IsNotExist(err) {
		t.Fatalf("the check ran in Plan mode: %v", err)
	}
}

func TestEditCheckIsTheLeadAgentsOnlyE2E(t *testing.T) {
	a, id, requests := editCheckSession(t, nil)
	sendEditCheck(t, a, id, "hello")
	sent := requests()
	if len(sent) != 1 {
		t.Fatalf("requests=%d, want 1", len(sent))
	}
	if !strings.Contains(string(sent[0].Tools), `"check":{"description":"Shell command that checks the result`) || !strings.Contains(sent[0].Instructions, editCheckGuidance) {
		t.Fatal("the lead agent's edit takes no check, or its prompt does not say so")
	}
	if strings.Contains(sent[0].Instructions, "Remove files with `delete`, naming each one.") {
		t.Fatal("the lead agent is told to delete in a separate call")
	}
	// A subagent keeps the plain edit.
	s := a.session(id)
	if context := s.subagentContext(s.subagentFilterTools(s.catalogTools())); strings.Contains(context, editCheckGuidance) || !strings.Contains(context, "Remove files with `delete`, naming each one.") {
		t.Fatal("the subagent context describes a check its edit does not take")
	}
}
