package acp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// SessionUpdate takes one update of a session from the agent. The connection
// delivers them one at a time and in order, and keeps only a bounded backlog:
// nothing here waits for whoever reads the session.
func (a *Agent) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	id, u := string(n.SessionId), n.Update
	sess := a.sessionOrDefer(id, u)
	if sess == nil {
		return nil
	}
	switch {
	case u.StateUpdate != nil && u.StateUpdate.State == acp.SessionStateRunning:
		sess.mu.Lock()
		if t := sess.inflight; t != nil && t.markReady != nil {
			t.markReady()
		}
		sess.mu.Unlock()
	case u.Notice != nil:
		if sess.initialNotices != nil {
			sess.initialNotices()
		}
		a.showNotice(id, u.Notice)

	case u.UserMessage != nil:
		a.setMessage(sess, userMessage, u.UserMessage)
	case u.AgentMessage != nil:
		a.setMessage(sess, agentMessage, u.AgentMessage)
	case u.AgentThought != nil:
		a.setMessage(sess, agentThought, u.AgentThought)
	case u.UserMessageChunk != nil:
		a.message(sess, userMessage, u.UserMessageChunk.MessageId, []acp.ContentBlock{u.UserMessageChunk.Content}, true)
	case u.AgentMessageChunk != nil:
		a.message(sess, agentMessage, u.AgentMessageChunk.MessageId, []acp.ContentBlock{u.AgentMessageChunk.Content}, true)
	case u.AgentThoughtChunk != nil:
		a.message(sess, agentThought, u.AgentThoughtChunk.MessageId, []acp.ContentBlock{u.AgentThoughtChunk.Content}, true)

	case u.ToolCall != nil:
		// A whole tool call is the update that sets every field.
		a.updateToolCall(sess, u.ToolCall.Update())
	case u.ToolCallUpdate != nil:
		a.updateToolCall(sess, *u.ToolCallUpdate)
	case u.ToolCallContentChunk != nil:
		chunk := u.ToolCallContentChunk
		a.changeToolCall(sess, chunk.ToolCallId, func(call *toolCall) {
			call.Content = append(call.Content, chunk.Content)
		}, func() string {
			return toolCallContentText([]acp.ToolCallContent{chunk.Content})
		})

	case u.ReplayComplete != nil:
		a.replayComplete(sess)

	default:
		// The connection ends a turn on the session's idle state, and a plan
		// has no place in the transcript.
		if a.applySessionStateUpdate(sess, u) {
			a.notifySessionChange(id)
		}
	}
	return nil
}

func (a *Agent) showNotice(id string, notice *acp.Notice) {
	text := notice.Title
	if description := deref(notice.Description); description != "" {
		text += "\n" + description
	}
	advisory := code.Notice{Severity: string(notice.Severity), Message: text}
	if ui, ok := a.currentUI().(interface{ Notice(string, code.Notice) }); ok {
		ui.Notice(id, advisory)
	} else {
		fmt.Fprintln(hostenv.Diagnostics(a.workspace.System()), advisory)
	}
}

// describesSession reports whether an update is about the session itself and
// not about a turn. Such an update may come before the host knows the session.
func describesSession(u acp.SessionUpdate) bool {
	return u.ConfigOptionUpdate != nil || u.AvailableCommandsUpdate != nil ||
		u.SessionInfoUpdate != nil || u.UsageUpdate != nil
}

// sessionOrDefer looks up and defers under one lock so a concurrent registration cannot strand the update.
func (a *Agent) sessionOrDefer(id string, update acp.SessionUpdate) *sessionState {
	a.mu.Lock()
	defer a.mu.Unlock()
	if sess := a.sessions[id]; sess != nil {
		return sess
	}
	if id == "" || (!describesSession(update) && update.Notice == nil) {
		return nil
	}
	updates, exists := a.pending[id]
	if !exists && len(a.pending) >= 128 {
		return nil
	}
	if len(updates) < 32 {
		if a.pending == nil {
			a.pending = make(map[string][]acp.SessionUpdate)
		}
		a.pending[id] = append(updates, update)
	}
	return nil
}

// applyPendingLocked must run before sess is published so deferred updates cannot overwrite newer direct ones.
func (a *Agent) applyPendingLocked(id string, sess *sessionState) {
	var notices []*acp.Notice
	for _, update := range a.pending[id] {
		if update.Notice != nil {
			notices = append(notices, update.Notice)
		} else {
			a.applySessionStateUpdate(sess, update)
		}
	}
	if len(notices) != 0 {
		// UI callbacks run outside the agent lock. A live notice racing
		// registration must wait for the earlier notices to be delivered.
		sess.initialNotices = sync.OnceFunc(func() {
			for _, notice := range notices {
				a.showNotice(id, notice)
			}
		})
	}
	delete(a.pending, id)
}

// applySessionStateUpdate stores what an update says of the session itself.
// It reports whether the update changed something a UI shows.
func (a *Agent) applySessionStateUpdate(sess *sessionState, update acp.SessionUpdate) bool {
	switch {
	case update.ConfigOptionUpdate != nil:
		a.refreshConfig(sess, update.ConfigOptionUpdate.ConfigOptions)
		return true
	case update.AvailableCommandsUpdate != nil:
		sess.mu.Lock()
		sess.commands = update.AvailableCommandsUpdate.AvailableCommands
		sess.mu.Unlock()
		return true
	case update.SessionInfoUpdate != nil:
		info := update.SessionInfoUpdate
		sess.mu.Lock()
		patch(&sess.title, info.Title)
		if info.UpdatedAt.IsNull() {
			sess.updatedAt = time.Time{}
		} else if updatedAt, ok := info.UpdatedAt.Value(); ok {
			if parsed, err := time.Parse(time.RFC3339, updatedAt); err == nil {
				sess.updatedAt = parsed
			}
		}
		sess.mu.Unlock()
		return true
	case update.UsageUpdate != nil:
		usage := update.UsageUpdate
		if usage.Used.IsUnset() && usage.Size.IsUnset() {
			// A cost alone is nothing the host shows.
			return false
		}
		sess.mu.Lock()
		patch(&sess.usage.LastInputTokens, usage.Used)
		patch(&sess.usage.ContextWindow, usage.Size)
		sess.mu.Unlock()
		return true
	}
	return false
}

// patch applies one field of an update to what is stored: a value replaces
// it, null resets it, and a field the update leaves out keeps it.
func patch[T any](stored *T, field acp.Patch[T]) {
	if !field.IsUnset() {
		*stored, _ = field.Value()
	}
}

// messageKind is the kind of a message entity, spelled as its update is.
type messageKind string

const (
	userMessage  messageKind = "user_message"
	agentMessage messageKind = "agent_message"
	agentThought messageKind = "agent_thought"
)

// entityKey identifies a message entity among the messages of a session.
func entityKey(kind messageKind, id acp.MessageId) string {
	return string(kind) + "/" + string(id)
}

// setMessage creates a message or replaces its content. An update that
// leaves the content out changes nothing the transcript shows.
func (a *Agent) setMessage(sess *sessionState, kind messageKind, m *acp.Message) {
	if m.Content.IsUnset() {
		return
	}
	blocks, _ := m.Content.Value()
	a.message(sess, kind, m.MessageId, blocks, false)
}

// message applies an update of a message entity: blocks replace the content
// of the message, or with add are appended to it. A message is created where
// the agent first names it, and keeps that place when chunks of different
// messages interleave or a later update replaces its content.
func (a *Agent) message(sess *sessionState, kind messageKind, id acp.MessageId, blocks []acp.ContentBlock, add bool) {
	role := harness.RoleAssistant
	if kind == userMessage {
		role = harness.RoleUser
	}

	sess.mu.Lock()
	if id == "" && sess.lastKind == kind {
		// An agent that names no message continues the one it last added to.
		id = sess.lastID
	}
	if id == "" {
		id = acp.MessageId(uuid.NewString())
	}
	sess.lastKind, sess.lastID = kind, id
	sess.mu.Unlock()

	key := entityKey(kind, id)
	incoming := messageContent(kind, id, blocks)
	for {
		sess.mu.Lock()
		t := sess.inflight
		if t != nil && t.moved() {
			// A replay that is complete is history: what follows is news.
			t = nil
		}
		if t != nil && t.ignoreUserUpdates && role == harness.RoleUser {
			sess.mu.Unlock()
			return
		}
		idx, retained := sess.entities[key]
		if !retained && t != nil {
			sess.mu.Unlock()
			if t.message(key, role, id, incoming, add) {
				return
			}
			// The turn ended meanwhile: its messages are the session's now.
			continue
		}
		if !retained {
			if sess.entities == nil {
				sess.entities = map[string]int{}
			}
			idx = len(sess.messages)
			sess.entities[key] = idx
			sess.messages = append(sess.messages, newMessage(role, id))
		}
		applyContent(&sess.messages[idx], incoming, add)
		sess.mu.Unlock()
		a.notifySessionChange(string(sess.id))
		return
	}
}

// message applies an update of a message entity to the turn and streams what
// it adds. It reports false for a turn whose messages moved to the session.
func (t *turn) message(key string, role harness.MessageRole, id acp.MessageId, incoming []harness.Content, add bool) bool {
	t.updateMu.Lock()
	defer t.updateMu.Unlock()
	t.mu.Lock()
	if t.retained {
		t.mu.Unlock()
		return false
	}
	if t.ctx.Err() != nil {
		// A cancelled turn shows nothing more.
		t.mu.Unlock()
		return true
	}
	idx, seen := t.entities[key]
	if !seen {
		if t.entities == nil {
			t.entities = map[string]int{}
		}
		idx = len(t.emitted)
		t.entities[key] = idx
		t.emitted = append(t.emitted, newMessage(role, id))
		t.toolTail = false
	}
	applyContent(&t.emitted[idx], incoming, add)
	t.mu.Unlock()
	if len(incoming) > 0 {
		// The stream's copy shares nothing with the history.
		t.send(harness.Message{Role: role, Content: harness.CloneContent(incoming)})
	}
	return true
}

func newMessage(role harness.MessageRole, id acp.MessageId) harness.Message {
	msg := harness.Message{Role: role}
	if role == harness.RoleUser {
		msg.InputID = string(id)
	}
	return msg
}

// messageContent converts the blocks of a message. Text carries the ID of its
// message, which is how a UI finds the text it already streamed.
func messageContent(kind messageKind, id acp.MessageId, blocks []acp.ContentBlock) []harness.Content {
	var content []harness.Content
	for _, block := range blocks {
		if kind == agentThought {
			if text := blockText(block); text != "" {
				content = append(content, harness.Content{Reasoning: &harness.Reasoning{ID: string(id), Summary: text}})
			}
			continue
		}
		for _, c := range acp.ContentFromBlocks([]acp.ContentBlock{block}) {
			if kind == userMessage {
				c.Text = stripHostContext(c.Text)
			}
			if c.Text == "" && c.File == nil {
				continue
			}
			if c.Text != "" {
				c.TextID = string(id)
			}
			content = append(content, c)
		}
	}
	return content
}

// applyContent replaces the content of a message with incoming, or with add
// appends incoming to it.
func applyContent(msg *harness.Message, incoming []harness.Content, add bool) {
	if !add {
		msg.Content = nil
	}
	for _, c := range incoming {
		n := len(msg.Content)
		if n > 0 {
			if merged, ok := mergeContent(msg.Content[n-1], c); ok {
				// Snapshots share the stored blocks with the history and
				// read them without its lock: a block is replaced, never
				// changed in place.
				content := make([]harness.Content, n)
				copy(content, msg.Content)
				content[n-1] = merged
				msg.Content = content
				continue
			}
		}
		msg.Content = append(msg.Content, c)
	}
}

// mergeContent joins a chunk to the block it continues. The stream carries
// chunks as deltas, and the transcript one block for them: without this a
// tokenized response would be one transcript cell per token.
func mergeContent(last, next harness.Content) (harness.Content, bool) {
	if last.Text != "" && next.Text != "" {
		last.Text += next.Text
		return last, true
	}
	if last.Reasoning != nil && next.Reasoning != nil && last.Reasoning.ID == next.Reasoning.ID {
		reasoning := *last.Reasoning
		reasoning.Summary += next.Reasoning.Summary
		last.Reasoning = &reasoning
		return last, true
	}
	return last, false
}

// replayComplete ends the history a load asked for: the replay becomes the
// session's history, and what the agent reports from here on is news. The
// load itself ends with the agent's answer, until which the session stays
// busy.
func (a *Agent) replayComplete(sess *sessionState) {
	sess.mu.Lock()
	t := sess.inflight
	sess.mu.Unlock()
	if t == nil || !t.replay {
		return
	}
	t.updateMu.Lock()
	defer t.updateMu.Unlock()
	sess.mu.Lock()
	if sess.inflight == t {
		sess.retainTurn(t)
	}
	sess.mu.Unlock()
	// A reader of the load takes another look: the history is whole.
	t.send(harness.Message{})
}

// toolCall is what the host knows of a tool call of the running turn. The
// agent reports a call in patches; the transcript shows the call when it is
// first seen and its result when it has ended.
type toolCall struct {
	acp.ToolCall
	// name is how the transcript calls the tool. It is set once, so that the
	// call and its result read the same.
	name string
	// kind follows the agent's, and stays "edit" for a call that showed a diff.
	kind string
	// finished says that the result was shown. Nothing reopens the call.
	finished bool
}

func (c *toolCall) apply(u acp.ToolCallUpdate) {
	if !u.Name.IsUnset() {
		c.Name = u.Name.Ptr()
	}
	patch(&c.Title, u.Title)
	patch(&c.Kind, u.Kind)
	patch(&c.Status, u.Status)
	patch(&c.Content, u.Content)
	patch(&c.Locations, u.Locations)
	patch(&c.RawInput, u.RawInput)
	patch(&c.RawOutput, u.RawOutput)
}

// toolView is a tool call as the transcript shows it.
type toolView struct {
	id, name, kind, args string
	locations            []harness.ToolLocation
}

func (c *toolCall) view(workspaceRoot string) toolView {
	if c.name == "" {
		c.name = cmp.Or(c.Title, deref(c.Name), string(c.Kind))
	}
	if kind := semanticToolKind(c.Kind, c.Content); kind != "" {
		c.kind = kind
	}
	return toolView{
		id:        string(c.ToolCallId),
		name:      c.name,
		kind:      c.kind,
		args:      rawValueToString(c.RawInput),
		locations: agentToolLocations(workspaceRoot, c.Locations),
	}
}

func (v toolView) call() harness.Content {
	return harness.Content{ToolCall: &harness.ToolCall{
		ID:           v.id,
		Name:         v.name,
		Kind:         v.kind,
		Args:         v.args,
		Locations:    v.locations,
		Presentation: harness.NewToolPresentation(v.name, v.kind, v.args, v.locations),
	}}
}

func (v toolView) result(content tool.Content, failed bool) harness.Content {
	return harness.Content{ToolResult: &harness.ToolResult{
		ID:           v.id,
		Name:         v.name,
		Kind:         v.kind,
		Args:         v.args,
		Locations:    v.locations,
		Presentation: harness.NewToolPresentation(v.name, v.kind, v.args, v.locations),
		Content:      content,
		IsError:      failed,
	}}
}

// output is what an ended call shows as its result: its content, or else its
// raw output.
func (c *toolCall) output() tool.Content {
	body := toolCallContentBlocks(c.Content)
	if toolContentEmpty(body) {
		body = tool.TextContent(rawValueToString(c.RawOutput))
	}
	if toolContentEmpty(body) {
		switch c.Status {
		case acp.ToolCallStatusFailed:
			body = tool.TextContent("tool call failed")
		case acp.ToolCallStatusCancelled:
			body = tool.TextContent("tool call cancelled")
		}
	}
	return body
}

// updateToolCall applies a patch to a tool call. What a patch of a running
// call reports is progress for the turn's caller: its title, else its
// content, else its raw output.
func (a *Agent) updateToolCall(sess *sessionState, u acp.ToolCallUpdate) {
	a.changeToolCall(sess, u.ToolCallId, func(call *toolCall) { call.apply(u) }, func() string {
		content, _ := u.Content.Value()
		output, _ := u.RawOutput.Value()
		return cmp.Or(deref(u.Title.Ptr()), toolCallContentText(content), rawValueToString(output))
	})
}

// changeToolCall changes a tool call of the session's turn. The first change
// shows the call, and the one that ends it shows its result; any other
// reports its progress. Outside of a turn there is no transcript to show a
// call in.
func (a *Agent) changeToolCall(sess *sessionState, id acp.ToolCallId, change func(*toolCall), progress func() string) {
	if a.bridge != nil && strings.HasPrefix(string(id), code.HostToolCallPrefix) {
		return // reserved for calls the host actually received over MCP
	}
	sess.mu.Lock()
	t := sess.inflight
	shared := t != nil && t.host != nil
	// A tool call ends the message that chunks without an ID continue.
	sess.lastKind = ""
	sess.mu.Unlock()
	if t == nil {
		return
	}
	t.updateMu.Lock()
	defer t.updateMu.Unlock()
	if t.over() {
		return
	}

	sess.toolCallsMu.Lock()
	call, seen := sess.toolCalls[id]
	if seen && call.finished {
		sess.toolCallsMu.Unlock()
		return
	}
	if !seen {
		call = &toolCall{ToolCall: acp.ToolCall{ToolCallId: id}}
		if sess.toolCalls == nil {
			sess.toolCalls = map[acp.ToolCallId]*toolCall{}
		}
		sess.toolCalls[id] = call
	}
	change(call)
	view := call.view(a.workspaceRoot())
	if !seen && shared && view.isHostCall() {
		// Show the host's actual call once. Replay still uses the agent's
		// saved MCP call, since it has no local event to replace it.
		*call = toolCall{finished: true}
		sess.toolCallsMu.Unlock()
		return
	}
	status := call.Status
	ended := status == acp.ToolCallStatusCompleted || status == acp.ToolCallStatusFailed || status == acp.ToolCallStatusCancelled
	var output tool.Content
	if ended {
		output = call.output()
		// Only that the call ended is kept, not what it produced.
		*call = toolCall{finished: true}
	}
	sess.toolCallsMu.Unlock()

	if !seen {
		t.send(t.appendTool(view.call()))
	}
	switch {
	case ended:
		t.send(t.appendTool(view.result(output, status != acp.ToolCallStatusCompleted)))
	case seen:
		reportToolProgress(t, id, progress())
	}
}

func reportToolProgress(t *turn, id acp.ToolCallId, text string) {
	if text == "" {
		return
	}
	if progress := tool.Progress(tool.WithProgressCall(t.ctx, string(id))); progress != nil {
		progress(text)
	}
}

// cancelOutstandingToolCalls ends the tool calls the turn left open and
// forgets the turn's calls. Caller holds t.updateMu.
func (s *sessionState) cancelOutstandingToolCalls(a *Agent, t *turn) []harness.Message {
	s.toolCallsMu.Lock()
	calls := s.toolCalls
	s.toolCalls = map[acp.ToolCallId]*toolCall{}
	s.toolCallsMu.Unlock()

	var messages []harness.Message
	for _, id := range slices.Sorted(maps.Keys(calls)) {
		call := calls[id]
		if call.finished {
			continue
		}
		view := call.view(a.workspaceRoot())
		messages = append(messages, t.appendTool(view.result(tool.TextContent("tool call cancelled"), true)))
	}
	return messages
}

func blockText(b acp.ContentBlock) string {
	if b.Text != nil {
		return b.Text.Text
	}
	return ""
}

func toolCallContentText(items []acp.ToolCallContent) string {
	var parts []string
	for _, item := range items {
		if item.Content != nil && item.Content.Content.Text != nil {
			parts = append(parts, item.Content.Content.Text.Text)
		} else if item.Diff != nil {
			if text := diffText(item.Diff); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func toolContentEmpty(content tool.Content) bool {
	return !slices.ContainsFunc(content, func(block tool.ContentBlock) bool {
		return block.Image != nil || (block.Text != nil && *block.Text != "")
	})
}

func toolCallContentBlocks(items []acp.ToolCallContent) tool.Content {
	var blocks tool.Content
	for _, item := range items {
		switch {
		case item.Content != nil:
			content := item.Content.Content
			if content.Text != nil {
				blocks = append(blocks, tool.TextBlock(content.Text.Text))
			}
			if content.Image != nil {
				if img, ok := tool.ParseImageDataURL(fmt.Sprintf("data:%s;base64,%s", content.Image.MimeType, content.Image.Data)); ok {
					blocks = append(blocks, tool.ContentBlock{Image: img})
				} else {
					blocks = append(blocks, tool.TextBlock("[invalid image attachment]"))
				}
			}
		case item.Diff != nil:
			if text := diffText(item.Diff); text != "" {
				blocks = append(blocks, tool.TextBlock(text))
			}
		}
	}
	return blocks
}

// semanticToolKind is the agent's kind of a tool call. A call without one
// that shows a diff is an edit.
func semanticToolKind(kind acp.ToolKind, items []acp.ToolCallContent) string {
	if kind != "" {
		return string(kind)
	}
	for _, item := range items {
		if item.Diff != nil {
			return string(acp.ToolKindEdit)
		}
	}
	return ""
}

func agentToolLocations(workspaceRoot string, locations []acp.ToolCallLocation) []harness.ToolLocation {
	if len(locations) == 0 {
		return nil
	}
	result := make([]harness.ToolLocation, 0, len(locations))
	for _, location := range locations {
		if location.Path == "" {
			continue
		}
		locationPath := location.Path
		if workspaceRoot != "" && filepath.IsAbs(locationPath) {
			if relative, err := filepath.Rel(workspaceRoot, locationPath); err == nil &&
				relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				locationPath = relative
			}
		}
		mapped := harness.ToolLocation{Path: filepath.ToSlash(locationPath)}
		if location.Line != nil {
			mapped.Line = int(min(*location.Line, int64(math.MaxInt)))
		}
		result = append(result, mapped)
	}
	return result
}

// diffText is a diff as the transcript shows it: the patch, which a UI
// renders as one, or else the paths that changed.
func diffText(d *acp.ToolCallContentDiff) string {
	if d.Patch != nil {
		if text := strings.TrimRight(d.Patch.Text, "\n"); text != "" {
			return text
		}
	}
	lines := make([]string, 0, len(d.Changes))
	for _, change := range d.Changes {
		line := string(change.Operation) + " " + change.Path
		if from := deref(change.OldPath); from != "" {
			line = string(change.Operation) + " " + from + " -> " + change.Path
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func rawValueToString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return text
		}
	}
	return string(raw)
}
