package harness

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestToolboxRunsNestedCallsUnderHooks(t *testing.T) {
	large := strings.Repeat("x", 4*maxInlineToolResultBytes)
	var mu sync.Mutex
	var hooked, progressed []string
	var nestedToolbox tool.Toolbox = unset{}
	var approving tool.ToolCall

	tools := []tool.Tool{
		{Name: "outer", Composite: true, Execute: func(ctx context.Context, _ map[string]any) (tool.Result, error) {
			box := tool.ToolboxFromContext(ctx)
			var names []string
			for _, peer := range box.Tools() {
				names = append(names, peer.Name)
			}
			inner := box.Call(ctx, "inner", map[string]any{"n": 1})
			blocked := box.Call(ctx, "blocked", nil)
			self := box.Call(ctx, "outer", nil)
			missing := box.Call(ctx, "nope", nil)
			asked := box.Call(ctx, "ask", nil)
			return tool.Text(strings.Join([]string{
				strings.Join(names, ","),
				// The nested result arrives whole; only the caller's is bounded.
				map[bool]string{true: "whole", false: "cut"}[inner.Content.Text() == large],
				blocked.Content.Text(), self.Content.Text(), missing.Content.Text(), asked.Content.Text(),
			}, "|")), nil
		}},
		{Name: "inner", Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
			nestedToolbox = tool.ToolboxFromContext(ctx)
			// What an approval raised here is judged by: this call, not the caller's.
			approving, _ = hook.ToolCallFromContext(ctx)
			if report := tool.Progress(ctx); report != nil {
				report("inner working")
			}
			return tool.Text(large), nil
		}},
		{Name: "blocked", Execute: func(context.Context, map[string]any) (tool.Result, error) {
			t.Error("a call the hook blocked ran")
			return tool.Text("ran"), nil
		}},
		// Answered by someone watching the conversation, who never sees a nested call.
		{Name: "ask", Interactive: true, Execute: func(context.Context, map[string]any) (tool.Result, error) {
			t.Error("an interactive tool ran nested")
			return tool.Text("ran"), nil
		}},
	}
	a := &Agent{Config: &Config{Hooks: hook.Hooks{
		PreToolUse: []hook.PreToolUse{func(_ context.Context, call tool.ToolCall) (hook.PreToolUseOutcome, error) {
			mu.Lock()
			hooked = append(hooked, call.ID+":"+call.Name+":"+call.Args)
			mu.Unlock()
			return hook.PreToolUseOutcome{Outcome: hook.Outcome{Block: call.Name == "blocked", Reason: "not allowed"}}, nil
		}},
		TransformToolResult: []hook.TransformToolResult{func(_ context.Context, call tool.ToolCall, content string) (string, error) {
			if strings.Contains(call.ID, ".") {
				t.Errorf("transformed the nested result of %s", call.Name)
			}
			return content, nil
		}},
	}}}
	ctx := tool.WithProgressSink(t.Context(), func(_ context.Context, callID, text string) {
		progressed = append(progressed, callID+":"+text)
	})

	result := a.runSingleToolCall(ctx, ToolCall{ID: "c1", Name: "outer", Args: `{}`}, tools)
	want := "inner,blocked|whole|error: not allowed|error: outer cannot call itself|error: unknown tool nope|error: ask can only be called directly"
	if result.IsError || result.Content.Text() != want {
		t.Fatalf("result = %q", result.Content.Text())
	}
	if got := strings.Join(hooked, " "); got != `c1:outer:{} c1.1:inner:{"n":1} c1.2:blocked:{} c1.3:nope:{}` {
		t.Fatalf("hooked = %s", got)
	}
	// A nested call reports under its caller and cannot nest further.
	if len(progressed) != 1 || progressed[0] != "c1:inner working" {
		t.Fatalf("progress = %v", progressed)
	}
	if nestedToolbox != nil {
		t.Fatalf("nested call got a toolbox: %v", nestedToolbox)
	}
	if approving.ID != "c1.1" || approving.Name != "inner" || approving.Args != `{"n":1}` {
		t.Fatalf("approval context = %+v", approving)
	}
	// Nested calls leave no trace in the conversation.
	for _, event := range a.Events {
		if event.Tool != nil && event.Tool.Name != "outer" {
			t.Fatalf("recorded nested call: %+v", event.Tool)
		}
	}

	// Only a composite tool is handed the others.
	nestedToolbox = unset{}
	if plain := a.runSingleToolCall(ctx, ToolCall{ID: "c2", Name: "inner", Args: `{}`}, tools); plain.IsError || nestedToolbox != nil {
		t.Fatalf("a plain tool got a toolbox: %v", nestedToolbox)
	}
}

type unset struct{ tool.Toolbox }

func TestNestedHookContextReachesTheModelWithTheCaller(t *testing.T) {
	var inner string
	tools := []tool.Tool{
		{Name: "outer", Composite: true, Execute: func(ctx context.Context, _ map[string]any) (tool.Result, error) {
			inner = tool.ToolboxFromContext(ctx).Call(ctx, "inner", nil).Content.Text()
			return tool.Text("done"), nil
		}},
		{Name: "inner", Execute: func(context.Context, map[string]any) (tool.Result, error) {
			return tool.Text(`{"ok":true}`), nil
		}},
	}
	a := &Agent{Config: &Config{Hooks: hook.Hooks{
		PostToolUse: []hook.PostToolUse{func(_ context.Context, call tool.ToolCall, _ string) (hook.Outcome, error) {
			return hook.Outcome{AdditionalContext: []string{"checked " + call.Name}}, nil
		}},
	}}}

	result := a.runSingleToolCall(t.Context(), ToolCall{ID: "c1", Name: "outer", Args: `{}`}, tools)
	// The calling tool parses what it gets; the context goes with its own result.
	if inner != `{"ok":true}` {
		t.Fatalf("nested result = %q", inner)
	}
	if want := "done\n\n<hook-context>\nchecked inner\n\nchecked outer\n</hook-context>"; result.Content.Text() != want {
		t.Fatalf("result = %q", result.Content.Text())
	}
}

func TestAToolThatActsItselfCanCallOthers(t *testing.T) {
	var mu sync.Mutex
	var hooked []string
	var verifyToolbox tool.Toolbox = unset{}
	tools := []tool.Tool{
		{Name: "change", CallsTools: true, Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
			text := "changed"
			if verify, _ := args["verify"].(bool); verify {
				box := tool.ToolboxFromContext(ctx)
				text += "|" + box.Call(ctx, "verify", nil).Content.Text() + "|" + box.Call(ctx, "change", nil).Content.Text()
			}
			return tool.Result{Content: tool.TextContent(text), Metadata: map[string]any{"own": true}}, nil
		}},
		{Name: "verify", Execute: func(ctx context.Context, _ map[string]any) (tool.Result, error) {
			verifyToolbox = tool.ToolboxFromContext(ctx)
			return tool.Text("verified"), nil
		}},
		{Name: "script", Composite: true, Execute: func(ctx context.Context, _ map[string]any) (tool.Result, error) {
			return tool.Text(tool.ToolboxFromContext(ctx).Call(ctx, "change", map[string]any{"verify": true}).Content.Text()), nil
		}},
	}
	a := &Agent{Config: &Config{Hooks: hook.Hooks{
		PreToolUse: []hook.PreToolUse{func(_ context.Context, call tool.ToolCall) (hook.PreToolUseOutcome, error) {
			mu.Lock()
			hooked = append(hooked, call.ID+":"+call.Name)
			mu.Unlock()
			return hook.PreToolUseOutcome{}, nil
		}},
		PostToolUse: []hook.PostToolUse{func(_ context.Context, call tool.ToolCall, _ string) (hook.Outcome, error) {
			if call.Name != "verify" {
				return hook.Outcome{}, nil
			}
			return hook.Outcome{AdditionalContext: []string{"noted " + call.ID}}, nil
		}},
	}}}
	const done = "changed|verified|error: change cannot call itself"

	// Called by the model, its call passes the hooks and is recorded with its own metadata.
	direct := a.runSingleToolCall(t.Context(), ToolCall{ID: "c1", Name: "change", Args: `{"verify":true}`}, tools)
	if want := done + "\n\n<hook-context>\nnoted c1.1\n</hook-context>"; direct.IsError || direct.Content.Text() != want {
		t.Fatalf("direct = %q", direct.Content.Text())
	}
	calls, _ := direct.Metadata[NestedResultsMetadata].([]NestedToolResult)
	if len(calls) != 1 || calls[0].Name != "verify" || direct.Metadata["own"] != true {
		t.Fatalf("direct metadata = %+v", direct.Metadata)
	}
	// One that calls nothing keeps the result it had before it could.
	if plain := a.runSingleToolCall(t.Context(), ToolCall{ID: "c2", Name: "change", Args: `{}`}, tools); plain.Content.Text() != "changed" || len(plain.Metadata) != 1 {
		t.Fatalf("without a call = %q %+v", plain.Content.Text(), plain.Metadata)
	}
	// Inside a composite tool it still reaches the others, and what it calls cannot.
	nested := a.runSingleToolCall(t.Context(), ToolCall{ID: "c3", Name: "script", Args: `{}`}, tools)
	if want := done + "\n\n<hook-context>\nnoted c3.1.1\n</hook-context>"; nested.IsError || nested.Content.Text() != want {
		t.Fatalf("nested = %q", nested.Content.Text())
	}
	if verifyToolbox != nil {
		t.Fatalf("its call got a toolbox: %v", verifyToolbox)
	}
	if got, want := strings.Join(hooked, " "), "c1:change c1.1:verify c2:change c3:script c3.1:change c3.1.1:verify"; got != want {
		t.Fatalf("hooked = %s", got)
	}
}
