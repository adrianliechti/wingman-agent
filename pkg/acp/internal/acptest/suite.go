package acptest

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

const (
	NormalPrompt = "ACP_CONTRACT_NORMAL"
	CancelPrompt = "ACP_CONTRACT_CANCEL"
	NormalText   = "ACP_CONTRACT_OK"
	CancelText   = "ACP_CONTRACT_BLOCKING"
)

// Agent is the agent under test.
type Agent = acp.Agent

type closer interface {
	Close() error
}

type Factory func(*testing.T) Agent

func CommandHelper(t *testing.T, testName, envKey string) (path, dir string, env []string) {
	t.Helper()
	dir = t.TempDir()
	if runtime.GOOS == "windows" {
		return windowsCommandHelper(t, testName), dir, append(os.Environ(), envKey+"=1")
	}
	path = filepath.Join(dir, "acp-contract-helper")
	binary := "'" + strings.ReplaceAll(os.Args[0], "'", "'\\''") + "'"
	body := fmt.Sprintf("#!/bin/sh\nexec %s -test.run '^%s$' -- \"$@\"\n", binary, testName)
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, dir, append(os.Environ(), envKey+"=1")
}

// Connect serves agent to client over an in-memory connection and returns
// the client's end. The test's cleanup closes the agent, when it has a Close
// method, and then the connection.
func Connect(t *testing.T, agent acp.Agent, client acp.Client) *acp.ClientSideConnection {
	t.Helper()
	agentSide, clientSide := net.Pipe()
	acp.NewAgentConnection(agent, agentSide, agentSide)
	conn := acp.NewClientSideConnection(client, clientSide, clientSide)
	t.Cleanup(func() {
		if c, ok := agent.(closer); ok {
			_ = c.Close()
		}
		_ = agentSide.Close()
		_ = clientSide.Close()
	})
	return conn
}

func Run(t *testing.T, factory Factory) {
	t.Helper()
	t.Run("initialize", func(t *testing.T) { testInitialize(t, factory) })
	t.Run("session_contract", func(t *testing.T) { testSessionContract(t, factory) })
	t.Run("cancel_contract", func(t *testing.T) { testCancelContract(t, factory) })
	t.Run("prompt_after_cancel_contract", func(t *testing.T) { testPromptAfterCancelContract(t, factory) })
	t.Run("retry_during_turn_contract", func(t *testing.T) { testRetryDuringTurnContract(t, factory) })
	t.Run("concurrent_sessions_contract", func(t *testing.T) { testConcurrentSessionsContract(t, factory) })
	t.Run("steering_contract", func(t *testing.T) { testSteeringContract(t, factory) })
	t.Run("auth_contract", func(t *testing.T) { testAuthContract(t, factory) })
	t.Run("unknown_session_contract", func(t *testing.T) { testUnknownSessionContract(t, factory) })
	t.Run("failed_resume_contract", func(t *testing.T) { testFailedResumeContract(t, factory) })
	t.Run("resume_during_turn_contract", func(t *testing.T) { testResumeDuringTurnContract(t, factory) })
	t.Run("close_during_turn_contract", func(t *testing.T) { testCloseDuringTurnContract(t, factory) })
	t.Run("list_contract", func(t *testing.T) { testListContract(t, factory) })
}

type harness struct {
	conn   *acp.ClientSideConnection
	client *recordingClient
}

func newHarness(t *testing.T, factory Factory) *harness {
	t.Helper()
	client := newRecordingClient()
	return &harness{conn: Connect(t, factory(t), client), client: client}
}

func initialize(t *testing.T, h *harness) acp.InitializeResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := h.conn.Initialize(ctx, acp.InitializeRequest{
		Info: acp.Implementation{Name: "contract-test", Version: "1"},
		Capabilities: &acp.ClientCapabilities{
			Elicitation: &acp.ElicitationCapabilities{Form: &acp.Capability{}, Url: &acp.Capability{}},
		},
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return resp
}

// sessionCapabilities returns what the agent advertised for sessions, with
// the optional groups filled in so callers can test single capabilities.
func sessionCapabilities(init acp.InitializeResponse) acp.SessionCapabilities {
	var caps acp.SessionCapabilities
	if init.Capabilities != nil && init.Capabilities.Session != nil {
		caps = *init.Capabilities.Session
	}
	if caps.Prompt == nil {
		caps.Prompt = &acp.PromptCapabilities{}
	}
	if caps.Mcp == nil {
		caps.Mcp = &acp.McpCapabilities{}
	}
	return caps
}

func testInitialize(t *testing.T, factory Factory) {
	h := newHarness(t, factory)
	resp := initialize(t, h)
	if resp.ProtocolVersion != acp.ProtocolVersionNumber {
		t.Fatalf("protocol version = %d, want %d", resp.ProtocolVersion, acp.ProtocolVersionNumber)
	}
	if resp.Info.Name == "" || resp.Info.Version == "" {
		t.Fatalf("invalid info: %#v", resp.Info)
	}
	if caps := sessionCapabilities(resp); caps.Mcp.Stdio == nil {
		t.Fatal("stdio MCP servers are not advertised")
	}
	seen := map[acp.AuthMethodId]bool{}
	for _, method := range resp.AuthMethods {
		if id := method.ID(); id == "" || seen[id] {
			t.Fatalf("empty or duplicate auth method id %q", id)
		} else {
			seen[id] = true
		}
	}
}

func testSessionContract(t *testing.T, factory Factory) {
	h := newHarness(t, factory)
	caps := sessionCapabilities(initialize(t, h))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := h.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: "relative"}); err == nil {
		t.Fatal("session/new accepted a relative cwd")
	}
	// A server without a transport cannot be told apart from one whose
	// transport is unknown.
	if _, err := h.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir(), McpServers: []acp.McpServer{
		{Other: json.RawMessage(`{"name":"contract-untyped"}`)},
	}}); err == nil {
		t.Fatal("session/new accepted an MCP server without a transport")
	}
	if caps.AdditionalDirectories != nil {
		if _, err := h.conn.NewSession(ctx, acp.NewSessionRequest{
			Cwd: t.TempDir(), AdditionalDirectories: []string{"relative"},
		}); err == nil {
			t.Fatal("session/new accepted a relative additional directory")
		}
	}
	if caps.Mcp.Http == nil {
		if _, err := h.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir(), McpServers: []acp.McpServer{
			{Http: &acp.McpServerHttp{Name: "contract-http", Url: "https://example.invalid/mcp"}},
		}}); err == nil {
			t.Fatal("session/new accepted an HTTP MCP server that is not advertised")
		}
	}

	newReq := acp.NewSessionRequest{Cwd: t.TempDir()}
	if caps.AdditionalDirectories != nil {
		newReq.AdditionalDirectories = []string{t.TempDir()}
	}
	if caps.Mcp.Http != nil {
		newReq.McpServers = append(newReq.McpServers, acp.McpServer{Http: &acp.McpServerHttp{Name: "contract-http", Url: "https://example.invalid/mcp"}})
	}

	if caps.Options != nil {
		checkOptions(t, ctx, h, newReq.Cwd, nil)
		newReq.ConfigOptions = []acp.InitialSessionConfigOption{
			{ConfigId: "removed", Boolean: new(false)},
			{ConfigId: "model", ValueId: new(acp.SessionConfigValueId("removed"))},
			{ConfigId: "effort", ValueId: new(acp.SessionConfigValueId("medium"))},
		}
	}
	session, err := h.conn.NewSession(ctx, newReq)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if session.SessionId == "" {
		t.Fatal("session/new returned an empty sessionId")
	}
	validateConfigOptions(t, session.ConfigOptions)
	validateCommands(t, session.AvailableCommands)
	if caps.Options != nil {
		options := checkOptions(t, ctx, h, newReq.Cwd, &session.SessionId)
		for _, list := range [][]acp.SessionConfigOption{session.ConfigOptions, options} {
			if !slices.ContainsFunc(list, func(o acp.SessionConfigOption) bool {
				return o.Select != nil && o.Select.ConfigId == "effort" && o.Select.CurrentValue == "medium"
			}) {
				t.Fatal("initial effort was not applied")
			}
		}
	}

	if caps.Title != nil {
		checkTitle(t, ctx, h, newReq.Cwd, session.SessionId, true)
	}
	// Setting every option to the value it has, the mode among them, changes
	// nothing and answers with the whole list.
	for _, option := range session.ConfigOptions {
		var req acp.SetSessionConfigOptionRequest
		switch {
		case option.Select != nil:
			req.ValueId = &acp.SetSessionConfigOptionValueId{SessionId: session.SessionId, ConfigId: option.Select.ConfigId, Value: option.Select.CurrentValue}
		case option.Boolean != nil:
			req.Boolean = &acp.SetSessionConfigOptionBoolean{SessionId: session.SessionId, ConfigId: option.Boolean.ConfigId, Value: option.Boolean.CurrentValue}
		default:
			t.Fatal("config option has no variant")
		}
		resp, err := h.conn.SetSessionConfigOption(ctx, req)
		if err != nil {
			t.Fatalf("round-trip config option %q: %v", option.ID(), err)
		}
		validateConfigOptions(t, resp.ConfigOptions)
		if got, want := configIDs(resp.ConfigOptions), configIDs(session.ConfigOptions); !slices.Equal(got, want) {
			t.Fatalf("round-trip of config option %q answered with the options %q, want %q", option.ID(), got, want)
		}
	}
	for _, option := range session.ConfigOptions {
		if option.Select == nil {
			continue
		}
		if _, err := h.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: session.SessionId, ConfigId: option.Select.ConfigId, Value: "acp-contract-bogus-value",
		}}); err == nil {
			t.Fatalf("config option %q accepted an unknown value", option.Select.ConfigId)
		}
	}
	prompt := []acp.ContentBlock{
		acp.TextBlock(NormalPrompt),
		acp.ResourceLinkBlock("contract.txt", "file:///contract/context.txt"),
	}
	if caps.Prompt.Image != nil {
		prompt = append(prompt, acp.ImageBlock("AA==", "image/png"))
	}
	if caps.Prompt.EmbeddedContext != nil {
		mime := "text/plain"
		prompt = append(prompt, acp.ResourceBlock(acp.EmbeddedResourceResource{
			TextResourceContents: &acp.TextResourceContents{
				Uri: "file:///contract/context.txt", MimeType: &mime, Text: "contract context",
			},
		}))
	}
	var accepted acp.MessageId
	result, err := h.conn.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: prompt}, func(id acp.MessageId) { accepted = id })
	if err != nil {
		t.Fatalf("session/prompt: %v", err)
	}
	if result.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q, want end_turn", result.StopReason)
	}
	validateUsage(t, result.Usage)
	updates := h.client.snapshot()
	validateUpdates(t, session.SessionId, updates)
	validateTurns(t, updates, []acp.MessageId{accepted}, []acp.StopReason{acp.StopReasonEndTurn})
	if !containsText(updates, NormalText) {
		t.Fatalf("agent output did not contain %q", NormalText)
	}
	if !containsToolCall(updates) {
		t.Fatal("contract backend did not exercise the ACP tool-call lifecycle")
	}
	if caps.Title != nil {
		checkTitle(t, ctx, h, newReq.Cwd, session.SessionId, true)
	}

	if caps.Fork != nil {
		var cursor *string
		for _, n := range updates {
			if u := n.Update.CursorUpdate; u != nil && Value(u.Capabilities).Fork != nil {
				if u.Anchor == nil || u.Anchor.Position != "after" || u.CursorId == "" {
					t.Fatalf("invalid fork cursor: %+v", u)
				}
				cursor = &u.CursorId
			}
		}
		if cursor == nil {
			t.Fatal("missing fork cursor at the end of a completed turn")
		}
		forkUpdateStart := len(h.client.snapshot())
		forked, err := h.conn.ForkSession(ctx, acp.ForkSessionRequest{
			CursorId:              cursor,
			SessionId:             session.SessionId,
			Cwd:                   newReq.Cwd,
			AdditionalDirectories: newReq.AdditionalDirectories,
			McpServers:            newReq.McpServers,
		})
		if err != nil {
			t.Fatalf("session/fork advertised but failed: %v", err)
		}
		if forked.SessionId == "" || forked.SessionId == session.SessionId {
			t.Fatalf("session/fork returned invalid sessionId %q", forked.SessionId)
		}
		validateConfigOptions(t, forked.ConfigOptions)
		validateCommands(t, forked.AvailableCommands)
		forkUpdates := h.client.snapshot()[forkUpdateStart:]
		// A parent can advertise commands independently of its fork.
		forkUpdates = slices.DeleteFunc(forkUpdates, func(n acp.SessionNotification) bool {
			return n.SessionId == session.SessionId && n.Update.AvailableCommandsUpdate != nil
		})
		validateUpdates(t, forked.SessionId, forkUpdates)
		if _, err := h.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: forked.SessionId}); err != nil {
			t.Fatalf("close forked session: %v", err)
		}
		if _, err := h.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: forked.SessionId}); err != nil {
			t.Fatalf("idempotent close of forked session: %v", err)
		}
	} else if _, err := h.conn.ForkSession(ctx, acp.ForkSessionRequest{SessionId: session.SessionId, Cwd: newReq.Cwd}); err == nil {
		t.Fatal("session/fork succeeded without being advertised")
	}

	if _, err := h.conn.ListSessions(ctx, acp.ListSessionsRequest{}); err != nil {
		t.Fatalf("session/list: %v", err)
	}
	if _, err := h.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatalf("session/close: %v", err)
	}
	if _, err := h.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatalf("idempotent session/close: %v", err)
	}
	if _, err := h.conn.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock("after close")}}, nil); err == nil {
		t.Fatal("closed session still accepted a prompt")
	}
	if caps.Options != nil {
		checkOptions(t, ctx, h, newReq.Cwd, &session.SessionId)
	}
	if caps.Title != nil {
		checkTitle(t, ctx, h, newReq.Cwd, session.SessionId, false)
	}
	if caps.Title != nil || caps.Options != nil {
		if _, err := h.conn.SendPrompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock("inactive")}}); err == nil {
			t.Fatal("reading options or renaming reactivated the session")
		}
	}

	// A resume without replay sends no history, only the session's state.
	resumeStart := len(h.client.snapshot())
	resumed, err := h.conn.ResumeSession(ctx, acp.ResumeSessionRequest{
		SessionId:             session.SessionId,
		Cwd:                   newReq.Cwd,
		AdditionalDirectories: newReq.AdditionalDirectories,
		McpServers:            newReq.McpServers,
	})
	if err != nil {
		t.Fatalf("session/resume: %v", err)
	}
	validateConfigOptions(t, resumed.ConfigOptions)
	validateCommands(t, resumed.AvailableCommands)
	resumeUpdates := updatesForSession(h.client.snapshot()[resumeStart:], session.SessionId)
	for _, n := range resumeUpdates {
		if u := n.Update; u.UserMessage != nil || u.UserMessageChunk != nil || u.AgentMessage != nil || u.AgentMessageChunk != nil ||
			u.AgentThought != nil || u.AgentThoughtChunk != nil || u.ToolCallUpdate != nil || u.ReplayComplete != nil {
			t.Fatalf("session/resume without replayFrom sent history: %s", u.Kind())
		}
	}
	validateSnapshot(t, resumeUpdates)
	if _, err := h.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatalf("close resumed session: %v", err)
	}

	// A resume from the start replays the history, marks its end and then
	// sends the session's state, all before it answers.
	replayStart := len(h.client.snapshot())
	replayed, err := h.conn.ResumeSession(ctx, acp.ResumeSessionRequest{
		SessionId:             session.SessionId,
		Cwd:                   newReq.Cwd,
		AdditionalDirectories: newReq.AdditionalDirectories,
		McpServers:            newReq.McpServers,
		ReplayFrom:            &acp.ReplayFrom{Start: &acp.ReplayFromStart{}},
	})
	if err != nil {
		t.Fatalf("session/resume with replayFrom: %v", err)
	}
	validateConfigOptions(t, replayed.ConfigOptions)
	validateCommands(t, replayed.AvailableCommands)
	replayUpdates := updatesForSession(h.client.snapshot()[replayStart:], session.SessionId)
	validateUpdates(t, session.SessionId, replayUpdates)
	complete := slices.IndexFunc(replayUpdates, func(n acp.SessionNotification) bool { return n.Update.ReplayComplete != nil })
	if complete < 0 {
		t.Fatal("session/resume with replayFrom did not send replay_complete before its response")
	}
	for _, n := range replayUpdates[:complete] {
		if n.Update.Notice != nil || n.Update.StateUpdate != nil {
			t.Fatalf("replayed history contains a live-only %s", n.Update.Kind())
		}
	}
	validateSnapshot(t, replayUpdates[complete+1:])

	if caps.Delete != nil {
		if _, err := h.conn.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: session.SessionId}); err != nil {
			t.Fatalf("session/delete advertised but failed: %v", err)
		}
		if _, err := h.conn.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: session.SessionId}); err != nil {
			t.Fatalf("idempotent session/delete: %v", err)
		}
	} else {
		if _, err := h.conn.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: session.SessionId}); err == nil {
			t.Fatal("session/delete succeeded without being advertised")
		}
		if _, err := h.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
			t.Fatalf("close replayed session: %v", err)
		}
	}
}

// A prompt that follows session/cancel is not covered by it. It waits until
// the cancelled turn is idle and then runs as a turn of its own.
func testPromptAfterCancelContract(t *testing.T, factory Factory) {
	h := newHarness(t, factory)
	_ = initialize(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := h.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}

	first, err := h.conn.SendPrompt(ctx, acp.PromptRequest{
		SessionId: session.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock(CancelPrompt)},
	})
	if err != nil {
		t.Fatalf("cancelled prompt: %v", err)
	}
	if !h.client.waitForText(ctx, CancelText) {
		t.Fatalf("timed out waiting for %q", CancelText)
	}
	if err := h.conn.Cancel(ctx, acp.CancelNotification{SessionId: session.SessionId}); err != nil {
		t.Fatalf("session/cancel: %v", err)
	}
	second, err := h.conn.SendPrompt(ctx, acp.PromptRequest{
		SessionId: session.SessionId,
		Prompt: []acp.ContentBlock{
			acp.TextBlock(NormalPrompt),
			acp.ResourceLinkBlock("replacement.txt", "file:///contract/replacement.txt"),
		},
	})
	if err != nil {
		t.Fatalf("prompt after cancel: %v", err)
	}
	if second.MessageId == first.MessageId {
		t.Fatalf("both prompts were accepted as message %q", first.MessageId)
	}
	if !h.client.waitForIdle(ctx, session.SessionId, 2) {
		t.Fatalf("the two turns did not both end: %v", ctx.Err())
	}

	updates := h.client.snapshot()
	validateUpdates(t, session.SessionId, updates)
	validateTurns(t, updates, []acp.MessageId{first.MessageId, second.MessageId}, []acp.StopReason{acp.StopReasonCancelled, acp.StopReasonEndTurn})
	if !containsText(updates, NormalText) {
		t.Fatalf("output after cancel did not contain %q", NormalText)
	}
	if _, err := h.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatalf("session/close: %v", err)
	}
}

func testCancelContract(t *testing.T, factory Factory) {
	h := newHarness(t, factory)
	_ = initialize(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := h.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	type outcome struct {
		result acp.TurnResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := h.conn.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(CancelPrompt)}}, nil)
		done <- outcome{result: result, err: err}
	}()
	if !h.client.waitForText(ctx, CancelText) {
		t.Fatalf("timed out waiting for %q", CancelText)
	}
	if err := h.conn.Cancel(ctx, acp.CancelNotification{SessionId: session.SessionId}); err != nil {
		t.Fatalf("session/cancel: %v", err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("cancelled prompt: %v", got.err)
		}
		if got.result.StopReason != acp.StopReasonCancelled {
			t.Fatalf("cancelled stop reason = %q", got.result.StopReason)
		}
		validateUsage(t, got.result.Usage)
	case <-ctx.Done():
		t.Fatal("cancelled prompt did not terminate")
	}
	validateUpdates(t, session.SessionId, h.client.snapshot())
}

func validateConfigOptions(t *testing.T, options []acp.SessionConfigOption) {
	t.Helper()
	seen := map[acp.SessionConfigId]bool{}
	for i, option := range options {
		var id acp.SessionConfigId
		switch {
		case option.Select != nil:
			id = option.Select.ConfigId
			if option.Select.Name == "" {
				t.Fatal("select config option has an empty name")
			}
			validateSelectOptions(t, option.Select.CurrentValue, option.Select.Options)
		case option.Boolean != nil:
			id = option.Boolean.ConfigId
			if option.Boolean.Name == "" {
				t.Fatal("boolean config option has an empty name")
			}
		default:
			t.Fatal("config option has no variant")
		}
		if id == "" || seen[id] {
			t.Fatalf("empty or duplicate config option id %q", id)
		}
		seen[id] = true
		// The mode of a session is its last option.
		if id == acp.ModeConfigID {
			if option.Select == nil || option.Select.Category == nil || *option.Select.Category != acp.SessionConfigOptionCategoryMode {
				t.Fatalf("config option %q is not a select of category mode", id)
			}
			if i != len(options)-1 {
				t.Fatalf("config option %q is option %d of %d, want the last", id, i+1, len(options))
			}
		}
	}
}

func configIDs(options []acp.SessionConfigOption) []acp.SessionConfigId {
	ids := make([]acp.SessionConfigId, len(options))
	for i, option := range options {
		ids[i] = option.ID()
	}
	return ids
}

func validateSelectOptions(t *testing.T, current acp.SessionConfigValueId, options acp.SessionConfigSelectOptions) {
	t.Helper()
	var values []acp.SessionConfigSelectOption
	switch {
	case options.Ungrouped != nil:
		values = append(values, (*options.Ungrouped)...)
	case options.Grouped != nil:
		for _, group := range *options.Grouped {
			if group.GroupId == "" || group.Name == "" {
				t.Fatalf("invalid config option group: %#v", group)
			}
			values = append(values, group.Options...)
		}
	default:
		t.Fatal("select config option has no options variant")
	}
	seen := map[acp.SessionConfigValueId]bool{}
	for _, value := range values {
		if value.Value == "" || value.Name == "" || seen[value.Value] {
			t.Fatalf("invalid or duplicate config option value: %#v", value)
		}
		seen[value.Value] = true
	}
	if !seen[current] {
		t.Fatalf("current config value %q is not available", current)
	}
}

func validateCommands(t *testing.T, commands []acp.AvailableCommand) {
	t.Helper()
	seen := map[string]bool{}
	for _, command := range commands {
		if command.Name == "" || seen[command.Name] {
			t.Fatalf("empty or duplicate command name %q", command.Name)
		}
		seen[command.Name] = true
	}
}

func validateUsage(t *testing.T, usage *acp.Usage) {
	t.Helper()
	if usage == nil {
		return
	}
	total := usage.InputTokens + usage.OutputTokens
	if usage.CachedReadTokens != nil {
		total += *usage.CachedReadTokens
	}
	if usage.CachedWriteTokens != nil {
		total += *usage.CachedWriteTokens
	}
	if usage.ThoughtTokens != nil {
		total += *usage.ThoughtTokens
	}
	if usage.TotalTokens != total {
		t.Fatalf("usage total = %d, component sum = %d", usage.TotalTokens, total)
	}
}

func checkOptions(t *testing.T, ctx context.Context, h *harness, cwd string, session *acp.SessionId) []acp.SessionConfigOption {
	t.Helper()
	options, err := h.conn.SessionOptions(ctx, acp.SessionOptionsRequest{Cwd: cwd, SessionId: session})
	if err != nil {
		t.Fatalf("session/options: %v", err)
	}
	validateConfigOptions(t, options.ConfigOptions)
	validateCommands(t, options.AvailableCommands)
	if session == nil && len(h.client.snapshot()) > 0 {
		t.Fatal("session/options sent a session update before creating a session")
	}
	return options.ConfigOptions
}

func checkTitle(t *testing.T, ctx context.Context, h *harness, cwd string, id acp.SessionId, active bool) {
	t.Helper()
	title := "Active session"
	if !active {
		title = "Stored session"
	}
	start := len(h.client.snapshot())
	response, err := h.conn.SetSessionTitle(ctx, acp.SetSessionTitleRequest{
		SessionId: id, Title: "  " + strings.ReplaceAll(title, " ", "\n  ") + " ",
	})
	if err != nil || response.Title != title {
		t.Fatalf("session/set_title = %+v, %v", response, err)
	}
	notified := slices.ContainsFunc(h.client.snapshot()[start:], func(n acp.SessionNotification) bool {
		u := n.Update.SessionInfoUpdate
		return n.SessionId == id && u != nil && Value(u.Title) == title
	})
	if notified != active {
		t.Fatalf("title notification = %v for active=%v", notified, active)
	}
	list, err := h.conn.ListSessions(ctx, acp.ListSessionsRequest{Cwd: &cwd})
	if err != nil || !slices.ContainsFunc(list.Sessions, func(s acp.SessionInfo) bool {
		return s.SessionId == id && s.Title != nil && *s.Title == title
	}) {
		t.Fatalf("session/list after rename to %q = %+v, %v", title, list, err)
	}
}

func validateCounts(t *testing.T, u acp.TokenCounts) {
	t.Helper()
	if u.TotalTokens < 0 || (u.InputTokens != nil && u.OutputTokens != nil && *u.InputTokens+*u.OutputTokens != u.TotalTokens) {
		t.Fatalf("invalid totalTokens: %+v", u)
	}
	for _, count := range []*int64{u.InputTokens, u.OutputTokens, u.ThoughtTokens, u.CachedReadTokens, u.CachedWriteTokens} {
		if count != nil && (*count < 0 || *count > u.TotalTokens) {
			t.Fatalf("invalid token count %d, total %d", *count, u.TotalTokens)
		}
	}
}

// validateUpdates checks the updates of one session as a client receives
// them, from the first update that mentions each message and tool call.
func validateUpdates(t *testing.T, sessionID acp.SessionId, updates []acp.SessionNotification) {
	t.Helper()
	type toolLifecycle struct{ created, terminal bool }
	tools := map[acp.ToolCallId]*toolLifecycle{}
	for _, notification := range updates {
		if notification.SessionId != sessionID {
			t.Fatalf("notification sessionId = %q, want %q", notification.SessionId, sessionID)
		}
		u := notification.Update
		if u.TokenUsage != nil {
			validateCounts(t, u.TokenUsage.Usage)
		}
		if u.UsageUpdate != nil {
			if total, ok := u.UsageUpdate.CumulativeUsage.Value(); ok {
				validateCounts(t, total.TokenCounts)
			}
		}
		for _, message := range []*acp.Message{u.UserMessage, u.AgentMessage, u.AgentThought} {
			if message == nil {
				continue
			}
			if message.MessageId == "" {
				t.Fatalf("%s without a messageId", u.Kind())
			}
			for _, block := range Value(message.Content) {
				validateContentBlock(t, block, u.Kind())
			}
		}
		for _, chunk := range []*acp.ContentChunk{u.UserMessageChunk, u.AgentMessageChunk, u.AgentThoughtChunk} {
			if chunk != nil {
				validateContentBlock(t, chunk.Content, u.Kind())
				validateMessageID(t, chunk.MessageId)
			}
		}
		if chunk := u.ToolCallContentChunk; chunk != nil {
			if state := tools[chunk.ToolCallId]; state == nil || !state.created {
				t.Fatalf("tool_call_content_chunk %q arrived before the tool call was created", chunk.ToolCallId)
			}
		}
		if update := u.ToolCallUpdate; update != nil {
			if update.ToolCallId == "" {
				t.Fatalf("tool_call_update without a toolCallId: %#v", update)
			}
			state := tools[update.ToolCallId]
			if state == nil {
				state = &toolLifecycle{}
				tools[update.ToolCallId] = state
			}
			title, titled := update.Title.Value()
			if !state.created {
				// A replay may clear what the client held before it reports
				// the call. Anything else has to create it, with a title.
				if !titled && toolCallClearsOnly(*update) {
					continue
				}
				if !titled || title == "" {
					t.Fatalf("tool call %q was not created with a title: %#v", update.ToolCallId, update)
				}
				state.created = true
			} else if state.terminal {
				t.Fatalf("tool_call_update %q arrived after a final status", update.ToolCallId)
			}
			if titled && title == "" {
				t.Fatalf("tool call %q has an empty title", update.ToolCallId)
			}
			if status, ok := update.Status.Value(); ok {
				validateToolStatus(t, status)
				state.terminal = terminalToolStatus(status)
			}
			for _, content := range Value(update.Content) {
				validateToolContent(t, content)
			}
			for _, location := range Value(update.Locations) {
				if location.Path != "" && !filepath.IsAbs(location.Path) {
					t.Fatalf("tool call %q has the relative location %q", update.ToolCallId, location.Path)
				}
			}
		}
	}
	for id, state := range tools {
		if state.created && !state.terminal {
			t.Fatalf("tool call %q never reached a final status", id)
		}
	}
}

// toolCallClearsOnly reports whether an update sets no field of a tool call.
func toolCallClearsOnly(u acp.ToolCallUpdate) bool {
	for _, set := range []bool{
		u.Name.Ptr() != nil, u.Title.Ptr() != nil, u.Kind.Ptr() != nil, u.Status.Ptr() != nil, u.Content.Ptr() != nil,
		u.Locations.Ptr() != nil, u.RawInput.Ptr() != nil, u.RawOutput.Ptr() != nil, u.Capabilities.Ptr() != nil, u.Meta.Ptr() != nil,
	} {
		if set {
			return false
		}
	}
	return true
}

// validateTurns checks that the session ran the accepted prompts one after
// the other: each is reported as a user message, then runs, then ends idle
// with its stop reason.
func validateTurns(t *testing.T, updates []acp.SessionNotification, accepted []acp.MessageId, reasons []acp.StopReason) {
	t.Helper()
	turn, phase := 0, 0
	for _, n := range updates {
		u := n.Update
		switch {
		case u.UserMessage != nil && turn < len(accepted) && u.UserMessage.MessageId == accepted[turn]:
			if phase != 0 {
				t.Fatalf("user message %q was reported while the turn before it was running", accepted[turn])
			}
			phase = 1
		case u.StateUpdate != nil && u.StateUpdate.State == acp.SessionStateRunning && phase == 1:
			phase = 2
		case u.StateUpdate != nil && u.StateUpdate.State == acp.SessionStateIdle:
			if phase != 2 {
				t.Fatalf("idle state %d arrived before its prompt was reported and running", turn+1)
			}
			if turn >= len(reasons) {
				t.Fatalf("more than %d turns ended", len(reasons))
			}
			if u.StateUpdate.StopReason == nil || *u.StateUpdate.StopReason != reasons[turn] {
				t.Fatalf("turn %d stop reason = %v, want %q", turn+1, u.StateUpdate.StopReason, reasons[turn])
			}
			turn, phase = turn+1, 0
		}
	}
	if turn != len(accepted) {
		t.Fatalf("%d of %d turns ran to their end", turn, len(accepted))
	}
}

// validateSnapshot checks the state a resume reports once it has sent the
// session's history, if any: its info, then what it is doing.
func validateSnapshot(t *testing.T, updates []acp.SessionNotification) {
	t.Helper()
	info := slices.IndexFunc(updates, func(n acp.SessionNotification) bool { return n.Update.SessionInfoUpdate != nil })
	state := slices.IndexFunc(updates, func(n acp.SessionNotification) bool { return n.Update.StateUpdate != nil })
	if info < 0 || state < info {
		t.Fatalf("session/resume did not report session info and then the state: %v", kinds(updates))
	}
	if got := updates[state].Update.StateUpdate; got.State != acp.SessionStateIdle || got.StopReason != nil {
		t.Fatalf("state of a resumed idle session = %#v", got)
	}
}

func kinds(updates []acp.SessionNotification) []string {
	names := make([]string, len(updates))
	for i, n := range updates {
		names[i] = n.Update.Kind()
	}
	return names
}

func validateContentBlock(t *testing.T, block acp.ContentBlock, label string) {
	t.Helper()
	variants := 0
	for _, present := range []bool{
		block.Text != nil, block.Image != nil, block.Audio != nil,
		block.ResourceLink != nil, block.Resource != nil,
	} {
		if present {
			variants++
		}
	}
	if variants != 1 {
		t.Fatalf("%s has %d content variants", label, variants)
	}
	if block.Text != nil && block.Text.Text == "" {
		t.Fatalf("empty %s", label)
	}
	if block.Image != nil && (block.Image.Data == "" || block.Image.MimeType == "") {
		t.Fatalf("invalid image in %s", label)
	}
}

func validateToolContent(t *testing.T, content acp.ToolCallContent) {
	t.Helper()
	switch {
	case content.Content != nil:
	case content.Diff != nil:
		if len(content.Diff.Changes) == 0 {
			t.Fatal("tool call diff lists no changes")
		}
		for _, change := range content.Diff.Changes {
			if change.Path != "" && !filepath.IsAbs(change.Path) {
				t.Fatalf("tool call diff has the relative path %q", change.Path)
			}
		}
		if patch := content.Diff.Patch; patch != nil && (patch.Format != acp.DiffPatchFormatGitPatch || patch.Text == "") {
			t.Fatalf("tool call diff patch is not a git patch: %#v", patch)
		}
	case content.Terminal != nil, content.Session != nil, len(content.Other) > 0:
	default:
		t.Fatal("tool call content has no variant")
	}
}

func validateToolStatus(t *testing.T, status acp.ToolCallStatus) {
	t.Helper()
	switch status {
	case acp.ToolCallStatusPending, acp.ToolCallStatusInProgress, acp.ToolCallStatusPaused,
		acp.ToolCallStatusCompleted, acp.ToolCallStatusFailed, acp.ToolCallStatusCancelled:
	default:
		t.Fatalf("invalid tool status %q", status)
	}
}

func terminalToolStatus(status acp.ToolCallStatus) bool {
	return status == acp.ToolCallStatusCompleted || status == acp.ToolCallStatusFailed || status == acp.ToolCallStatusCancelled
}

func updatesForSession(updates []acp.SessionNotification, sessionID acp.SessionId) []acp.SessionNotification {
	filtered := make([]acp.SessionNotification, 0, len(updates))
	for _, notification := range updates {
		if notification.SessionId == sessionID {
			filtered = append(filtered, notification)
		}
	}
	return filtered
}

func validateMessageID(t *testing.T, id acp.MessageId) {
	t.Helper()
	if _, err := uuid.Parse(string(id)); err != nil {
		t.Fatalf("messageId %q is not a UUID", id)
	}
}

func containsText(updates []acp.SessionNotification, want string) bool {
	var b strings.Builder
	for _, n := range updates {
		if chunk := n.Update.AgentMessageChunk; chunk != nil && chunk.Content.Text != nil {
			b.WriteString(chunk.Content.Text.Text)
		}
	}
	return strings.Contains(b.String(), want)
}

func containsToolCall(updates []acp.SessionNotification) bool {
	for _, n := range updates {
		if n.Update.ToolCallUpdate != nil {
			return true
		}
	}
	return false
}

type recordingClient struct {
	mu      sync.Mutex
	updates []acp.SessionNotification
	changed chan struct{}
}

func newRecordingClient() *recordingClient {
	return &recordingClient{changed: make(chan struct{}, 1)}
}

func (c *recordingClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	c.updates = append(c.updates, n)
	c.mu.Unlock()
	select {
	case c.changed <- struct{}{}:
	default:
	}
	return nil
}

func (c *recordingClient) snapshot() []acp.SessionNotification {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]acp.SessionNotification(nil), c.updates...)
}

func (c *recordingClient) waitFor(ctx context.Context, done func([]acp.SessionNotification) bool) bool {
	for {
		if done(c.snapshot()) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-c.changed:
		}
	}
}

func (c *recordingClient) waitForText(ctx context.Context, want string) bool {
	return c.waitFor(ctx, func(updates []acp.SessionNotification) bool { return containsText(updates, want) })
}

// waitForIdle waits until the session has ended count turns.
func (c *recordingClient) waitForIdle(ctx context.Context, id acp.SessionId, count int) bool {
	return c.waitFor(ctx, func(updates []acp.SessionNotification) bool {
		idle := 0
		for _, n := range updates {
			if state := n.Update.StateUpdate; n.SessionId == id && state != nil && state.State == acp.SessionStateIdle {
				idle++
			}
		}
		return idle >= count
	})
}

func (c *recordingClient) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if len(p.Options) == 0 {
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
	}
	selected := p.Options[0].OptionId
	for _, option := range p.Options {
		if option.Kind == acp.PermissionOptionKindAllowOnce || option.Kind == acp.PermissionOptionKindAllowAlways {
			selected = option.OptionId
			break
		}
	}
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(selected)}, nil
}

func (*recordingClient) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: map[string]acp.ElicitationContentValue{}}}, nil
}
