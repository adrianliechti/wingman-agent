package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

func TestReviewSkillUsesCurrentSession(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws.RootPath, "calc.go"), []byte("package calc\nfunc Div(a, b int) int { return a / b }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var bodies []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()

		var output any
		if n == 1 {
			output = map[string]any{
				"type": "function_call", "status": "completed", "call_id": "rev-read-1",
				"name": "read", "arguments": `{"file_path":"calc.go"}`,
			}
		} else {
			output = map[string]any{
				"type": "message", "role": "assistant",
				"content": []any{map[string]any{
					"type": "output_text",
					"text": "[P1] `calc.go:2` — Div panics when b is zero.",
				}},
			}
		}
		event, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{output}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 3, "total_tokens": 13}}})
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
	cfg.Model = func() string { return "inkling-2-mini" }
	cfg.Effort = func() string { return "none" }
	cfg.ComplexModel = "thinkingmachines/Inkling-2-Small"
	a := New(ws, cfg, nil)
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	stream, err := a.Send(t.Context(), id, []harness.Content{{Text: "/review focus on arithmetic panics"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Send(t.Context(), id, []harness.Content{{Text: "another turn"}}); !errors.Is(err, harness.ErrTurnInProgress) {
		t.Fatalf("review did not reserve the session: %v", err)
	}
	var streamed strings.Builder
	for msg, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range msg.Content {
			streamed.WriteString(c.Text)
		}
	}
	if !strings.Contains(streamed.String(), "[P1] `calc.go:2`") {
		t.Fatalf("unexpected review output: %s", streamed.String())
	}

	if usage := a.Usage(id); usage.InputTokens != 20 || usage.OutputTokens != 6 {
		t.Fatalf("review usage lost: %+v", usage)
	}

	mu.Lock()
	firstReq := bodies[0]
	mu.Unlock()
	var request struct {
		Model string
	}
	if err := json.Unmarshal([]byte(firstReq), &request); err != nil {
		t.Fatal(err)
	}
	if request.Model != cfg.Model() {
		t.Errorf("review switched models from %q to %q", cfg.Model(), request.Model)
	}
	if !strings.Contains(firstReq, "references/security.md") || !strings.Contains(firstReq, "focus on arithmetic panics") {
		t.Fatal("review skill or focus missing from the request")
	}
	if !strings.Contains(firstReq, `"name":"edit"`) {
		t.Fatal("review did not retain the session's tools")
	}
	for _, m := range a.Messages(id) {
		for _, c := range m.Content {
			if c.ToolCall != nil && c.ToolCall.Name == "read" {
				return
			}
		}
	}
	t.Fatal("review tool call missing from session history")
}

func TestExplicitSkillExpansion(t *testing.T) {
	a := &Agent{workspace: newOptionsTestWorkspace(t)}
	for _, prefix := range []string{"/", "$"} {
		prompt := prefix + "review triage report.json"
		input, err := a.attachSkills([]harness.Content{{Text: prompt}})
		if err != nil || len(input) != 2 || !input[1].Hidden || !strings.Contains(input[1].Text, "triage report.json") || !strings.Contains(input[1].Text, "references/triage.md") {
			t.Fatalf("missing review instructions for %s: %v", prompt, err)
		}
		for _, hidden := range []bool{true, false} {
			input[1].Hidden = hidden
			next, err := a.attachSkills(input)
			if err != nil || len(next) != 2 {
				t.Fatalf("duplicate review instructions for %s, hidden=%t: %v", prompt, hidden, err)
			}
		}
	}
	input, err := a.attachSkills([]harness.Content{
		{Text: "/review"},
		{Text: `<skill-instructions skill="example">quoted example</skill-instructions>`},
	})
	if err != nil || len(input) != 3 || !input[2].Hidden {
		t.Fatalf("quoted XML suppressed skill expansion: %+v, err = %v", input, err)
	}
	for _, item := range []harness.Content{
		{Text: "/review", Hidden: true},
		{Text: "please review this"},
		{Text: "/security-review"},
	} {
		if input, err := a.attachSkills([]harness.Content{item}); err != nil || len(input) != 1 {
			t.Fatalf("unexpected skill expansion for %q: %v", item.Text, err)
		}
	}
}

func TestReviewHonorsProjectSkill(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	writeInstructions(t, filepath.Join(ws.RootPath, ".wingman", "skills", "review", "SKILL.md"), `---
name: review
description: Local review
---
Use the project checklist for $ARGUMENTS.`)
	a := &Agent{workspace: ws}
	input, err := a.attachSkills([]harness.Content{{Text: "/review main"}})
	if err != nil || len(input) != 2 || !strings.Contains(input[1].Text, "Use the project checklist for main.") {
		t.Fatalf("review override = %+v, error = %v", input, err)
	}
}

func TestSlashReviewCancelBeforeConsumption(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	a := New(ws, cfg, nil)
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := a.Send(t.Context(), id, []harness.Content{{Text: "/review"}})
	if err != nil {
		t.Fatal(err)
	}
	a.Cancel(id)
	var got error
	for _, err := range stream {
		got = errors.Join(got, err)
	}
	if !errors.Is(got, context.Canceled) {
		t.Fatalf("cancel did not reach reviewer: %v", got)
	}
}
