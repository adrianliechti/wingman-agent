package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

// TestV1AgentHelper is an agent that speaks only ACP v1, whatever it is offered.
func TestV1AgentHelper(t *testing.T) {
	if os.Getenv("V1_AGENT_HELPER") != "1" {
		return
	}
	loggedOut := os.Getenv("V1_AGENT_LOGGED_OUT") != ""
	var conn *acp.Connection
	ready := make(chan struct{})
	conn = acp.NewConnection(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		<-ready
		switch method {
		case "initialize":
			return map[string]any{
				"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true},
				"authMethods": []map[string]any{{"id": "login", "name": "Log in", "description": "Run `v1 login` in the terminal", "_meta": map[string]any{"terminal-auth": map[string]any{}}}},
			}, nil
		case "authenticate":
			return map[string]any{}, nil
		case "session/new":
			if loggedOut {
				return nil, acp.NewRequestError(-32000, "Authentication required", nil)
			}
			return map[string]any{"sessionId": "s1"}, nil
		case "session/prompt":
			_ = conn.SendNotification(ctx, "session/update", map[string]any{"sessionId": "s1", "update": map[string]any{
				"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "hello from v1"},
			}})
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		return nil, acp.NewMethodNotFound(method)
	}, os.Stdout, os.Stdin)
	close(ready)
	<-conn.Done()
	os.Exit(0)
}

func v1Agent(t *testing.T, env map[string]string) code.Agent {
	t.Helper()
	def := code.AgentDef{Name: "old", Command: os.Args[0], Args: []string{"-test.run=^TestV1AgentHelper$"}, Env: map[string]string{"V1_AGENT_HELPER": "1"}}
	for name, value := range env {
		def.Env[name] = value
	}
	a, err := newExternal(t.Context(), &code.Workspace{RootPath: t.TempDir()}, def)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func say(t *testing.T, ctx context.Context, a code.Agent, id, text string) string {
	t.Helper()
	stream, err := a.Send(ctx, id, []harness.Content{{Text: text}})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for message, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		for _, content := range message.Content {
			out.WriteString(content.Text)
		}
	}
	return out.String()
}

func TestAnExternalAgentMaySpeakACPv1(t *testing.T) {
	// The second start knows the version from the first.
	for range 2 {
		a := v1Agent(t, nil)
		id, err := a.NewSession(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := say(t, t.Context(), a, id, "hi"); got != "hello from v1" {
			t.Fatalf("answer = %q", got)
		}
	}
}

// The agent cannot carry out a login made in a terminal, so only the hint is
// offered, not a button.
func TestATerminalLoginIsOnlyAHint(t *testing.T) {
	a := v1Agent(t, map[string]string{"V1_AGENT_LOGGED_OUT": "1"})
	_, err := a.NewSession(t.Context())
	login, ok := errors.AsType[*code.LoginError](err)
	if !ok || len(login.Methods) != 0 || !strings.Contains(login.Message, "v1 login") {
		t.Fatalf("error = %#v", err)
	}
}

func TestLiveCopilot(t *testing.T) {
	if os.Getenv("COPILOT_ACP_LIVE") == "" {
		t.Skip("set COPILOT_ACP_LIVE=1 to run a turn with the installed Copilot CLI")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	ws := &code.Workspace{RootPath: t.TempDir()}
	registered := detected()
	i := slices.IndexFunc(registered, func(r Registration) bool { return r.ID == "copilot" })
	if i < 0 {
		t.Skip("copilot is not installed")
	}
	a, err := registered[i].Constructor(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	id, err := a.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	modes, mode := a.Modes(id)
	models, current := a.Models(id)
	t.Logf("mode %q of %d, model %q of %d", mode, len(modes), current, len(models))
	if len(modes) == 0 {
		t.Error("no modes")
	}
	if got := say(t, ctx, a, id, "Reply only: pong"); !strings.Contains(strings.ToLower(got), "pong") {
		t.Fatalf("answer = %q", got)
	}
	if usage := a.Usage(id); usage.OutputTokens == 0 {
		t.Errorf("usage = %+v", usage)
	}
	again, err := registered[i].Constructor(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	sessions, err := again.ListSessions(ctx)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if err := again.LoadSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if messages := again.Messages(id); len(messages) < 2 {
		t.Fatalf("history = %+v", messages)
	}
}
