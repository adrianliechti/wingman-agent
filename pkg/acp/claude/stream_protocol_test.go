package claude

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

const rootUsageFrame = `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"root","model":"claude-sonnet-5","usage":{"input_tokens":100,"cache_read_input_tokens":900,"output_tokens":50},"content":[{"type":"text","text":"done"}]}}`
const cumulativeResultFrame = `{"type":"result","subtype":"success","total_cost_usd":0.25,"usage":{"input_tokens":100000,"cache_read_input_tokens":200000,"output_tokens":20000},"modelUsage":{"claude-sonnet-5":{"contextWindow":200000},"claude-opus-5":{"contextWindow":1000000}}}`

// updateRecorder is a client that keeps the session updates it is sent.
type updateRecorder struct {
	stubClient
	mu      sync.Mutex
	updates []acp.SessionUpdate
}

func (r *updateRecorder) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, n.Update)
	return nil
}

func (r *updateRecorder) snapshot() []acp.SessionUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.updates)
}

// recordUpdates returns a connection for the adapter and the recorder its
// updates end up in, as the adapter sent them.
func recordUpdates() (acp.ClientConnection, *updateRecorder) {
	rec := &updateRecorder{}
	return newDirectConn(rec), rec
}

func newTranscriptProcess(t *testing.T) (*claudeProc, acp.ClientConnection, *updateRecorder) {
	t.Helper()
	a := New(Options{Stderr: io.Discard})
	conn, rec := recordUpdates()
	p := &claudeProc{
		session: a.newSession("s", t.TempDir(), "sonnet", "", nil),
		models:  []ModelEntry{{ID: "sonnet", ResolvedModel: "claude-sonnet-5"}},
		results: make(chan turnResult, 1), dead: make(chan struct{}),
		emitted: newToolCallTracker(), tools: toolUseCache{},
		subagentParents: map[string]string{},
		streamedContent: &streamedBlockTracker{},
	}
	return p, conn, rec
}

func captureCLITranscript(t *testing.T, ctx context.Context, lines ...string) ([]acp.SessionUpdate, turnResult) {
	t.Helper()
	p, conn, rec := newTranscriptProcess(t)
	p.beginTurn(ctx)
	p.read(context.Background(), conn, "s", strings.NewReader(strings.Join(lines, "\n")+"\n"))
	var result turnResult
	select {
	case result = <-p.results:
	default:
	}
	return rec.snapshot(), result
}

func transcriptText(updates []acp.SessionUpdate) string {
	var text strings.Builder
	for _, update := range updates {
		if chunk := update.AgentMessageChunk; chunk != nil && chunk.Content.Text != nil {
			text.WriteString(chunk.Content.Text.Text)
		}
	}
	return text.String()
}

func TestTurnForkPointUsesRootReplyUUID(t *testing.T) {
	const reply = `{"type":"assistant","uuid":"reply","message":{"id":"one","content":[{"type":"text","text":"done"}]}}`
	const nested = `{"type":"assistant","uuid":"nested","parent_tool_use_id":"tool","message":{"id":"two","content":[{"type":"text","text":"other"}]}}`
	const tool = `{"type":"assistant","uuid":"call","message":{"id":"one","content":[{"type":"tool_use","id":"tool","name":"Bash","input":{}}]}}`
	_, result := captureCLITranscript(t, t.Context(), reply, nested, cumulativeResultFrame)
	if got := result.result().ForkPoint; got != "reply" {
		t.Fatalf("fork point = %q", got)
	}
	_, result = captureCLITranscript(t, t.Context(), reply, tool, cumulativeResultFrame)
	if got := result.result().ForkPoint; got != "" {
		t.Fatalf("previous reply retained after a tool call: %q", got)
	}
}

func TestMessageIdentitySurvivesConsolidatedThinkingBlock(t *testing.T) {
	const thought = `{"type":"assistant","message":{"id":"one","content":[{"type":"thinking","thinking":"check"}]}}`
	const text = `{"type":"assistant","message":{"id":"one","content":[{"type":"text","text":"done"}]}}`
	live, _ := captureCLITranscript(t, t.Context(),
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"one"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"check"}}}`,
		thought,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"do"}}}`,
		text, cumulativeResultFrame,
	)
	conn, rec := recordUpdates()
	if err := streamHistory(t.Context(), conn, "s", t.TempDir(), strings.NewReader(thought+"\n"+text+"\n"), ""); err != nil {
		t.Fatal(err)
	}
	replayed := rec.snapshot()
	if len(replayed) != 2 || replayed[0].AgentThoughtChunk == nil || replayed[1].AgentMessageChunk == nil {
		t.Fatalf("replay = %+v", replayed)
	}
	thinkingID, textID := replayed[0].AgentThoughtChunk.MessageId, replayed[1].AgentMessageChunk.MessageId
	if thinkingID == "" || textID == "" || thinkingID == textID || transcriptText(live) != "done" {
		t.Fatalf("thinking id = %q, text id = %q, text = %q", thinkingID, textID, transcriptText(live))
	}
	var thoughts, chunks int
	for _, u := range live {
		if c := u.AgentThoughtChunk; c != nil {
			thoughts++
			if c.MessageId != thinkingID {
				t.Errorf("live thought %q, replay %q", c.MessageId, thinkingID)
			}
		}
		if c := u.AgentMessageChunk; c != nil {
			chunks++
			if c.MessageId != textID {
				t.Errorf("live text %q, replay %q", c.MessageId, textID)
			}
		}
	}
	if thoughts != 1 || chunks != 2 {
		t.Fatalf("got %d thoughts and %d text chunks", thoughts, chunks)
	}
}

func TestReportsEachCompletedCallOnlyWhenItMatchesTheTurnTotal(t *testing.T) {
	calls := []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"1","model":"first","usage":{"input_tokens":5,"cache_read_input_tokens":2}}}}`,
		`{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":1}}}`,
		`{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":3,"output_tokens_details":{"thinking_tokens":2}}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"2","model":"second","usage":{"input_tokens":9}}}}`,
		`{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":4}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
	}
	complete := `{"type":"result","subtype":"success","usage":{"input_tokens":14,"cache_read_input_tokens":2,"output_tokens":7}}`
	updates, result := captureCLITranscript(t, t.Context(), append(calls, complete)...)
	var reports []*acp.TokenUsage
	for _, u := range updates {
		if u.TokenUsage != nil {
			reports = append(reports, u.TokenUsage)
		}
	}
	if len(reports) != 2 || *reports[0].Model != "first" || *reports[1].Model != "second" ||
		reports[0].Usage.TotalTokens != 10 || *reports[0].Usage.ThoughtTokens != 2 || *reports[0].Usage.OutputTokens != 3 ||
		reports[1].Usage.TotalTokens != 13 || result.usage.TotalTokens != 23 {
		t.Fatalf("reports = %+v, result = %+v", reports, result)
	}
	// The result covers more than the streamed calls. Let the connection
	// report the combined total instead of silently dropping those tokens.
	updates, result = captureCLITranscript(t, t.Context(), append(calls, cumulativeResultFrame)...)
	if slices.ContainsFunc(updates, func(u acp.SessionUpdate) bool { return u.TokenUsage != nil }) || result.usage.TotalTokens != 320000 {
		t.Fatalf("unexpected per-call events for an incomplete stream: %+v", updates)
	}
}

func TestContextUsageUsesLatestRootResponse(t *testing.T) {
	for _, tt := range []struct {
		name   string
		frames []string
		used   int
	}{
		{"consolidated", []string{rootUsageFrame}, 1050},
		{"nested tool", []string{rootUsageFrame, `{"type":"assistant","parent_tool_use_id":"child","message":{"model":"claude-opus-5","usage":{"input_tokens":500000},"content":[]}}`}, 1050},
		{"nested agent", []string{rootUsageFrame, `{"type":"assistant","parent_agent_id":"child","message":{"model":"claude-opus-5","usage":{"input_tokens":500000},"content":[]}}`}, 1050},
		{"synthetic", []string{rootUsageFrame, `{"type":"assistant","message":{"model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0},"content":[]}}`}, 1050},
		{"streamed", []string{
			`{"type":"stream_event","event":{"type":"message_start","message":{"model":"claude-sonnet-5","usage":{"input_tokens":100,"cache_read_input_tokens":900,"cache_creation_input_tokens":20}}}}`,
			`{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":25}}}`,
			`{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":50}}}`,
		}, 1070},
	} {
		t.Run(tt.name, func(t *testing.T) {
			updates, result := captureCLITranscript(t, context.Background(), append(tt.frames, cumulativeResultFrame)...)
			var usage *acp.UsageUpdate
			for _, update := range updates {
				if update.UsageUpdate != nil {
					usage = update.UsageUpdate
				}
			}
			if usage == nil || acptest.Value(usage.Used) != int64(tt.used) || acptest.Value(usage.Size) != 200000 {
				t.Fatalf("context usage=%+v, want %d/200000", usage, tt.used)
			}
			if cost, ok := usage.Cost.Value(); !ok || cost.Amount != 0.25 {
				t.Fatalf("cost=%+v", usage.Cost)
			}
			if result.usage == nil || result.usage.TotalTokens != 320000 {
				t.Fatalf("prompt usage=%+v", result.usage)
			}
		})
	}
}

func TestUnknownContextUsageDoesNotUseCumulativeTokens(t *testing.T) {
	for _, frames := range [][]string{
		{cumulativeResultFrame},
		{`{"type":"assistant","message":{"model":"custom-model","usage":{"input_tokens":10},"content":[]}}`, cumulativeResultFrame},
		{`{"type":"assistant","message":{"model":"claude-sonnet-5","content":[]}}`, cumulativeResultFrame},
	} {
		updates, _ := captureCLITranscript(t, context.Background(), frames...)
		for _, update := range updates {
			if update.UsageUpdate != nil {
				t.Fatalf("fabricated context usage: %+v", update.UsageUpdate)
			}
		}
	}
}

func TestCompactionRefreshesContextUsageImmediately(t *testing.T) {
	for _, used := range []int{12000, 0} {
		boundary, _ := json.Marshal(map[string]any{"type": "system", "subtype": "compact_boundary", "compact_metadata": map[string]any{"post_tokens": used}})
		updates, _ := captureCLITranscript(t, context.Background(), rootUsageFrame, cumulativeResultFrame, string(boundary))
		last := updates[len(updates)-1].UsageUpdate
		if last == nil || acptest.Value(last.Used) != int64(used) || acptest.Value(last.Size) != 200000 {
			t.Fatalf("compacted usage=%+v, want %d/200000", last, used)
		}
	}
}

func TestResultOnlyAnswerFallback(t *testing.T) {
	const cached = `{"type":"result","subtype":"success","result":"cached answer","usage":{"output_tokens":0}}`
	for _, tt := range []struct {
		name   string
		frames []string
		want   string
	}{
		{"cached", []string{cached}, "cached answer"},
		{"missing usage", []string{`{"type":"result","subtype":"success","result":"cached answer"}`}, "cached answer"},
		{"duplicate result", []string{cached, cached}, "cached answer"},
		{"already streamed", []string{`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"streamed answer"}}}`, cached}, "streamed answer"},
		{"already consolidated", []string{rootUsageFrame, cached}, "done"},
		{"local output", []string{`{"type":"system","subtype":"local_command_output","content":"command output"}`, cached}, "command output"},
		{"thought only", []string{`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"thinking"}}}`, cached}, "cached answer"},
		{"generated result", []string{`{"type":"result","subtype":"success","result":"background prose","usage":{"output_tokens":10}}`}, ""},
		{"stale UUID", []string{`{"type":"result","subtype":"success","user_message_uuid":"previous-turn","result":"stale","usage":{"output_tokens":0}}`}, ""},
		{"error", []string{`{"type":"result","subtype":"success","is_error":true,"result":"failed","usage":{"output_tokens":0}}`}, ""},
		{"compaction result", []string{`{"type":"system","subtype":"status","status":"compacting"}`, cached}, "Compacting context...\n\n"},
		{"compaction block", []string{`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"compaction"}}}`, cached}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			updates, _ := captureCLITranscript(t, context.Background(), tt.frames...)
			if got := transcriptText(updates); got != tt.want {
				t.Fatalf("text=%q, want %q", got, tt.want)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		updates, _ := captureCLITranscript(t, ctx, cached)
		if got := transcriptText(updates); got != "" {
			t.Fatalf("cancelled turn emitted %q", got)
		}
	})
}

func TestResultFallbackResetsForNextPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, conn, rec := newTranscriptProcess(t)
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		go p.read(context.Background(), conn, "s", reader)
		p.beginTurn(context.Background())
		oldID := p.turnID
		_, _ = io.WriteString(writer, rootUsageFrame+"\n"+cumulativeResultFrame+"\n")
		<-p.results
		p.beginTurn(context.Background())
		_, _ = io.WriteString(writer, `{"type":"system","subtype":"session_state_changed","state":"idle"}`+"\n")
		synctest.Wait()
		select {
		case r := <-p.results:
			t.Fatalf("previous result's trailing idle finished the next turn: %+v", r)
		default:
		}
		stale, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "user_message_uuid": oldID, "result": "stale answer"})
		_, _ = writer.Write(append(stale, '\n'))
		synctest.Wait()
		select {
		case <-p.results:
			t.Fatal("stale result finished the next turn")
		default:
		}
		current, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "user_message_uuid": p.turnID, "result": "next answer"})
		_, _ = writer.Write(append(current, '\n'))
		<-p.results
		synctest.Wait()
		if got := transcriptText(rec.snapshot()); got != "donenext answer" {
			t.Fatalf("transcript=%q", got)
		}
	})
}

func TestUsageUpdateCarriesAssistantModel(t *testing.T) {
	updates, _ := captureCLITranscript(t, context.Background(), rootUsageFrame, cumulativeResultFrame)
	var usage *acp.UsageUpdate
	for _, update := range updates {
		if update.UsageUpdate != nil {
			usage = update.UsageUpdate
		}
	}
	if usage == nil || acptest.Value(usage.Meta)["_claude/model"] != "claude-sonnet-5" {
		t.Fatalf("usage update = %+v, want _claude/model meta", usage)
	}
}

func TestInformationalNoticeIsMarkedAndOwnsResultText(t *testing.T) {
	for _, tt := range []struct{ level, want string }{
		{"warning", "**Warning:** hook says no"},
		{"info", "hook says no"},
	} {
		t.Run(tt.level, func(t *testing.T) {
			notice, _ := json.Marshal(map[string]any{"type": "system", "subtype": "informational", "content": "hook says no", "level": tt.level})
			updates, _ := captureCLITranscript(t, context.Background(), string(notice),
				`{"type":"result","subtype":"success","result":"hook says no","usage":{"output_tokens":0}}`)
			if got := transcriptText(updates); got != tt.want {
				t.Fatalf("text = %q, want %q", got, tt.want)
			}
			meta, _ := updates[0].AgentMessageChunk.Meta["claudeCode"].(map[string]any)
			if meta["kind"] != "informational" || meta["level"] != tt.level {
				t.Fatalf("meta = %#v", updates[0].AgentMessageChunk.Meta)
			}
		})
	}
}

func TestSyntheticLoginMessageRequiresAuthWithoutChatText(t *testing.T) {
	updates, result := captureCLITranscript(t, context.Background(),
		`{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]}}`,
		`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}`)
	if got := transcriptText(updates); got != "" {
		t.Fatalf("login text reached the chat: %q", got)
	}
	re, ok := result.err.(*acp.RequestError)
	if !ok || re.Code != acp.CodeAuthRequired {
		t.Fatalf("result = %+v, want auth required", result)
	}
}

func TestResultMatchesMergedUserMessages(t *testing.T) {
	p, conn, _ := newTranscriptProcess(t)
	p.beginTurn(context.Background())
	merged, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "origin": map[string]any{"kind": "task-notification"}, "user_message_uuid": "task-notification", "user_message_uuids": []string{"task-notification", p.turnID}})
	p.read(context.Background(), conn, "s", strings.NewReader(string(merged)+"\n"))
	select {
	case r := <-p.results:
		if r.stop != acp.StopReasonEndTurn {
			t.Fatalf("result = %+v", r)
		}
	default:
		t.Fatal("a result answering merged messages did not settle the turn")
	}
}

func TestAutonomousResultCannotEndPendingPrompt(t *testing.T) {
	for _, kind := range []string{"task-notification", "peer", "coordinator", "observer", "observer-activity"} {
		t.Run(kind, func(t *testing.T) {
			updates, result := captureCLITranscript(t, context.Background(),
				`{"type":"result","subtype":"success","origin":{"kind":"`+kind+`"},"result":"background answer"}`,
				`{"type":"system","subtype":"session_state_changed","state":"idle"}`,
				`{"type":"result","subtype":"success","origin":{"kind":"user"},"result":"user answer"}`,
			)
			if text := transcriptText(updates); text != "user answer" || result.stop != acp.StopReasonEndTurn {
				t.Fatalf("text = %q, result = %+v, want only the user answer", text, result)
			}
		})
	}
}

func TestAutonomousResultIdleCannotEndNextPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, conn, _ := newTranscriptProcess(t)
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		go p.read(context.Background(), conn, "s", reader)
		_, _ = io.WriteString(writer, `{"type":"result","subtype":"success","origin":{"kind":"task-notification"}}`+"\n")
		synctest.Wait()
		p.beginTurn(context.Background())
		const idle = `{"type":"system","subtype":"session_state_changed","state":"idle"}` + "\n"
		_, _ = io.WriteString(writer, idle)
		synctest.Wait()
		select {
		case r := <-p.results:
			t.Fatalf("autonomous result's trailing idle finished the next turn: %+v", r)
		default:
		}
		_, _ = io.WriteString(writer, idle)
		if r := <-p.results; r.err == nil {
			t.Fatalf("idle without a result did not report an abandoned turn: %+v", r)
		}
	})
}

func TestResultPromptIDsTakePrecedenceOverOrigin(t *testing.T) {
	for _, tc := range []struct {
		fields string
		want   bool
	}{
		{`"origin":{"kind":"task-notification"},"user_message_uuid":"current"`, true},
		{`"origin":{"kind":"observer"},"user_message_uuids":["other","current"]`, true},
		{`"user_message_uuid":"current","user_message_uuids":["other"]`, false},
		{`"user_message_uuid":"current","user_message_uuids":[]`, false},
		{`"origin":{"kind":"unclassified"}`, true},
		{`"origin":{"kind":"future-origin"}`, true},
		{`"user_message_uuid":"previous"`, false},
	} {
		t.Run(tc.fields, func(t *testing.T) {
			var result cliResult
			if err := json.Unmarshal([]byte("{"+tc.fields+"}"), &result); err != nil {
				t.Fatal(err)
			}
			if got := result.answers("current"); got != tc.want {
				t.Fatalf("answers(current) = %t, want %t", got, tc.want)
			}
		})
	}
}
