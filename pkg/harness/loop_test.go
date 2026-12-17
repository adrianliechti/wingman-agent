package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"

	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func loopTestToolOutput(id string) string {
	return fmt.Sprintf(`{"type":"function_call","id":"fc_%s","call_id":"call_%s","name":"probe","arguments":"{}","status":"completed"}`, id, id)
}

func TestSendCancellationStopsRemainingTools(t *testing.T) {
	for _, effect := range []tool.Effect{tool.EffectMutates, tool.EffectReadOnly} {
		t.Run(string(effect), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			requests := 0
			client := streamingTestClient(func(*http.Request) string {
				requests++
				return phaseTestResponse(false, loopTestToolOutput("first"), loopTestToolOutput("second"))
			})
			var executions atomic.Int64
			a := &Agent{Config: &Config{
				client: &client, MaxTurns: 2, MaxParallelTools: 1,
				Tools: func() []tool.Tool {
					return []tool.Tool{{Name: "probe", Effect: tool.StaticEffect(effect), Execute: func(context.Context, map[string]any) (tool.Result, error) {
						executions.Add(1)
						cancel()
						return tool.Text("done"), nil
					}}}
				},
			}}
			stream, err := a.Send(ctx, []Content{{Text: "run both tools"}})
			if err != nil {
				t.Fatal(err)
			}
			var turnErr error
			for _, err := range stream {
				turnErr = errors.Join(turnErr, err)
			}
			if !errors.Is(turnErr, context.Canceled) || executions.Load() != 1 || requests != 1 {
				t.Fatalf("error=%v executions=%d requests=%d; expected cancellation after the first tool", turnErr, executions.Load(), requests)
			}
			terminal := a.Events[len(a.Events)-1]
			if terminal.Type != EventTurnTerminal || terminal.Terminal.Status != RuntimeInterrupted || a.Running() {
				t.Fatalf("turn did not finish interrupted: %+v", terminal)
			}
		})
	}
}

func TestProcessToolCallsCancellationDuringNotification(t *testing.T) {
	a := &Agent{Config: &Config{}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	executions := 0
	err := a.processToolCalls(ctx, []ToolCall{{ID: "call", Name: "probe"}}, []tool.Tool{{
		Name: "probe",
		Execute: func(context.Context, map[string]any) (tool.Result, error) {
			executions++
			return tool.Text("done"), nil
		},
	}}, func(Message, error) bool {
		cancel()
		return true
	})
	if !errors.Is(err, context.Canceled) || executions != 0 {
		t.Fatalf("error=%v executions=%d; executor started after cancellation", err, executions)
	}
}

func TestSendConsumesInputAcceptedDuringStopHook(t *testing.T) {
	for _, block := range []bool{false, true} {
		t.Run(fmt.Sprintf("block=%t", block), func(t *testing.T) {
			requests := 0
			client := streamingTestClient(func(r *http.Request) string {
				requests++
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				if requests == 2 && (!strings.Contains(string(body), "queued prompt") || !strings.Contains(string(body), "hook guidance")) {
					t.Errorf("next request omitted the accepted input or its hook context: %s", body)
				}
				return phaseTestResponse(false, commentaryOutput, finalAnswerOutput)
			})
			a := &Agent{Config: &Config{client: &client, MaxTurns: 3}}
			var prompts []string
			a.Hooks.UserPromptSubmit = []hook.UserPromptSubmit{func(_ context.Context, prompt string) (hook.Outcome, error) {
				prompts = append(prompts, prompt)
				return hook.Outcome{AdditionalContext: []string{"hook guidance"}}, nil
			}}
			stopHooks := 0
			a.Hooks.Stop = []hook.Stop{func(_ context.Context, last string, active bool) (hook.Outcome, error) {
				stopHooks++
				if last != "Checked and fixed." || active != (block && stopHooks > 1) {
					t.Errorf("Stop hook received last=%q active=%t", last, active)
				}
				if stopHooks == 1 {
					if !a.QueueInputWithID([]Content{{Text: "queued prompt"}}, "steer-id") {
						t.Error("input during Stop hook was rejected")
					}
					return hook.Outcome{Block: block}, nil
				}
				return hook.Outcome{}, nil
			}}
			a.Recorder = EventRecorderFunc(func(events []RuntimeEvent) error {
				for _, event := range events {
					if event.Type == EventTurnTerminal && a.QueueInput([]Content{{Text: "too late"}}) {
						t.Error("accepted input after the final queue check")
					}
				}
				return nil
			})
			stream, err := a.Send(t.Context(), []Content{{Text: "original prompt"}})
			if err != nil {
				t.Fatal(err)
			}
			for _, err := range stream {
				if err != nil {
					t.Fatal(err)
				}
			}
			if requests != 2 || stopHooks != 2 || !slices.Equal(prompts, []string{"original prompt", "queued prompt"}) {
				t.Fatalf("requests=%d Stop hooks=%d prompts=%v", requests, stopHooks, prompts)
			}
			if !slices.ContainsFunc(a.Messages, func(m Message) bool { return m.InputID == "steer-id" }) {
				t.Error("queued input identity was lost")
			}
		})
	}
}

func TestSendSubagentStopSharesTurnLimits(t *testing.T) {
	for _, child := range []bool{false, true} {
		t.Run(fmt.Sprintf("child=%t", child), func(t *testing.T) {
			requests := 0
			client := streamingTestClient(func(*http.Request) string {
				requests++
				return phaseTestResponse(false, finalAnswerOutput)
			})
			a := &Agent{Config: &Config{client: &client, MaxTurns: 2}}
			stops, childStops := 0, 0
			a.Hooks.Stop = []hook.Stop{func(_ context.Context, _ string, active bool) (hook.Outcome, error) {
				stops++
				if active != (stops > 1) {
					t.Errorf("Stop active=%t on call %d", active, stops)
				}
				return hook.Outcome{Block: stops == 1}, nil
			}}
			a.Hooks.SubagentStop = []hook.SubagentStop{func(ctx context.Context, id, typ, _ string, active bool) (hook.Outcome, error) {
				childStops++
				if stops != 2 || !active || id != "child" || typ != "general-purpose" || hook.RuntimeFromContext(ctx).TurnID == "" {
					t.Errorf("SubagentStop ran outside the child's completion boundary: stops=%d active=%t id=%s type=%s", stops, active, id, typ)
				}
				return hook.Outcome{Block: true, Reason: "another pass"}, nil
			}}
			ctx := t.Context()
			if child {
				ctx = hook.WithRuntime(ctx, hook.Runtime{AgentID: "child", AgentType: "general-purpose"})
			}
			stream, err := a.Send(ctx, []Content{{Text: "work"}})
			if err != nil {
				t.Fatal(err)
			}
			var runErr error
			for _, err := range stream {
				runErr = errors.Join(runErr, err)
			}
			if requests != 2 || (child && (!errors.Is(runErr, ErrMaxTurnsExceeded) || childStops != 1)) || (!child && (runErr != nil || childStops != 0)) {
				t.Fatalf("requests=%d childStops=%d error=%v", requests, childStops, runErr)
			}
		})
	}
}

func TestSendQueuedPromptHooksAlsoApplyDuringCleanup(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupt=%t", interrupt), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			requests := 0
			modelID := "first-model"
			client := streamingTestClient(func(*http.Request) string {
				requests++
				modelID = "next-model"
				return phaseTestResponse(false, finalAnswerOutput)
			})
			a := &Agent{Config: &Config{client: &client, MaxTurns: 2}}
			a.Model = func() string { return modelID }
			var prompts []string
			a.Hooks.UserPromptSubmit = []hook.UserPromptSubmit{func(ctx context.Context, prompt string) (hook.Outcome, error) {
				prompts = append(prompts, prompt)
				if got := hook.RuntimeFromContext(ctx).Model; got != modelID {
					t.Errorf("prompt %q used stale model %q, want %q", prompt, got, modelID)
				}
				if prompt == "blocked prompt" {
					return hook.Outcome{Block: true, Reason: "blocked by test hook"}, nil
				}
				return hook.Outcome{AdditionalContext: []string{"hook guidance"}}, nil
			}}
			ctx = WithStreamEventHandlers(ctx, StreamEventHandlers{Commit: func() {
				for _, content := range []Content{{Text: "blocked prompt"}, {Text: "allowed prompt"}, {Text: "background notice", Hidden: true}} {
					if !a.QueueInput([]Content{content}) {
						t.Error("input was not accepted")
					}
				}
				if interrupt {
					cancel()
				}
			}})
			stream, err := a.Send(ctx, []Content{{Text: "original prompt"}})
			if err != nil {
				t.Fatal(err)
			}
			var turnErr error
			for _, err := range stream {
				turnErr = errors.Join(turnErr, err)
			}
			if turnErr == nil || !strings.Contains(turnErr.Error(), "blocked by test hook") || requests != 1 {
				t.Fatalf("error=%v requests=%d; expected prompt rejection before another request", turnErr, requests)
			}
			if interrupt && !errors.Is(turnErr, context.Canceled) {
				t.Fatalf("cancellation was lost: %v", turnErr)
			}
			if !slices.Equal(prompts, []string{"original prompt", "blocked prompt", "allowed prompt"}) {
				t.Fatalf("prompt hooks = %v; hidden notices must not invoke user hooks", prompts)
			}
			for _, messages := range [][]Message{a.Messages, a.requestMessages()} {
				var retained []string
				for _, message := range messages {
					retained = append(retained, contentText(message.Content))
				}
				if slices.Contains(retained, "blocked prompt") || !slices.Contains(retained, "allowed prompt") || !slices.Contains(retained, "background notice") {
					t.Fatalf("retained input after rejection = %v", retained)
				}
			}
		})
	}
}

func TestSendContentFilterStopsToolsAndAutomaticContinuation(t *testing.T) {
	for _, steer := range []bool{false, true} {
		t.Run(fmt.Sprintf("steer=%t", steer), func(t *testing.T) {
			requests, executions, stopHooks := 0, 0, 0
			client := streamingTestClient(func(*http.Request) string {
				requests++
				if requests > 1 {
					return phaseTestResponse(false, finalAnswerOutput)
				}
				stream := phaseTestResponse(false, loopTestToolOutput("filtered"))
				stream = strings.ReplaceAll(stream, "response.completed", "response.incomplete")
				return strings.ReplaceAll(stream, `"response":{`, `"response":{"incomplete_details":{"reason":"content_filter"},`)
			})
			a := &Agent{Config: &Config{
				client: &client, MaxTurns: 2,
				Tools: func() []tool.Tool {
					return []tool.Tool{{Name: "probe", Execute: func(context.Context, map[string]any) (tool.Result, error) {
						executions++
						return tool.Text("done"), nil
					}}}
				},
				Hooks: hook.Hooks{Stop: []hook.Stop{func(context.Context, string, bool) (hook.Outcome, error) {
					stopHooks++
					return hook.Outcome{Block: requests == 1}, nil
				}}},
			}}
			ctx := WithStreamEventHandlers(t.Context(), StreamEventHandlers{Commit: func() {
				if steer && requests == 1 && !a.QueueInput([]Content{{Text: "new user direction"}}) {
					t.Error("new user input was rejected")
				}
			}})
			stream, err := a.Send(ctx, []Content{{Text: "start"}})
			if err != nil {
				t.Fatal(err)
			}
			for _, err := range stream {
				if err != nil {
					t.Fatal(err)
				}
			}
			wantRequests := 1
			if steer {
				wantRequests++
			}
			if requests != wantRequests || executions != 0 || stopHooks != wantRequests-1 {
				t.Fatalf("requests=%d executions=%d Stop hooks=%d; filtered output must not drive more work", requests, executions, stopHooks)
			}
		})
	}
}

func TestSendDoesNotCompactAfterReachingTurnLimit(t *testing.T) {
	requests, compactions := 0, 0
	client := streamingTestClient(func(*http.Request) string {
		requests++
		return strings.ReplaceAll(phaseTestResponse(false, finalAnswerOutput), `"input_tokens":1`, `"input_tokens":95`)
	})
	a := &Agent{Config: &Config{
		client: &client, MaxTurns: 1, ContextWindow: 100, ReserveTokens: 10,
		Hooks: hook.Hooks{
			Stop: []hook.Stop{func(context.Context, string, bool) (hook.Outcome, error) {
				return hook.Outcome{Block: true}, nil
			}},
			PreCompact: []hook.PreCompact{func(context.Context, string) (hook.Outcome, error) {
				compactions++
				return hook.Outcome{}, nil
			}},
		},
	}}
	stream, err := a.Send(t.Context(), []Content{{Text: "start"}})
	if err != nil {
		t.Fatal(err)
	}
	var turnErr error
	for _, err := range stream {
		turnErr = errors.Join(turnErr, err)
	}
	if a.compactionOvershoot("", a.ContextStats().CurrentTokens) <= 0 {
		t.Fatal("test never reached compaction pressure")
	}
	if !errors.Is(turnErr, ErrMaxTurnsExceeded) || requests != 1 || compactions != 0 {
		t.Fatalf("error=%v requests=%d compactions=%d", turnErr, requests, compactions)
	}
}

func TestSteeringBeforeAnyOutputTellsTheModelItWasInterrupted(t *testing.T) {
	for _, tc := range []struct{ name, firstEvent, kept string }{
		{"while thinking", `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","summary_index":0,"delta":"Planning the handler"}`, ""},
		{"while answering", `{"type":"response.output_text.delta","item_id":"msg_partial","content_index":0,"delta":"Starting initial approach..."}`, "Starting initial approach..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			var secondReqBody string
			httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				header := http.Header{"Content-Type": []string{"text/event-stream"}}
				if requests.Add(1) == 1 {
					pr, pw := io.Pipe()
					go func() {
						defer pw.Close()
						_, _ = io.WriteString(pw, "data: "+tc.firstEvent+"\n\n")
						<-r.Context().Done()
					}()
					return &http.Response{StatusCode: http.StatusOK, Header: header, Body: pr, Request: r}, nil
				}
				raw, _ := io.ReadAll(r.Body)
				secondReqBody = string(raw)
				return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(phaseTestResponse(false, finalAnswerOutput))), Request: r}, nil
			})}
			client := openai.NewClient(option.WithBaseURL("https://agent.test"), option.WithAPIKey("test"), option.WithHTTPClient(httpClient))

			a := &Agent{Config: &Config{client: &client, MaxTurns: 1}}
			stream, err := a.Send(t.Context(), []Content{{Text: "write a REST handler"}})
			if err != nil {
				t.Fatal(err)
			}
			steered := false
			for msg, err := range stream {
				if err != nil {
					t.Fatalf("unexpected stream error: %v", err)
				}
				if !steered && msg.Role == RoleAssistant {
					steered = true
					if !a.QueueInput([]Content{{Text: "actually use gRPC instead"}}) {
						t.Fatal("QueueInput rejected mid-stream steering")
					}
				}
			}
			prompt, notice, steering := strings.Index(secondReqBody, "write a REST handler"), strings.Index(secondReqBody, "The user interrupted your previous response"), strings.Index(secondReqBody, "actually use gRPC instead")
			if prompt < 0 || steering < prompt {
				t.Fatalf("second request lacks the prompt or the steering message: %s", secondReqBody)
			}
			// Kept text already separates the two user messages; a notice there would wrongly say it was discarded.
			if tc.kept != "" {
				if notice >= 0 || !strings.Contains(secondReqBody, tc.kept) {
					t.Fatalf("partial answer must be kept without a notice: %s", secondReqBody)
				}
				return
			}
			if notice < prompt || notice > steering {
				t.Fatalf("the notice must sit between the prompt and the steering message: %s", secondReqBody)
			}
			for _, message := range a.MessagesSnapshot() {
				if strings.Contains(contentText(message.Content), "The user interrupted") && !message.Hidden {
					t.Fatal("the notice must not be shown to the user")
				}
			}
		})
	}
}

func TestMidTurnSteeringReleasesAToolThatOnlyWaits(t *testing.T) {
	var requests atomic.Int32
	var secondReqBody string
	client := streamingTestClient(func(r *http.Request) string {
		if requests.Add(1) == 1 {
			return phaseTestResponse(true, `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"wait","arguments":"{}","status":"completed"}`)
		}
		raw, _ := io.ReadAll(r.Body)
		secondReqBody = string(raw)
		return phaseTestResponse(false, finalAnswerOutput)
	})

	waiting := make(chan struct{})
	tools := []tool.Tool{{Name: "wait", Parameters: map[string]any{"type": "object"}, Execute: func(ctx context.Context, _ map[string]any) (tool.Result, error) {
		close(waiting)
		waitCtx, cancel := tool.UntilUserInput(ctx)
		defer cancel()
		select {
		case <-waitCtx.Done():
			if context.Cause(waitCtx) != tool.ErrUserInput || ctx.Err() != nil {
				return tool.Result{}, waitCtx.Err()
			}
			return tool.Text("stopped waiting for the user"), nil
		case <-time.After(30 * time.Second):
			return tool.Text("waited the full time"), nil
		}
	}}}
	a := &Agent{Config: &Config{client: &client, Tools: func() []tool.Tool { return tools }}}
	stream, err := a.Send(t.Context(), []Content{{Text: "wait for the agents"}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-waiting
		if !a.QueueInputWithID([]Content{{Text: "check the logs instead"}}, "steer-logs") {
			t.Error("QueueInput rejected steering during a tool call")
		}
	}()
	started := time.Now()
	for _, err := range stream {
		if err != nil {
			t.Fatalf("unexpected stream error: %v", err)
		}
	}
	if waited := time.Since(started); waited > 10*time.Second {
		t.Fatalf("the waiting tool held the user's message for %s", waited)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("expected 2 requests, got %d", got)
	}
	if !strings.Contains(secondReqBody, "stopped waiting for the user") || !strings.Contains(secondReqBody, "check the logs instead") {
		t.Fatalf("second request lacks the tool result or the user's message: %s", secondReqBody)
	}
	if strings.Index(secondReqBody, "stopped waiting for the user") > strings.Index(secondReqBody, "check the logs instead") {
		t.Fatalf("the user's message must follow the tool result: %s", secondReqBody)
	}
}

func TestMidTurnSteeringPreemptsActiveStreamBeforeToolDispatch(t *testing.T) {
	var requests atomic.Int32
	streamCanceled := make(chan struct{})
	var secondReqBody string

	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if n == 1 {
			pr, pw := io.Pipe()
			go func() {
				defer pw.Close()
				_, _ = io.WriteString(pw, "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_partial\",\"content_index\":0,\"delta\":\"Starting initial approach...\"}\n\n")
				<-r.Context().Done()
				close(streamCanceled)
			}()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       pr,
				Request:    r,
			}, nil
		}
		raw, _ := io.ReadAll(r.Body)
		secondReqBody = string(raw)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(phaseTestResponse(false, finalAnswerOutput))),
			Request:    r,
		}, nil
	})}
	client := openai.NewClient(
		option.WithBaseURL("https://agent.test"),
		option.WithAPIKey("test"),
		option.WithHTTPClient(httpClient),
	)

	a := &Agent{Config: &Config{client: &client, MaxTurns: 1}}
	stream, err := a.Send(t.Context(), []Content{{Text: "write a REST handler"}})
	if err != nil {
		t.Fatal(err)
	}
	steered := false
	for msg, err := range stream {
		if err != nil {
			t.Fatalf("unexpected stream error: %v", err)
		}
		if !steered && strings.Contains(contentText(msg.Content), "Starting initial approach") {
			steered = true
			if !a.QueueInputWithID([]Content{{Text: "actually use gRPC instead"}}, "steer-grpc") {
				t.Fatal("QueueInput rejected mid-stream steering")
			}
		}
	}
	<-streamCanceled
	if got := requests.Load(); got != 2 {
		t.Fatalf("expected 2 requests (preempted + steered), got %d", got)
	}
	if !strings.Contains(secondReqBody, "Starting initial approach...") {
		t.Fatalf("second request lost partial assistant output before preemption: %s", secondReqBody)
	}
	if !strings.Contains(secondReqBody, "actually use gRPC instead") {
		t.Fatalf("second request missing steered user input: %s", secondReqBody)
	}
}

// A file-change notice asks for nothing; a task notification asks for a reply.
func TestQueuedContextDoesNotReopenAFinishedTurn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		queued   string
		queue    func(*Agent, string) bool
		requests int
	}{
		{"context", "files changed", func(a *Agent, text string) bool { return a.QueueContext(text) }, 1},
		{"hidden input", "task finished", func(a *Agent, text string) bool { return a.QueueInput([]Content{{Text: text, Hidden: true}}) }, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			var a *Agent
			client := streamingTestClient(func(r *http.Request) string {
				requests++
				if requests == 1 && !tc.queue(a, tc.queued) {
					t.Error("queue rejected an active run")
				}
				return phaseTestResponse(false, finalAnswerOutput)
			})
			a = &Agent{Config: &Config{client: &client}}
			if err := runLoopTurn(t.Context(), a, "work"); err != nil {
				t.Fatal(err)
			}
			if requests != tc.requests {
				t.Fatalf("requests = %d, want %d", requests, tc.requests)
			}
			if err := runLoopTurn(t.Context(), a, "next"); err != nil {
				t.Fatal(err)
			}
			var order []string
			for _, m := range a.MessagesSnapshot() {
				if m.Role == RoleUser {
					order = append(order, contentText(m.Content))
				}
			}
			if want := []string{"work", tc.queued, "next"}; !slices.Equal(order, want) {
				t.Fatalf("user messages = %v, want %v", order, want)
			}
		})
	}
}

func TestQueuedContextDoesNotResetContinuationLimit(t *testing.T) {
	requests := 0
	a := &Agent{}
	client := streamingTestClient(func(*http.Request) string {
		requests++
		if !a.QueueContext("files changed") {
			t.Fatal("context rejected during a request")
		}
		return phaseTestResponse(false, commentaryOutput)
	})
	a.Config = &Config{client: &client, MaxTurns: 6}
	err := runLoopTurn(t.Context(), a, "work")
	if !errors.Is(err, errMissingFinalAnswer) || requests != maxAutomaticContinuations+1 {
		t.Fatalf("requests=%d error=%v", requests, err)
	}
}

func TestQueuedContextGoesWithTheNextRequest(t *testing.T) {
	requests := 0
	var a *Agent
	client := streamingTestClient(func(r *http.Request) string {
		requests++
		req := readLoopRequest(t, r)
		if requests == 1 {
			return phaseTestResponse(false, loopCall("first", "probe", `{}`))
		}
		want := []string{"user:work", "call:first", "result:first", "user:files changed"}
		if got := loopInputOrder(req.Input); !slices.Equal(got, want) {
			t.Errorf("continuation input = %v, want %v", got, want)
		}
		return phaseTestResponse(false, finalAnswerOutput)
	})
	a = &Agent{Config: &Config{client: &client, Tools: func() []tool.Tool {
		return []tool.Tool{{Name: "probe", Execute: func(context.Context, map[string]any) (tool.Result, error) {
			if !a.QueueContext("files changed") {
				t.Error("context rejected during a tool call")
			}
			return tool.Text("ran"), nil
		}}}
	}}}
	if err := runLoopTurn(t.Context(), a, "work"); err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
}
