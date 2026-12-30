package acptest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// The prompts a V1Agent answers in its own way.
const (
	// V1PermissionPrompt asks for a permission and answers with the choice.
	V1PermissionPrompt = "ACP_V1_PERMISSION"
	// V1ExitPrompt ends the agent's process.
	V1ExitPrompt = "ACP_V1_EXIT"
	// V1ModePrompt fails unless the agent is in plan mode.
	V1ModePrompt = "ACP_V1_MODE"
)

// V1Agent is a fake agent that speaks ACP v1. Its zero value is shaped like
// Antigravity's `agy acp`.
type V1Agent struct {
	// Copilot shapes it like `copilot --acp`: it says what it can do, and has
	// neither session/resume nor session/fork.
	Copilot bool
	// Google shapes it like Antigravity since 1.6, whose authenticate signs the
	// user in by itself: it leaves the file Login.
	Google bool
	// Modes has it offer session modes in place of config options.
	Modes bool
	// Login names the file of the user's login. As the real agents, it reads
	// that only when it starts. It needs none without a name.
	Login string
	// Dir keeps its sessions, for the next process to load.
	Dir string

	conn *acp.Connection

	mu       sync.Mutex
	sessions map[string]*v1FakeSession
	mode     string
	loggedIn bool
}

type v1FakeSession struct {
	Cwd     string
	Model   string
	History []any
	Steps   int
	cancel  chan struct{}
}

// Serve serves the agent on stdin and stdout until the client leaves.
func (f *V1Agent) Serve() {
	f.sessions = map[string]*v1FakeSession{}
	f.mode = "agent"
	f.loggedIn = f.hasLogin()
	f.conn = acp.NewConnection(f.handle, os.Stdout, os.Stdin)
	<-f.conn.Done()
}

func (f *V1Agent) hasLogin() bool {
	_, err := os.Stat(f.Login)
	return f.Login == "" || err == nil
}

func (f *V1Agent) path(id string) string { return filepath.Join(f.Dir, id+".json") }

func (f *V1Agent) save(id string, s *v1FakeSession) {
	if f.Dir != "" {
		data, _ := json.Marshal(s)
		_ = os.WriteFile(f.path(id), data, 0o600)
	}
}

// setup is what the answers that open a session have in common.
func (f *V1Agent) setup(s *v1FakeSession) map[string]any {
	if f.Modes {
		return map[string]any{"modes": map[string]any{"currentModeId": f.mode, "availableModes": []map[string]string{
			{"id": "agent", "name": "Agent"}, {"id": "plan", "name": "Plan"},
		}}}
	}
	return map[string]any{"configOptions": f.config(s)}
}

func (f *V1Agent) config(s *v1FakeSession) []map[string]any {
	return []map[string]any{
		{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": s.Model, "options": []map[string]string{
			{"value": "gemini-4-neon-medium", "name": "Gemini 4 Neon (Medium)"},
			{"value": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
		}},
		{"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": "default", "options": []map[string]string{
			{"value": "default", "name": "Default"},
		}},
	}
}

func (f *V1Agent) notify(ctx context.Context, id string, update map[string]any) {
	_ = f.conn.SendNotification(ctx, "session/update", map[string]any{"sessionId": id, "update": update})
}

func (f *V1Agent) session(id string) (*v1FakeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[id]
	if s == nil {
		return nil, acp.NewRequestError(-32002, "session not found", nil)
	}
	return s, nil
}

func (f *V1Agent) handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p struct {
		SessionID string            `json:"sessionId"`
		Cwd       string            `json:"cwd"`
		ConfigID  string            `json:"configId"`
		Value     string            `json:"value"`
		Prompt    []json.RawMessage `json:"prompt"`
		Cursor    string            `json:"cursor"`
		ModeID    string            `json:"modeId"`
		MethodID  string            `json:"methodId"`
	}
	_ = json.Unmarshal(raw, &p)

	switch method {
	case "initialize":
		if f.Google {
			return map[string]any{
				"protocolVersion": 1,
				"agentCapabilities": map[string]any{
					"auth": map[string]any{"logout": map[string]any{}}, "loadSession": true,
					"mcpCapabilities":     map[string]any{"http": true},
					"promptCapabilities":  map[string]any{"image": true, "audio": true, "embeddedContext": true},
					"sessionCapabilities": map[string]any{"resume": map[string]any{}, "close": map[string]any{}, "list": map[string]any{}, "additionalDirectories": map[string]any{}, "fork": map[string]any{}},
				},
				"agentInfo": map[string]any{"name": "Antigravity ACP Server", "version": "1.6.6"},
				"authMethods": []map[string]any{
					{"id": "oauth-personal", "name": "Continue with Google"},
					{"id": "gemini-api-key", "name": "Gemini API key"},
				},
			}, nil
		}
		if !f.Copilot {
			return map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}, nil
		}
		// As Copilot 1.0.129 answers, whichever version it is offered.
		return map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"auth": map[string]any{"logout": map[string]any{}}, "loadSession": true,
				"mcpCapabilities":     map[string]any{"http": true, "sse": true},
				"promptCapabilities":  map[string]any{"image": true, "audio": false, "embeddedContext": true},
				"sessionCapabilities": map[string]any{"close": map[string]any{}, "list": map[string]any{}},
			},
			"agentInfo": map[string]any{"name": "Copilot", "title": "Copilot", "version": "1.0.129"},
			"authMethods": []map[string]any{{
				"id": "copilot-login", "name": "Log in with Copilot CLI", "description": "Run `copilot login` in the terminal",
				"_meta": map[string]any{"terminal-auth": map[string]any{"command": "copilot", "args": []string{"login"}, "label": "Copilot Login"}},
			}},
		}, nil

	case "authenticate":
		if f.Google && p.MethodID == "oauth-personal" {
			_ = os.WriteFile(f.Login, nil, 0o600)
		} else if p.MethodID != "copilot-login" {
			return nil, acp.NewInvalidParams("unknown method " + p.MethodID)
		}
		f.mu.Lock()
		if f.Google {
			f.loggedIn = f.hasLogin()
		}
		loggedIn := f.loggedIn
		f.mu.Unlock()
		if !loggedIn {
			return nil, acp.NewRequestError(-32000, "Authentication required", nil)
		}
		return map[string]any{}, nil

	case "session/set_mode":
		if p.ModeID != "agent" && p.ModeID != "plan" {
			return nil, acp.NewInvalidParams("unknown mode " + p.ModeID)
		}
		f.mode = p.ModeID
		return map[string]any{}, nil

	case "session/new", "session/fork":
		f.mu.Lock()
		refuse := !f.loggedIn
		f.mu.Unlock()
		if refuse {
			return nil, acp.NewRequestError(-32000, "Authentication required", nil)
		}
		if f.Copilot && method == "session/fork" {
			return nil, acp.NewMethodNotFound(method)
		}
		s := &v1FakeSession{Cwd: p.Cwd, Model: "gemini-4-neon-medium"}
		if method == "session/fork" {
			parent, err := f.session(p.SessionID)
			if err != nil {
				return nil, err
			}
			s.History = append(s.History, parent.History...)
		}
		id := uuid.NewString()
		f.mu.Lock()
		f.sessions[id] = s
		f.save(id, s)
		f.mu.Unlock()
		f.notify(ctx, id, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{
			{"name": "compact", "description": "Compact the conversation", "input": map[string]string{"hint": "instructions"}},
		}})
		result := f.setup(s)
		result["sessionId"] = id
		return result, nil

	case "session/resume", "session/load":
		if f.Copilot && method == "session/resume" {
			return nil, acp.NewMethodNotFound(method)
		}
		if data, err := os.ReadFile(f.path(p.SessionID)); err == nil && f.Dir != "" {
			s := &v1FakeSession{}
			if err := json.Unmarshal(data, s); err != nil {
				return nil, err
			}
			f.mu.Lock()
			if f.sessions[p.SessionID] == nil {
				f.sessions[p.SessionID] = s
			}
			f.mu.Unlock()
		}
		s, err := f.session(p.SessionID)
		if err != nil {
			return nil, err
		}
		if method == "session/load" {
			for _, update := range s.History {
				_ = f.conn.SendNotification(ctx, "session/update", map[string]any{"sessionId": p.SessionID, "update": update})
			}
		}
		return f.setup(s), nil

	case "session/close":
		return map[string]any{}, nil

	case "session/list":
		if p.Cursor != "" {
			return nil, acp.NewInvalidParams("unknown cursor")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.Google && !f.loggedIn {
			return nil, acp.NewRequestError(-32000, "Authentication required", nil)
		}
		sessions := []map[string]any{}
		for id, s := range f.sessions {
			sessions = append(sessions, map[string]any{"sessionId": id, "cwd": s.Cwd, "title": "contract"})
		}
		return map[string]any{"sessions": sessions}, nil

	case "session/set_config_option":
		s, err := f.session(p.SessionID)
		if err != nil {
			return nil, err
		}
		switch {
		case p.ConfigID == "model" && strings.HasPrefix(p.Value, "gemini-4-neon-"):
			s.Model = p.Value
		case p.ConfigID == "mode" && p.Value == "default":
		default:
			return nil, acp.NewInvalidParams("unknown value " + p.Value)
		}
		return map[string]any{"configOptions": f.config(s)}, nil

	case "session/cancel":
		if s, err := f.session(p.SessionID); err == nil {
			f.mu.Lock()
			if s.cancel != nil {
				close(s.cancel)
				s.cancel = nil
			}
			f.mu.Unlock()
		}
		return nil, nil

	case "session/prompt":
		s, err := f.session(p.SessionID)
		if err != nil {
			return nil, err
		}
		return f.prompt(ctx, p.SessionID, s, p.Prompt)
	}
	return nil, acp.NewMethodNotFound(method)
}

func (f *V1Agent) prompt(ctx context.Context, id string, s *v1FakeSession, prompt []json.RawMessage) (any, error) {
	var first struct {
		Text string `json:"text"`
	}
	if len(prompt) > 0 {
		_ = json.Unmarshal(prompt[0], &first)
	}
	usage := map[string]any{"inputTokens": 10, "outputTokens": 5, "thoughtTokens": 2, "cachedReadTokens": 3, "cachedWriteTokens": 0, "totalTokens": 18}
	f.mu.Lock()
	s.Steps++
	step := fmt.Sprintf("step-%d", s.Steps)
	cancel := make(chan struct{})
	s.cancel = cancel
	f.mu.Unlock()
	message := func(text string) map[string]any {
		return map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}, "messageId": step}
	}
	record := func(updates ...map[string]any) {
		f.mu.Lock()
		defer f.mu.Unlock()
		s.History = append(s.History, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]string{"type": "text", "text": first.Text}})
		for _, u := range updates {
			s.History = append(s.History, u)
		}
		f.save(id, s)
	}

	switch first.Text {
	case CancelPrompt:
		f.notify(ctx, id, message(CancelText))
		select {
		case <-cancel:
		case <-ctx.Done():
		}
		record(message(CancelText))
		return map[string]any{"stopReason": "cancelled", "usage": usage}, nil

	case V1ModePrompt:
		if f.mode != "plan" {
			return nil, acp.NewInvalidParams("the mode is " + f.mode)
		}
		return map[string]any{"stopReason": "end_turn"}, nil

	case V1ExitPrompt:
		os.Exit(1)

	case V1PermissionPrompt:
		call := map[string]any{"toolCallId": "call-write", "name": "write_file", "kind": "edit", "title": "Write out.txt", "status": "pending",
			"content": []map[string]any{{"type": "diff", "path": filepath.Join(s.Cwd, "out.txt"), "newText": "x"}}}
		resp, err := acp.SendRequest[struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}](f.conn, ctx, "session/request_permission", map[string]any{"sessionId": id, "toolCall": call, "options": []map[string]string{
			{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		}})
		if err != nil {
			return nil, err
		}
		f.notify(ctx, id, message(resp.Outcome.Outcome+" "+resp.Outcome.OptionID))
		return map[string]any{"stopReason": "end_turn", "usage": usage}, nil
	}

	path := filepath.Join(s.Cwd, "contract.txt")
	start := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-" + step, "name": "read_file", "kind": "read", "title": "File contract.txt",
		"status": "in_progress", "locations": []map[string]string{{"path": path}}, "rawInput": map[string]string{"Path": path}}
	end := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-" + step, "status": "completed",
		"content": []map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": "contract"}}}}
	done := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-" + step, "name": "read_file", "kind": "read", "title": "File contract.txt",
		"status": "completed", "locations": []map[string]string{{"path": path}}}
	thought := map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]string{"type": "text", "text": "Reading"}, "messageId": step}
	for _, u := range []map[string]any{thought, start, end, message(NormalText)} {
		f.notify(ctx, id, u)
	}
	f.notify(ctx, id, map[string]any{"sessionUpdate": "usage_update", "used": 18, "size": 1048576})
	record(thought, done, message(NormalText))
	return map[string]any{"stopReason": "end_turn", "usage": usage}, nil
}
