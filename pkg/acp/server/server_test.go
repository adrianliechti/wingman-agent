package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/session"
)

// recordingClient is the client's end of a connection. It counts a tool call
// as started by the update that gives it a title, which is how the agent
// announces one, and as completed by the update that sets that status.
type recordingClient struct {
	acptest.NoElicitation

	mu            sync.Mutex
	toolStarts    int
	toolCompletes int
	startIDs      []acp.ToolCallId
	completeIDs   []acp.ToolCallId
	permissionIDs []acp.ToolCallId
	updates       chan struct{}
}

func TestNotifyContentPreservesToolFailureStatus(t *testing.T) {
	var update acp.SessionUpdate
	notifyContent(func(got acp.SessionUpdate) { update = got }, harness.RoleAssistant, harness.Content{
		ToolResult: &harness.ToolResult{ID: "call-1", Name: "shell", Content: tool.TextContent("failed"), IsError: true},
	})

	if update.ToolCallUpdate == nil || update.ToolCallUpdate.Status.Ptr() == nil {
		t.Fatalf("tool update = %+v", update.ToolCallUpdate)
	}
	if got := *update.ToolCallUpdate.Status.Ptr(); got != acp.ToolCallStatusFailed {
		t.Fatalf("tool status = %q, want %q", got, acp.ToolCallStatusFailed)
	}
}

func TestNotifyContentPreservesOrderedToolImages(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	content := tool.Content{
		tool.TextBlock("before"),
		{Image: &tool.ImageContent{MIMEType: "image/png", Data: pngBytes.Bytes()}},
		tool.TextBlock("after"),
	}
	var update acp.SessionUpdate
	notifyContent(func(got acp.SessionUpdate) { update = got }, harness.RoleAssistant, harness.Content{
		ToolResult: &harness.ToolResult{ID: "image-call", Content: content, IsError: true},
	})
	call := update.ToolCallUpdate
	if call == nil || call.ToolCallId != "image-call" || call.Status.Ptr() == nil || *call.Status.Ptr() != acp.ToolCallStatusFailed || len(acptest.Value(call.Content)) != 3 {
		t.Fatalf("unexpected update: %+v", call)
	}
	for i, block := range acptest.Value(call.Content) {
		if block.Content == nil {
			t.Fatalf("missing block %d", i)
		}
	}
	first, img, last := acptest.Value(call.Content)[0].Content.Content.Text, acptest.Value(call.Content)[1].Content.Content.Image, acptest.Value(call.Content)[2].Content.Content.Text
	if first == nil || first.Text != "before" || last == nil || last.Text != "after" || img == nil || img.MimeType != "image/png" || img.Data != base64.StdEncoding.EncodeToString(pngBytes.Bytes()) {
		t.Fatalf("lost content or order: %+v", call.Content)
	}
}

func TestNotifyContentIgnoresPartialToolCall(t *testing.T) {
	called := false
	notifyContent(func(acp.SessionUpdate) { called = true }, harness.RoleAssistant, harness.Content{
		ToolCall: &harness.ToolCall{ID: "call-1", Name: "shell", Partial: true},
	})
	if called {
		t.Fatal("partial tool call was sent to ACP")
	}
}

func TestNotifyContentPreservesMixedTextAndImage(t *testing.T) {
	var updates []acp.SessionUpdate
	notifyContent(func(update acp.SessionUpdate) { updates = append(updates, update) }, harness.RoleUser, harness.Content{
		Text: "describe this",
		File: &harness.File{Data: "data:image/png;base64,AA=="},
	})
	if len(updates) != 2 || updates[0].UserMessageChunk == nil || updates[0].UserMessageChunk.Content.Text == nil ||
		updates[0].UserMessageChunk.Content.Text.Text != "describe this" || updates[1].UserMessageChunk == nil ||
		updates[1].UserMessageChunk.Content.Image == nil || updates[1].UserMessageChunk.Content.Image.Data != "AA==" {
		t.Fatalf("updates = %#v", updates)
	}
}

func TestNotifyContentPreservesAssistantImage(t *testing.T) {
	var update acp.SessionUpdate
	notifyContent(func(got acp.SessionUpdate) { update = got }, harness.RoleAssistant, harness.Content{
		File: &harness.File{Data: "data:image/png;base64,AA=="},
	})
	if update.AgentMessageChunk == nil || update.AgentMessageChunk.Content.Image == nil ||
		update.AgentMessageChunk.Content.Image.Data != "AA==" {
		t.Fatalf("assistant image update = %#v", update)
	}
}

func TestNotifyContentUsesCompactFilePresentation(t *testing.T) {
	var update acp.SessionUpdate
	notifyContent(func(got acp.SessionUpdate) { update = got }, harness.RoleAssistant, harness.Content{
		ToolCall: &harness.ToolCall{
			ID: "read-1", Name: "read",
			Args: `{"file_path":"/workspace/main.go","offset":12,"limit":4}`,
		},
	})

	call := update.ToolCall
	if call == nil || call.Title != "Read file" || call.Kind != acp.ToolKindRead {
		t.Fatalf("tool call = %#v", call)
	}
	if len(call.Locations) != 1 || call.Locations[0].Path != "/workspace/main.go" ||
		call.Locations[0].Line == nil || *call.Locations[0].Line != 12 {
		t.Fatalf("locations = %#v", call.Locations)
	}
	args := jsonObject(call.RawInput)
	if args == nil || args["limit"] != json.Number("4") || args["offset"] != nil || args["file_path"] != nil || args["path"] != nil {
		t.Fatalf("display input = %#v", call.RawInput)
	}
}

func TestNotifyContentSendsCommandAsHint(t *testing.T) {
	var update acp.SessionUpdate
	notifyContent(func(got acp.SessionUpdate) { update = got }, harness.RoleAssistant, harness.Content{
		ToolCall: &harness.ToolCall{ID: "exec-1", Name: "exec", Args: `{"command":"go test ./...","wait":30}`},
	})

	call := update.ToolCall
	if call == nil || call.Meta[acp.MetaKey("hint")] != "go test ./..." {
		t.Fatalf("tool call = %#v", call)
	}
	if args := jsonObject(call.RawInput); args["command"] != nil || args["wait"] != json.Number("30") {
		t.Fatalf("display input = %#v", call.RawInput)
	}
}

func TestNotifyContentDoesNotRepeatEditPayload(t *testing.T) {
	var update acp.SessionUpdate
	notifyContent(func(got acp.SessionUpdate) { update = got }, harness.RoleAssistant, harness.Content{
		ToolCall: &harness.ToolCall{
			ID: "edit-1", Name: "edit",
			Args: `{"file_path":"/workspace/main.go","old_string":"before","new_string":"after"}`,
		},
	})

	call := update.ToolCall
	if call == nil || call.Title != "Edit file" || len(call.Locations) != 1 {
		t.Fatalf("tool call = %#v", call)
	}
	if call.RawInput != nil {
		t.Fatalf("edit payload duplicated its diff/result: %#v", call.RawInput)
	}
}

func TestRetainSessionQueuesPromptsAndHonorsWaitingContext(t *testing.T) {
	const id = acp.SessionId("session-1")
	w := &workspaceEntry{refs: 1}
	s := &Server{sessions: map[acp.SessionId]*sessionEntry{
		id: {id: id, workspace: w},
	}}
	s.workspaceRefs.Add(w.refs)

	_, finishFirst, err := s.retainSession(context.Background(), id, func() {})
	if err != nil {
		t.Fatal(err)
	}
	type retained struct {
		finish func()
		err    error
	}
	second := make(chan retained, 1)
	go func() {
		_, finish, err := s.retainSession(context.Background(), id, func() {})
		second <- retained{finish: finish, err: err}
	}()
	select {
	case got := <-second:
		t.Fatalf("second prompt was not queued: %v", got.err)
	case <-time.After(20 * time.Millisecond):
	}

	waitCtx, cancelWait := context.WithCancel(context.Background())
	cancelWait()
	if _, _, err := s.retainSession(waitCtx, id, func() {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting prompt error = %v, want context.Canceled", err)
	}

	finishFirst()
	var got retained
	select {
	case got = <-second:
	case <-time.After(time.Second):
		t.Fatal("queued prompt did not start after the prior prompt finished")
	}
	if got.err != nil || got.finish == nil {
		t.Fatalf("queued prompt = %#v", got)
	}
	got.finish()
	// Prompt retains are normally paired with the Prompt method's deferred
	// workspace releases. Keep that invariant in this isolated lifecycle test.
	s.releaseWorkspace(w)
	s.releaseWorkspace(w)
}

func TestReplaceLoadedSessionSwapsWorkspaceAndRejectsBusySession(t *testing.T) {
	const id = acp.SessionId("session-1")
	oldAgent := &agent.Agent{}
	newAgent := &agent.Agent{}
	oldWorkspace := &workspaceEntry{agent: oldAgent, key: "old", refs: 2}
	newWorkspace := &workspaceEntry{agent: newAgent, key: "new", refs: 1}
	oldSession := &sessionEntry{id: id, agent: oldAgent, workspace: oldWorkspace}
	s := &Server{
		sessions:    map[acp.SessionId]*sessionEntry{id: oldSession},
		sessionDirs: map[acp.SessionId]string{id: "old-dir"},
		workspaces: map[string]*workspaceEntry{
			"old": oldWorkspace,
			"new": newWorkspace,
		},
	}
	s.workspaceRefs.Add(oldWorkspace.refs + newWorkspace.refs)

	if err := s.replaceLoadedSession(id, newWorkspace); err != nil {
		t.Fatal(err)
	}
	if got := s.lookupSession(id); got == oldSession || got.workspace != newWorkspace || got.agent != newAgent {
		t.Fatalf("replacement session = %#v", got)
	}
	if oldWorkspace.refs != 1 || newWorkspace.refs != 1 {
		t.Fatalf("workspace refs = old:%d new:%d", oldWorkspace.refs, newWorkspace.refs)
	}

	busy := s.lookupSession(id)
	busy.cancel = func() {}
	thirdWorkspace := &workspaceEntry{agent: &agent.Agent{}, key: "third", refs: 1}
	if err := s.replaceLoadedSession(id, thirdWorkspace); err == nil {
		t.Fatal("busy session was replaced")
	}
	if s.lookupSession(id) != busy || thirdWorkspace.refs != 1 {
		t.Fatal("failed replacement changed session ownership")
	}
}

func (c *recordingClient) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.mu.Lock()
	if p.Subject != nil && p.Subject.ToolCall != nil {
		c.permissionIDs = append(c.permissionIDs, p.Subject.ToolCall.ToolCall.ToolCallId)
	}
	c.mu.Unlock()
	if len(p.Options) == 0 {
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(p.Options[0].OptionId)}, nil
}

func (c *recordingClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	u := n.Update.ToolCallUpdate
	if u == nil {
		return nil
	}
	c.mu.Lock()
	if !u.Title.IsUnset() {
		c.toolStarts++
		c.startIDs = append(c.startIDs, u.ToolCallId)
	}
	if acptest.Value(u.Status) == acp.ToolCallStatusCompleted {
		c.toolCompletes++
		c.completeIDs = append(c.completeIDs, u.ToolCallId)
	}
	c.mu.Unlock()
	if c.updates != nil {
		c.updates <- struct{}{}
	}
	return nil
}

func TestACPConfirmAnnouncesPermissionLifecycle(t *testing.T) {
	client := &recordingClient{updates: make(chan struct{}, 2)}
	s, _, id := e2eConnection(t, client, func(http.ResponseWriter, *http.Request) {})

	ctx, cancel := context.WithTimeout(code.WithSessionID(context.Background(), string(id)), 2*time.Second)
	defer cancel()
	allowed, err := s.Confirm(ctx, "Run command?")
	if err != nil {
		t.Fatal(err)
	}
	if !allowed {
		t.Fatal("permission was not allowed")
	}
	for range 2 {
		select {
		case <-client.updates:
		case <-ctx.Done():
			t.Fatal("timed out waiting for permission lifecycle updates")
		}
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.startIDs) != 1 || len(client.permissionIDs) != 1 || len(client.completeIDs) != 1 {
		t.Fatalf("permission lifecycle = starts:%v requests:%v completes:%v", client.startIDs, client.permissionIDs, client.completeIDs)
	}
	if client.startIDs[0] != client.permissionIDs[0] || client.startIDs[0] != client.completeIDs[0] {
		t.Fatalf("permission lifecycle IDs differ: starts:%v requests:%v completes:%v", client.startIDs, client.permissionIDs, client.completeIDs)
	}
}

func TestACPConfirmAttachesToShownToolCall(t *testing.T) {
	client := &recordingClient{updates: make(chan struct{}, 4)}
	s, _, id := e2eConnection(t, client, func(http.ResponseWriter, *http.Request) {})
	s.lookupSession(id).track(acp.StartToolCall("call-1", "Run tests", acp.WithStartStatus(acp.ToolCallStatusInProgress)))

	ctx, cancel := context.WithTimeout(code.WithSessionID(context.Background(), string(id)), 2*time.Second)
	defer cancel()
	if allowed, err := s.Confirm(tool.WithProgressCall(ctx, "call-1"), "Run command?"); err != nil || !allowed {
		t.Fatalf("Confirm = %v, %v", allowed, err)
	}
	// A call the client was never shown, like a subagent's, gets its own card.
	if allowed, err := s.Confirm(tool.WithProgressCall(ctx, "subagent-call"), "Run command?"); err != nil || !allowed {
		t.Fatalf("Confirm = %v, %v", allowed, err)
	}
	for range 2 {
		select {
		case <-client.updates:
		case <-ctx.Done():
			t.Fatal("timed out waiting for permission updates")
		}
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.permissionIDs) != 2 || client.permissionIDs[0] != "call-1" {
		t.Fatalf("permission requests = %v, want call-1 first", client.permissionIDs)
	}
	card := client.permissionIDs[1]
	if card == "subagent-call" || !slices.Equal(client.startIDs, []acp.ToolCallId{card}) || !slices.Equal(client.completeIDs, []acp.ToolCallId{card}) {
		t.Fatalf("permission cards = starts:%v completes:%v requests:%v", client.startIDs, client.completeIDs, client.permissionIDs)
	}
}

func TestACPAdvertisedElicitationFailureCancelsInsteadOfAcceptingDefaults(t *testing.T) {
	agentSide, clientSide := net.Pipe()
	defer agentSide.Close()
	defer clientSide.Close()

	s := &Server{}
	acp.NewAgentConnection(s, agentSide, agentSide)
	s.formElicitation.Store(true)
	_ = acp.NewClientSideConnection(&recordingClient{}, clientSide, clientSide)

	ctx, cancel := context.WithTimeout(code.WithSessionID(context.Background(), "session-1"), 2*time.Second)
	defer cancel()
	result, err := s.Elicit(ctx, tool.ElicitRequest{Fields: []tool.ElicitField{{
		Name:    "answer",
		Default: "fabricated",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != tool.ElicitCancel {
		t.Fatalf("elicitation action = %q, want cancel", result.Action)
	}
}

func TestACPDeleteListedSessionWithoutLoading(t *testing.T) {
	testenv.WingmanHome(t)
	cwd := t.TempDir()
	dir := code.SessionsDir(cwd)
	const id = "listed-session"
	if err := session.Save(dir, id, harness.State{Messages: []harness.Message{{
		Role: harness.RoleUser,
		Content: []harness.Content{{
			Text: "hello",
		}},
	}}}); err != nil {
		t.Fatal(err)
	}

	s := &Server{
		sessions:   map[acp.SessionId]*sessionEntry{},
		workspaces: map[string]*workspaceEntry{},
	}
	init, err := s.Initialize(context.Background(), acp.InitializeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if init.Capabilities == nil || init.Capabilities.Session == nil || init.Capabilities.Session.Delete == nil {
		t.Fatal("session/delete is not advertised")
	}
	listed, err := s.ListSessions(context.Background(), acp.ListSessionsRequest{Cwd: &cwd})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Sessions) != 1 || listed.Sessions[0].SessionId != id {
		t.Fatalf("listed sessions = %+v, want %q", listed.Sessions, id)
	}

	params := acp.DeleteSessionRequest{SessionId: id}
	if _, err := s.DeleteSession(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Load(dir, id); err == nil {
		t.Fatal("deleted session is still loadable")
	}
	if _, err := s.DeleteSession(context.Background(), params); err != nil {
		t.Fatalf("idempotent delete: %v", err)
	}
}

func TestACPTaskTurnWritesFileAndReportsUsage(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	workdir := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatal(err)
	}
	unsetEnv(t, "WINGMAN_URL")
	unsetEnv(t, "WINGMAN_TOKEN")
	unsetEnv(t, "WINGMAN_MODEL")
	t.Setenv("OPENAI_API_KEY", "test-key")
	t.Setenv("OPENAI_DEFAULT_MODEL", "gpt-5.4")

	var responseCalls atomic.Int64
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-5.4","object":"model","created":0,"owned_by":"test"}]}`))
		case "/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			call := responseCalls.Add(1)
			if call == 1 {
				writeSSE(t, w, map[string]any{
					"type":            "response.output_item.done",
					"sequence_number": 1,
					"output_index":    0,
					"item": map[string]any{
						"type":      "function_call",
						"id":        "fc_1",
						"call_id":   "call_1",
						"name":      "edit",
						"arguments": fmt.Sprintf(`{"edits":[{"file_path":%q,"old_string":"","new_string":"benchmark-ready\n"}]}`, filepath.Join(workdir, "solution.txt")),
						"status":    "completed",
					},
				})
				writeSSE(t, w, completedEvent(2, 11, 2, 1, 3, 1, nil))
				return
			}
			writeSSE(t, w, completedEvent(1, 13, 4, 2, 5, 2, []map[string]any{{
				"type":   "message",
				"id":     "msg_1",
				"role":   "assistant",
				"status": "completed",
				"phase":  "final_answer",
				"content": []map[string]any{{
					"type":        "output_text",
					"text":        "done",
					"annotations": []any{},
				}},
			}}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer modelServer.Close()
	t.Setenv("OPENAI_BASE_URL", modelServer.URL)

	cfg, err := agent.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		config:     cfg,
		sessions:   map[acp.SessionId]*sessionEntry{},
		workspaces: map[string]*workspaceEntry{},
	}

	agentSide, clientSide := net.Pipe()
	defer agentSide.Close()
	defer clientSide.Close()
	acp.NewAgentConnection(s, agentSide, agentSide)
	client := &recordingClient{}
	conn := acp.NewClientSideConnection(client, clientSide, clientSide)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := conn.Initialize(ctx, testClientInfo); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: workdir})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	response, err := conn.Prompt(ctx, acp.PromptRequest{
		SessionId: session.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("Create solution.txt for the benchmark.")},
	}, nil)
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if response.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q, want end_turn", response.StopReason)
	}
	if response.Usage == nil {
		t.Fatal("turn result did not include usage")
	}
	if response.Usage.InputTokens != 15 || response.Usage.OutputTokens != 5 || response.Usage.TotalTokens != 32 {
		t.Fatalf("usage = %+v, want input=15 output=5 total=32", *response.Usage)
	}
	if response.Usage.CachedReadTokens == nil || *response.Usage.CachedReadTokens != 6 {
		t.Fatalf("cache-read usage = %v, want 6", response.Usage.CachedReadTokens)
	}
	if response.Usage.CachedWriteTokens == nil || *response.Usage.CachedWriteTokens != 3 {
		t.Fatalf("cache-write usage = %v, want 3", response.Usage.CachedWriteTokens)
	}
	if response.Usage.ThoughtTokens == nil || *response.Usage.ThoughtTokens != 3 {
		t.Fatalf("reasoning usage = %v, want 3", response.Usage.ThoughtTokens)
	}
	content, err := os.ReadFile(filepath.Join(workdir, "solution.txt"))
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if string(content) != "benchmark-ready\n" {
		t.Fatalf("result content = %q", content)
	}
	client.mu.Lock()
	starts, completes := client.toolStarts, client.toolCompletes
	client.mu.Unlock()
	if starts != 1 || completes != 1 {
		t.Fatalf("tool events = starts:%d completes:%d, want 1 each", starts, completes)
	}
	if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatalf("close session: %v", err)
	}
	if got := responseCalls.Load(); got != 2 {
		t.Fatalf("model response calls = %d, want 2", got)
	}
}

func unsetEnv(t *testing.T, name string) {
	t.Helper()
	value, present := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if present {
			_ = os.Setenv(name, value)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

func writeSSE(t *testing.T, w http.ResponseWriter, event map[string]any) {
	t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
}

func completedEvent(sequence, input, cached, cacheWrite, output, reasoning int, items []map[string]any) map[string]any {
	response := map[string]any{
		"usage": map[string]any{
			"input_tokens": input,
			"input_tokens_details": map[string]any{
				"cached_tokens":      cached,
				"cache_write_tokens": cacheWrite,
			},
			"output_tokens": output,
			"output_tokens_details": map[string]any{
				"reasoning_tokens": reasoning,
			},
			"total_tokens": input + output,
		},
	}
	if items != nil {
		response["output"] = items
	}
	return map[string]any{
		"type":            "response.completed",
		"sequence_number": sequence,
		"response":        response,
	}
}

func TestTokenCountSaturates(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	if got := tokenCount(-1); got != 0 {
		t.Fatalf("negative count = %d, want 0", got)
	}
	if got := addTokenCounts(maxInt, 1); got != maxInt {
		t.Fatalf("saturated sum = %d, want %d", got, maxInt)
	}
	if got := tokenCount(42); got != 42 {
		t.Fatalf("ordinary token count = %d, want 42", got)
	}
}

// The session's mode is its last config option, and is set like the others.
func TestSessionModeIsTheLastConfigOption(t *testing.T) {
	s := newContractServer(t).(*contractServer)
	t.Cleanup(func() { _ = s.Close() })
	ctx := t.Context()
	created, err := s.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	mode := func(options []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
		t.Helper()
		if len(options) == 0 {
			t.Fatal("no config options")
		}
		last := options[len(options)-1].Select
		if last == nil || last.ConfigId != acp.ModeConfigID || last.Category == nil || *last.Category != acp.SessionConfigOptionCategoryMode {
			t.Fatalf("last config option = %+v, want the mode select", options[len(options)-1])
		}
		for _, option := range options[:len(options)-1] {
			if option.ID() == acp.ModeConfigID {
				t.Fatalf("mode option is listed twice: %+v", options)
			}
		}
		return last
	}
	initial := mode(created.ConfigOptions)
	var values []acp.SessionConfigValueId
	for _, choice := range acp.ConfigValues(initial.Options) {
		if choice.Name == "" || choice.Description == nil || *choice.Description == "" {
			t.Fatalf("mode choice = %+v", choice)
		}
		values = append(values, choice.Value)
	}
	if initial.CurrentValue != code.AgentModeID || !slices.Equal(values, []acp.SessionConfigValueId{code.AgentModeID, code.PlanModeID}) {
		t.Fatalf("mode select = current %q of %q", initial.CurrentValue, values)
	}

	set := func(value acp.SessionConfigValueId) (acp.SetSessionConfigOptionResponse, error) {
		return s.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: created.SessionId, ConfigId: acp.ModeConfigID, Value: value,
		}})
	}
	changed, err := set(code.PlanModeID)
	if err != nil {
		t.Fatal(err)
	}
	if got := mode(changed.ConfigOptions).CurrentValue; got != code.PlanModeID || len(changed.ConfigOptions) != len(created.ConfigOptions) {
		t.Fatalf("after selecting plan: mode %q, options %+v", got, changed.ConfigOptions)
	}
	if modes, current := s.lookupSession(created.SessionId).agent.Modes(string(created.SessionId)); current != code.PlanModeID {
		t.Fatalf("agent mode = %q of %+v", current, modes)
	}

	var rpcErr *acp.RequestError
	if _, err := set("no-such-mode"); !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeInvalidParams {
		t.Fatalf("unknown mode: %v", err)
	}
	resumed, err := s.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: created.SessionId, Cwd: s.lookupSession(created.SessionId).workspace.ws.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	if got := mode(resumed.ConfigOptions).CurrentValue; got != code.PlanModeID {
		t.Fatalf("resumed session reports mode %q", got)
	}
}
