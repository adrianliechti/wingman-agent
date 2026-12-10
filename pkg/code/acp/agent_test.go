package acp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/acpjson"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// turnFixture is a session with a running turn that takes updates without an
// agent on the other end.
type turnFixture struct {
	t     *testing.T
	agent *Agent
	sess  *sessionState
	turn  *turn
}

func newTurnFixture(t *testing.T) *turnFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	active := &turn{ctx: ctx, cancel: cancel, events: make(chan *event, 64), done: make(chan struct{})}
	sess := newSessionState("session")
	sess.inflight = active
	return &turnFixture{
		t:     t,
		agent: &Agent{sessions: map[string]*sessionState{"session": sess}},
		sess:  sess,
		turn:  active,
	}
}

// apply delivers an update the way it arrives from an agent, and returns what
// the turn streams for it.
func (f *turnFixture) apply(update acp.SessionUpdate) []harness.Message {
	f.t.Helper()
	if err := f.agent.SessionUpdate(context.Background(), wireForm(f.t, acp.SessionNotification{SessionId: "session", Update: update})); err != nil {
		f.t.Fatal(err)
	}
	var streamed []harness.Message
	for {
		select {
		case ev := <-f.turn.events:
			streamed = append(streamed, ev.msg)
		default:
			return streamed
		}
	}
}

// emitted is what the turn has shown so far.
func (f *turnFixture) emitted() []harness.Message {
	return f.turn.messages()
}

// wireForm returns v as its receiver reads it.
func wireForm[T any](t *testing.T, v T) T {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var read T
	if err := json.Unmarshal(data, &read); err != nil {
		t.Fatal(err)
	}
	return read
}

// only returns the single block of the single message in streamed.
func only(t *testing.T, streamed []harness.Message) harness.Content {
	t.Helper()
	if len(streamed) != 1 || len(streamed[0].Content) != 1 {
		t.Fatalf("streamed = %+v, want one message with one block", streamed)
	}
	return streamed[0].Content[0]
}

func TestToolCallContentTextRendersDiff(t *testing.T) {
	items := wireForm(t, []acp.ToolCallContent{
		acp.ToolDiffContent("/p/a.go", "line one\nnew line\nline three\n", "line one\nold line\nline three\n"),
	})
	got := toolCallContentText(items)
	if !strings.Contains(got, "/p/a.go") {
		t.Errorf("expected path in output:\n%s", got)
	}
	if !strings.Contains(got, "-old line") || !strings.Contains(got, "+new line") {
		t.Errorf("expected -/+ diff lines:\n%s", got)
	}
	if !strings.Contains(got, " line one") {
		t.Errorf("expected unchanged context line:\n%s", got)
	}
}

func TestToolCallContentTextAddedFile(t *testing.T) {
	items := wireForm(t, []acp.ToolCallContent{
		acp.ToolDiffContent("/p/new.go", "package main\n\nfunc main() {}\n"),
	})
	got := toolCallContentText(items)
	for line := range strings.SplitSeq(got, "\n") {
		// The header of a patch names the missing old file after "---".
		if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "--- ") {
			t.Errorf("added file should have no removed lines:\n%s", got)
		}
	}
	if !strings.Contains(got, "+package main") || !strings.Contains(got, "+func main() {}") {
		t.Errorf("expected all lines added:\n%s", got)
	}
}

// A diff without a patch still says which paths changed.
func TestToolCallContentTextListsChangesWithoutPatch(t *testing.T) {
	items := []acp.ToolCallContent{{Diff: &acp.ToolCallContentDiff{Changes: []acp.DiffChange{
		{Operation: acp.DiffOperationModify, Path: "/p/a.go"},
		{Operation: acp.DiffOperationMove, Path: "/p/new.go", OldPath: new("/p/old.go")},
	}}}}
	if got, want := toolCallContentText(items), "modify /p/a.go\nmove /p/old.go -> /p/new.go"; got != want {
		t.Errorf("changes = %q, want %q", got, want)
	}
}

func TestToolCallContentTextPlainText(t *testing.T) {
	items := []acp.ToolCallContent{
		{Content: &acp.ToolCallContentContent{Content: acp.TextBlock("hello output")}},
	}
	if got := toolCallContentText(items); got != "hello output" {
		t.Errorf("plain text = %q", got)
	}
}

func TestHistoryProvidersReturnVersionedClone(t *testing.T) {
	const sessionID = "session"
	a := &Agent{sessions: map[string]*sessionState{
		sessionID: {
			messages: []harness.Message{{
				Role:    harness.RoleAssistant,
				Content: []harness.Content{{Text: "original"}},
			}},
		},
	}}

	version := a.HistoryVersion(sessionID)
	if version.Revision != 0 || version.MessageCount != 1 {
		t.Fatalf("history version = %#v, want revision 0 and message count 1", version)
	}

	snapshot := a.HistorySnapshot(sessionID)
	if snapshot.Revision != 0 || len(snapshot.Messages) != 1 {
		t.Fatalf("history snapshot = %#v, want revision 0 and one message", snapshot)
	}
	snapshot.Messages[0].Content[0].Text = "mutated clone"
	if got := a.Messages(sessionID)[0].Content[0].Text; got != "original" {
		t.Fatalf("snapshot mutation changed retained history to %q", got)
	}
}

// modeSession is a session that offers modes, the first of which is set.
func modeSession(id string, modes ...string) *sessionState {
	infos := make([]acp.ModeInfo, 0, len(modes))
	for _, m := range modes {
		infos = append(infos, acp.ModeInfo{ID: m, Name: m})
	}
	s := newSessionState(acp.SessionId(id))
	s.config = []acp.SessionConfigOption{acp.ModeConfigOption(infos, modes[0], "")}
	return s
}

func TestModesPerSession(t *testing.T) {
	a := &Agent{sessions: map[string]*sessionState{
		"a":     modeSession("a", "plan", "code"),
		"b":     modeSession("b", "code", "plan"),
		"plain": newSessionState("plain"),
	}}

	if modes, cur := a.Modes("a"); cur != "plan" || len(modes) != 2 {
		t.Fatalf("session a = (%v, %q), want provider modes, current plan", modes, cur)
	}
	if _, cur := a.Modes("b"); cur != "code" {
		t.Fatalf("session b current = %q, want code", cur)
	}
	if modes, cur := a.Modes("missing"); modes != nil || cur != "" {
		t.Fatalf("unknown session = (%v, %q), want (nil, \"\")", modes, cur)
	}
	// A session whose agent offers no mode option has no modes to set.
	if modes, cur := a.Modes("plain"); modes != nil || cur != "" {
		t.Fatalf("session without modes = (%v, %q), want (nil, \"\")", modes, cur)
	}
	for _, id := range []string{"plain", "missing"} {
		if err := a.SetMode(context.Background(), id, "plan"); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("set mode of session %s = %v, want unsupported", id, err)
		}
	}
}

func TestTranslateUpdateSuppressesPromptUserEcho(t *testing.T) {
	f := newTurnFixture(t)
	f.turn.ignoreUserUpdates = true

	if streamed := f.apply(acp.UpdateUserMessageText("echo")); len(streamed) != 0 {
		t.Fatalf("prompt user echo was emitted: %+v", streamed)
	}
	if emitted := f.emitted(); len(emitted) != 0 {
		t.Fatalf("prompt user echo was persisted: %+v", emitted)
	}

	f.turn.ignoreUserUpdates = false
	if streamed := f.apply(acp.UpdateUserMessageText("history")); len(streamed) != 1 {
		t.Fatal("load-session user message was suppressed")
	}
}

func TestTranslateUpdateCoalescesACPTextChunksForTranscript(t *testing.T) {
	f := newTurnFixture(t)

	for _, chunk := range []string{"Hi", "!", " What", " are", " we", " working", " on", " today", "?"} {
		if streamed := f.apply(acp.UpdateAgentMessageText(chunk)); only(t, streamed).Text != chunk {
			t.Fatalf("live chunk %q = %+v", chunk, streamed)
		}
	}
	emitted := f.emitted()
	if len(emitted) != 1 || len(emitted[0].Content) != 1 {
		t.Fatalf("persisted messages = %+v", emitted)
	}
	if got := emitted[0].Content[0].Text; got != "Hi! What are we working on today?" {
		t.Fatalf("persisted text = %q", got)
	}
}

func TestTranslateUpdateKeepsDistinctACPMessageIDsSeparate(t *testing.T) {
	f := newTurnFixture(t)

	for _, item := range []struct{ id, text string }{{"message-1", "First"}, {"message-2", "Second"}} {
		update := acp.UpdateAgentMessageText(item.text)
		update.AgentMessageChunk.MessageId = acp.MessageId(item.id)
		f.apply(update)
	}
	// Each message of the agent is a message of the transcript.
	emitted := f.emitted()
	if len(emitted) != 2 {
		t.Fatalf("distinct ACP messages were merged: %+v", emitted)
	}
	for i, want := range []string{"message-1", "message-2"} {
		if len(emitted[i].Content) != 1 || emitted[i].Content[0].TextID != want {
			t.Fatalf("message %d = %+v, want text ID %q", i, emitted[i], want)
		}
	}
}

// Chunks of two messages may interleave: each goes to its own message, which
// keeps the place where the agent first named it.
func TestTranslateUpdateAppendsInterleavedChunksToTheirMessages(t *testing.T) {
	f := newTurnFixture(t)

	for _, item := range []struct{ id, text string }{{"a", "one"}, {"b", "two"}, {"a", " more"}} {
		update := acp.UpdateAgentMessageText(item.text)
		update.AgentMessageChunk.MessageId = acp.MessageId(item.id)
		f.apply(update)
	}
	replaced := acp.SessionUpdate{AgentMessage: &acp.Message{MessageId: "b", Content: acp.PatchSet([]acp.ContentBlock{acp.TextBlock("second")})}}
	if text := only(t, f.apply(replaced)).Text; text != "second" {
		t.Fatalf("replaced content streamed as %q", text)
	}
	// An update that leaves the content out changes nothing that is shown.
	if streamed := f.apply(acp.SessionUpdate{AgentMessage: &acp.Message{MessageId: "a"}}); len(streamed) != 0 {
		t.Fatalf("an update without content streamed %+v", streamed)
	}

	emitted := f.emitted()
	if len(emitted) != 2 || emitted[0].Content[0].Text != "one more" || emitted[1].Content[0].Text != "second" {
		t.Fatalf("messages = %+v", emitted)
	}
}

func TestTranslateUpdateCoalescesReasoningChunksByID(t *testing.T) {
	f := newTurnFixture(t)
	for _, chunk := range []string{"first", " second"} {
		update := acp.UpdateAgentThoughtText(chunk)
		update.AgentThoughtChunk.MessageId = "reasoning-1"
		if streamed := f.apply(update); len(streamed) != 1 {
			t.Fatalf("reasoning chunk %q was dropped", chunk)
		}
	}
	emitted := f.emitted()
	if len(emitted) != 1 || len(emitted[0].Content) != 1 || emitted[0].Content[0].Reasoning.Summary != "first second" {
		t.Fatalf("persisted reasoning = %+v", emitted)
	}
}

func TestTranslateUpdateKeepsToolBoundaryBetweenTextRuns(t *testing.T) {
	f := newTurnFixture(t)

	for _, chunk := range []string{"Let me", " check."} {
		f.apply(acp.UpdateAgentMessageText(chunk))
	}
	id := acp.ToolCallId("call-1")
	f.apply(acp.StartToolCall(id, "shell"))
	f.apply(acp.UpdateToolCall(
		id,
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("done"))}),
	))
	for _, chunk := range []string{"It", " works."} {
		f.apply(acp.UpdateAgentMessageText(chunk))
	}

	// The text before the tool call and the text after it are two messages,
	// with the call and its result between them.
	emitted := f.emitted()
	if len(emitted) != 3 || len(emitted[0].Content) != 1 || len(emitted[1].Content) != 2 || len(emitted[2].Content) != 1 {
		t.Fatalf("persisted content = %+v", emitted)
	}
	if emitted[0].Content[0].Text != "Let me check." || emitted[1].Content[0].ToolCall == nil ||
		emitted[1].Content[1].ToolResult == nil || emitted[2].Content[0].Text != "It works." {
		t.Fatalf("tool boundary was not preserved: %+v", emitted)
	}
}

func TestTranslateUpdateReleasesCompletedToolCall(t *testing.T) {
	f := newTurnFixture(t)
	id := acp.ToolCallId("call-1")

	if only(t, f.apply(acp.StartToolCall(id, "shell"))).ToolCall == nil {
		t.Fatal("tool call start was not translated")
	}
	if len(f.sess.toolCalls) != 1 {
		t.Fatalf("in-flight tool calls = %d, want 1", len(f.sess.toolCalls))
	}

	update := acp.UpdateToolCall(
		id,
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{
			acp.ToolContent(acp.TextBlock("done")),
		}),
	)
	if only(t, f.apply(update)).ToolResult == nil {
		t.Fatal("tool call completion was not translated")
	}
	// Only that the call ended is kept, so that nothing shows it again.
	if kept := f.sess.toolCalls[id]; kept == nil || !reflect.DeepEqual(*kept, toolCall{finished: true}) {
		t.Fatalf("completed tool call was retained: %+v", kept)
	}
	if streamed := f.apply(acp.UpdateToolCall(id, acp.WithUpdateTitle("again"))); len(streamed) != 0 {
		t.Fatalf("an update of an ended call was shown: %+v", streamed)
	}
	// The end of the turn forgets its calls.
	if open := f.sess.cancelOutstandingToolCalls(f.agent, f.turn); len(open) != 0 || len(f.sess.toolCalls) != 0 {
		t.Fatalf("after the turn: results %+v, tool calls %+v", open, f.sess.toolCalls)
	}
}

// A call the agent ends as cancelled, and one the turn leaves open, both show
// a result: a transcript has no call without one.
func TestTranslateUpdateEndsCancelledAndOpenToolCalls(t *testing.T) {
	f := newTurnFixture(t)
	f.apply(acp.StartToolCall("cancelled", "shell"))
	result := only(t, f.apply(acp.UpdateToolCall("cancelled", acp.WithUpdateStatus(acp.ToolCallStatusCancelled)))).ToolResult
	if result == nil || !result.IsError || result.Content.Text() != "tool call cancelled" {
		t.Fatalf("cancelled call = %+v", result)
	}

	f.apply(acp.StartToolCall("open", "shell"))
	open := f.sess.cancelOutstandingToolCalls(f.agent, f.turn)
	if result := only(t, open).ToolResult; result == nil || result.ID != "open" || result.Name != "shell" || !result.IsError {
		t.Fatalf("open call at the end of the turn = %+v", open)
	}
}

func TestTranslateUpdatePreservesCommandActionTitle(t *testing.T) {
	f := newTurnFixture(t)
	update := acp.StartToolCall(
		"command-1",
		"Run command",
		acp.WithStartKind(acp.ToolKindExecute),
		acp.WithStartRawInput(map[string]any{"command": "sed -n '1,20p' README.md", "cwd": "/workspace"}),
	)
	call := only(t, f.apply(update)).ToolCall
	if call == nil {
		t.Fatal("command was not translated")
	}
	if call.Name != "Run command" || call.Kind != "execute" || !strings.Contains(call.Args, `"command":"sed -n '1,20p' README.md"`) {
		t.Fatalf("command = %+v", call)
	}
}

func TestTranslateUpdatePreservesSemanticDiffKind(t *testing.T) {
	f := newTurnFixture(t)
	id := acp.ToolCallId("edit-1")

	start := only(t, f.apply(acp.StartToolCall(
		id,
		"Editing files",
		acp.WithStartKind(acp.ToolKindEdit),
	)))
	if start.ToolCall == nil || start.ToolCall.Kind != "edit" {
		t.Fatalf("translated start = %+v", start)
	}

	result := only(t, f.apply(acp.UpdateToolCall(
		id,
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolDiffContent("/workspace/a.go", "new\n", "old\n")}),
	)))
	if result.ToolResult == nil || result.ToolResult.Kind != "edit" {
		t.Fatalf("translated result = %+v", result)
	}
}

func TestTranslateUpdatePreservesToolLocations(t *testing.T) {
	workspaceRoot := t.TempDir()
	f := newTurnFixture(t)
	f.agent.workspace = &code.Workspace{RootPath: workspaceRoot}
	id := acp.ToolCallId("read-1")
	path := filepath.Join(workspaceRoot, "main.go")

	start := only(t, f.apply(acp.StartToolCall(
		id,
		"Read main.go",
		acp.WithStartKind(acp.ToolKindRead),
		acp.WithStartLocations([]acp.ToolCallLocation{{Path: path, Line: new(int64(12))}}),
	)))
	if start.ToolCall == nil {
		t.Fatalf("translated start = %+v", start)
	}
	locations := start.ToolCall.Locations
	if len(locations) != 1 || locations[0].Path != "main.go" || locations[0].Line != 12 {
		t.Fatalf("start locations = %+v", locations)
	}

	result := only(t, f.apply(acp.UpdateToolCall(
		id,
		acp.WithUpdateLocations([]acp.ToolCallLocation{{Path: path, Line: new(int64(24))}}),
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("contents"))}),
	)))
	if result.ToolResult == nil {
		t.Fatalf("translated result = %+v", result)
	}
	locations = result.ToolResult.Locations
	if len(locations) != 1 || locations[0].Line != 24 {
		t.Fatalf("result locations = %+v", locations)
	}
}

func TestTranslateUpdateInfersEditKindFromStructuredDiff(t *testing.T) {
	f := newTurnFixture(t)
	id := acp.ToolCallId("edit-1")

	if only(t, f.apply(acp.StartToolCall(id, "Changed a file"))).ToolCall == nil {
		t.Fatal("tool call start was not translated")
	}
	result := only(t, f.apply(acp.UpdateToolCall(
		id,
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolDiffContent("/workspace/new.go", "package main\n")}),
	)))
	if result.ToolResult == nil || result.ToolResult.Kind != "edit" {
		t.Fatalf("translated result = %+v", result)
	}
}

func TestTranslateUpdateRetainsStartDiffForStatusOnlyCompletion(t *testing.T) {
	f := newTurnFixture(t)
	id := acp.ToolCallId("edit-1")

	if only(t, f.apply(acp.StartToolCall(
		id,
		"Edit file",
		acp.WithStartKind(acp.ToolKindEdit),
		acp.WithStartContent([]acp.ToolCallContent{acp.ToolDiffContent("main.go", "after\n", "before\n")}),
	))).ToolCall == nil {
		t.Fatal("tool call start was not translated")
	}

	result := only(t, f.apply(acp.UpdateToolCall(
		id,
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
	)))
	if result.ToolResult == nil {
		t.Fatalf("translated result = %+v", result)
	}
	if body := result.ToolResult.Content.Text(); !strings.Contains(body, "-before") || !strings.Contains(body, "+after") {
		t.Fatalf("retained diff = %q", body)
	}
}

func steerTestAgent(fn func(context.Context, acp.SessionId, []acp.ContentBlock, string) error) (*Agent, *sessionState, *turn) {
	t := &turn{}
	sess := &sessionState{id: "session-1", inflight: t}
	a := &Agent{
		steer: fn,
		sessions: map[string]*sessionState{
			"session-1": sess,
		},
	}
	return a, sess, t
}

func TestSteerAcceptedBeforeFinalizationIsPersistedWithTurn(t *testing.T) {
	a, sess, active := steerTestAgent(func(context.Context, acp.SessionId, []acp.ContentBlock, string) error {
		return nil
	})
	input := code.TurnInput{ID: "input-1", Content: []harness.Content{{Text: "guide"}}}
	if err := a.Steer(context.Background(), "session-1", input); err != nil {
		t.Fatal(err)
	}
	sess.finalizeTurn(active)

	if len(sess.messages) != 1 || sess.messages[0].Role != harness.RoleUser || sess.messages[0].Content[0].Text != "guide" {
		t.Fatalf("messages = %+v", sess.messages)
	}
}

func TestSteerAcceptedAfterFinalizationIsStillPersisted(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	a, sess, active := steerTestAgent(func(context.Context, acp.SessionId, []acp.ContentBlock, string) error {
		close(started)
		<-release
		return nil
	})
	done := make(chan error, 1)
	go func() {
		done <- a.Steer(context.Background(), "session-1", code.TurnInput{
			ID: "input-1", Content: []harness.Content{{Text: "guide"}},
		})
	}()
	<-started
	sess.finalizeTurn(active)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if len(sess.messages) != 1 || sess.messages[0].Role != harness.RoleUser || sess.messages[0].Content[0].Text != "guide" {
		t.Fatalf("messages = %+v", sess.messages)
	}
}

func TestSteerFailureDoesNotPersistInput(t *testing.T) {
	want := errors.New("steer failed")
	a, sess, active := steerTestAgent(func(context.Context, acp.SessionId, []acp.ContentBlock, string) error {
		return want
	})
	err := a.Steer(context.Background(), "session-1", code.TurnInput{
		ID: "input-1", Content: []harness.Content{{Text: "guide"}},
	})
	if !errors.Is(err, want) {
		t.Fatalf("steer error = %v", err)
	}
	sess.finalizeTurn(active)
	if len(sess.messages) != 0 {
		t.Fatalf("failed steer was persisted: %+v", sess.messages)
	}
}

func TestSteerRequiresInflightTurn(t *testing.T) {
	a, sess, _ := steerTestAgent(func(context.Context, acp.SessionId, []acp.ContentBlock, string) error {
		return nil
	})
	sess.inflight = nil
	err := a.Steer(context.Background(), "session-1", code.TurnInput{ID: "input-1", Content: []harness.Content{{Text: "guide"}}})
	if !errors.Is(err, code.ErrNoActiveTurn) {
		t.Fatalf("steer error = %v", err)
	}
}

type fakeUI struct {
	elicit        func(tool.ElicitRequest) (tool.ElicitResult, error)
	elicitContext func(context.Context, tool.ElicitRequest) (tool.ElicitResult, error)
	confirm       func(string) (bool, error)
}

func (u *fakeUI) Elicit(ctx context.Context, req tool.ElicitRequest) (tool.ElicitResult, error) {
	if u.elicitContext != nil {
		return u.elicitContext(ctx, req)
	}
	if u.elicit == nil {
		return tool.ElicitResult{}, errors.New("elicit unsupported")
	}
	return u.elicit(req)
}

func (u *fakeUI) Confirm(_ context.Context, message string) (bool, error) {
	if u.confirm == nil {
		return false, errors.New("confirm unsupported")
	}
	return u.confirm(message)
}

func TestElicitFieldsFromSchema(t *testing.T) {
	schema := acp.ElicitationSchema{
		Type: acp.ElicitationSchemaTypeObject,
		Properties: testProperties(t, map[string]any{
			"question_0": map[string]any{
				"type":  "string",
				"title": "Color",
				"oneOf": []any{
					map[string]any{"const": "Red", "title": "Red", "description": "warm"},
					map[string]any{"const": "Blue", "title": "Blue"},
				},
			},
			"question_0_custom": map[string]any{
				"type": "string", "title": "Other",
				"_meta": map[string]any{"wingman": map[string]any{
					"customAnswerFor": "question_0",
				}},
			},
			"question_1": map[string]any{
				"type":        "array",
				"description": "Pick letters",
				"items":       map[string]any{"anyOf": []any{map[string]any{"const": "a"}, map[string]any{"const": "b"}}},
			},
		}),
		Required: []string{"question_0"},
	}

	fields := elicitFieldsFromSchema(schema)
	if len(fields) != 3 {
		t.Fatalf("fields = %#v", fields)
	}
	if fields[0].Name != "question_0" || !fields[0].Required || !fields[0].Strict ||
		len(fields[0].Enum) != 2 || fields[0].Enum[0] != "Red" || fields[0].EnumDescriptions[0] != "warm" {
		t.Errorf("enum field = %#v", fields[0])
	}
	if fields[1].Name != "question_0_custom" || fields[1].Strict || len(fields[1].Enum) != 0 || fields[1].CustomAnswerFor != "question_0" {
		t.Errorf("text field = %#v", fields[1])
	}
	if fields[2].Name != "question_1" || !fields[2].Multiple || len(fields[2].Enum) != 2 || fields[2].EnumDescriptions != nil {
		t.Errorf("array field = %#v", fields[2])
	}
}

// An agent may write its metadata fields under a namespace: the host reads a
// field by its name, whichever namespace it is in.
func TestMetadataFieldsMayBeNamespaced(t *testing.T) {
	schema := acp.ElicitationSchema{Properties: testProperties(t, map[string]any{
		"direct": map[string]any{"type": "string", "_meta": map[string]any{"example.com/customAnswerFor": "question_0"}},
		"nested": map[string]any{"type": "string", "_meta": map[string]any{"example.com/wingman": map[string]any{"customAnswerFor": "question_1"}}},
	})}
	fields := elicitFieldsFromSchema(schema)
	if len(fields) != 2 || fields[0].CustomAnswerFor != "question_0" || fields[1].CustomAnswerFor != "question_1" {
		t.Errorf("fields = %#v", fields)
	}

	option := acp.Meta{"example.com/permission": map[string]any{"changes": []any{
		map[string]any{"description": "Allow blue for this session"},
	}}}
	if got := permissionOptionDescription(option); got != "Allow blue for this session" {
		t.Errorf("option description = %q", got)
	}
}

func TestCreateElicitationFlow(t *testing.T) {
	form := &acp.CreateElicitationForm{
		Message: "Which color?",
		RequestedSchema: acp.ElicitationSchema{
			Type:       acp.ElicitationSchemaTypeObject,
			Properties: testProperties(t, map[string]any{"question_0": map[string]any{"type": "string"}}),
		},
	}

	a := &Agent{}
	resp, err := a.CreateElicitation(context.Background(), acp.CreateElicitationRequest{Form: form})
	if err != nil || resp.Decline == nil {
		t.Fatalf("headless should decline, got %#v err=%v", resp, err)
	}

	a.SetUI(&fakeUI{elicit: func(req tool.ElicitRequest) (tool.ElicitResult, error) {
		if req.Message != "Which color?" || len(req.Fields) != 1 {
			t.Errorf("request = %#v", req)
		}
		return tool.ElicitResult{Action: tool.ElicitAccept, Content: map[string]any{"question_0": "Blue"}}, nil
	}})
	resp, err = a.CreateElicitation(context.Background(), acp.CreateElicitationRequest{Form: form})
	if err != nil || resp.Accept == nil || (resp.Accept.Content["question_0"].String == nil || *resp.Accept.Content["question_0"].String != "Blue") {
		t.Fatalf("accept = %#v err=%v", resp, err)
	}

	a.SetUI(&fakeUI{elicit: func(tool.ElicitRequest) (tool.ElicitResult, error) {
		return tool.ElicitResult{Action: tool.ElicitDecline}, nil
	}})
	if resp, _ = a.CreateElicitation(context.Background(), acp.CreateElicitationRequest{Form: form}); resp.Decline == nil {
		t.Fatalf("decline = %#v", resp)
	}

	a.SetUI(&fakeUI{})
	if resp, _ = a.CreateElicitation(context.Background(), acp.CreateElicitationRequest{Form: form}); resp.Cancel == nil {
		t.Fatalf("elicit error should cancel, got %#v", resp)
	}
}

func TestFormElicitationUsesMetadataSessionWithConcurrentTurns(t *testing.T) {
	a := &Agent{sessions: map[string]*sessionState{
		"session-1": {id: "session-1", inflight: &turn{}},
		"session-2": {id: "session-2", inflight: &turn{}},
	}}
	seen := ""
	a.SetUI(&fakeUI{elicitContext: func(ctx context.Context, _ tool.ElicitRequest) (tool.ElicitResult, error) {
		seen = code.SessionIDFromContext(ctx)
		return tool.ElicitResult{Action: tool.ElicitDecline}, nil
	}})

	form := &acp.CreateElicitationForm{
		Session: &acp.ElicitationSessionScope{SessionId: "session-2"},
		Message: "Choose",
		RequestedSchema: acp.ElicitationSchema{
			Type:       acp.ElicitationSchemaTypeObject,
			Properties: map[string]acp.ElicitationPropertySchema{},
		},
	}
	if _, err := a.CreateElicitation(context.Background(), acp.CreateElicitationRequest{Form: form}); err != nil {
		t.Fatal(err)
	}
	if seen != "session-2" {
		t.Fatalf("elicitation session = %q, want session-2", seen)
	}
}

func TestRequestPermissionChoice(t *testing.T) {
	req := acp.RequestPermissionRequest{
		SessionId: "s1",
		Options: []acp.PermissionOption{
			{OptionId: "ask-0", Name: "Red", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: "ask-1", Name: "Blue", Kind: acp.PermissionOptionKindAllowOnce, Meta: acpjson.Metadata(map[string]any{
				"permission": map[string]any{"version": 1, "changes": []any{
					map[string]any{"description": "Allow blue for this session"},
				}},
			})},
			{OptionId: "ask-skip", Name: "Skip", Kind: acp.PermissionOptionKindRejectOnce},
		},
	}

	a := &Agent{}
	a.SetUI(&fakeUI{elicit: func(req tool.ElicitRequest) (tool.ElicitResult, error) {
		if len(req.Fields) != 1 || !req.Fields[0].Strict || len(req.Fields[0].Enum) != 3 {
			t.Errorf("choice field = %#v", req.Fields)
		}
		if got := req.Fields[0].EnumDescriptions; len(got) != 3 || got[1] != "Allow blue for this session" {
			t.Errorf("choice descriptions = %#v", got)
		}
		return tool.ElicitResult{Action: tool.ElicitAccept, Content: map[string]any{"choice": "Blue"}}, nil
	}})
	resp, err := a.RequestPermission(context.Background(), req)
	if err != nil || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "ask-1" {
		t.Fatalf("choice outcome = %#v err=%v", resp, err)
	}

	a.SetUI(&fakeUI{elicit: func(tool.ElicitRequest) (tool.ElicitResult, error) {
		return tool.ElicitResult{Action: tool.ElicitDecline}, nil
	}})
	resp, _ = a.RequestPermission(context.Background(), req)
	if resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "ask-skip" {
		t.Fatalf("decline should pick reject option, got %#v", resp)
	}

	a.SetUI(&fakeUI{confirm: func(string) (bool, error) { return true, nil }})
	resp, _ = a.RequestPermission(context.Background(), req)
	if resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "ask-0" {
		t.Fatalf("confirm fallback should pick first allow, got %#v", resp)
	}

	a = &Agent{}
	resp, _ = a.RequestPermission(context.Background(), req)
	if resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "ask-skip" {
		t.Fatalf("headless should choose the explicit reject option, got %#v", resp)
	}
}

func TestRequestPermissionHeadlessCancelsWithoutRejectOption(t *testing.T) {
	a := &Agent{}
	resp, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		Options: []acp.PermissionOption{{OptionId: "allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce}},
	})
	if err != nil || resp.Outcome.Cancelled == nil {
		t.Fatalf("headless permission response = %#v, err=%v", resp, err)
	}
}

func TestUnattendedSelectsAllowOnceWithoutUI(t *testing.T) {
	a := &Agent{sessions: map[string]*sessionState{
		"s1": modeSession("s1", code.UnattendedModeID),
	}}
	resp, err := a.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		SessionId: "s1",
		Options: []acp.PermissionOption{
			{OptionId: "once", Name: "Allow Once", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: "always", Name: "Always Allow", Kind: acp.PermissionOptionKindAllowAlways},
			{OptionId: "deny", Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce},
		},
	})
	if err != nil || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "once" {
		t.Fatalf("unattended permission = %#v, err=%v", resp, err)
	}
}

func TestUnattendedResolvesFormWithoutUI(t *testing.T) {
	a := &Agent{sessions: map[string]*sessionState{
		"s1": modeSession("s1", code.UnattendedModeID),
	}}
	resp, err := a.CreateElicitation(context.Background(), acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		Session: &acp.ElicitationSessionScope{SessionId: "s1"},
		Message: "Choose a color",
		RequestedSchema: acp.ElicitationSchema{
			Type: acp.ElicitationSchemaTypeObject,
			Properties: testProperties(t, map[string]any{
				"color": map[string]any{"type": "string", "enum": []any{"Blue", "Red"}},
			}),
			Required: []string{"color"},
		},
	}})
	if err != nil || resp.Accept == nil || (resp.Accept.Content["color"].String == nil || *resp.Accept.Content["color"].String != "Blue") {
		t.Fatalf("unattended elicitation = %#v, err=%v", resp, err)
	}
}

func testProperties(t *testing.T, fields map[string]any) map[string]acp.ElicitationPropertySchema {
	t.Helper()
	properties, err := acpjson.Properties(fields)
	if err != nil {
		t.Fatal(err)
	}
	return properties
}
