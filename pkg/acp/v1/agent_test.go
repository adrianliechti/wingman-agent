package v1

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

func TestMain(m *testing.M) { os.Exit(acptest.Main(m)) }

func TestV1ContractHelper(t *testing.T) {
	if os.Getenv("V1_CONTRACT_HELPER") != "1" {
		return
	}
	(&acptest.V1Agent{
		Copilot: os.Getenv("V1_NO_INFO") == "", Modes: os.Getenv("V1_MODES") != "", Login: os.Getenv("V1_LOGIN"), Dir: os.Getenv("V1_DIR"),
	}).Serve()
	os.Exit(0)
}

func newCopilot(t *testing.T, extra ...string) acptest.Agent {
	t.Helper()
	script, _, env := acptest.CommandHelper(t, "TestV1ContractHelper", "V1_CONTRACT_HELPER")
	return New(Options{Name: "copilot", Path: script, Env: append(append(env, "V1_DIR="+t.TempDir()), extra...)})
}

func TestACPContract(t *testing.T) {
	acptest.Run(t, func(t *testing.T) acptest.Agent { return newCopilot(t) })
}

func TestACPContractWithSessionModes(t *testing.T) {
	acptest.Run(t, func(t *testing.T) acptest.Agent { return newCopilot(t, "V1_MODES=1") })
}

type client struct {
	mu       sync.Mutex
	kinds    []string
	messages strings.Builder
}

func (c *client) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.kinds = append(c.kinds, n.Update.Kind())
	if chunk := n.Update.AgentMessageChunk; chunk != nil && chunk.Content.Text != nil {
		c.messages.WriteString(chunk.Content.Text.Text)
	}
	return nil
}

func (c *client) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(p.Options[0].OptionId)}, nil
}

func (c *client) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound("elicitation/create")
}

func connect(t *testing.T, agent acp.Agent) (context.Context, *client, *acp.ClientSideConnection, acp.InitializeResponse) {
	t.Helper()
	c := &client{}
	conn := acptest.Connect(t, agent, c)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	init, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "test", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, c, conn, init
}

func prompt(text string, id acp.SessionId) acp.PromptRequest {
	return acp.PromptRequest{SessionId: id, Prompt: []acp.ContentBlock{acp.TextBlock(text)}}
}

func TestInitializeOffersWhatTheAgentSays(t *testing.T) {
	_, _, _, init := connect(t, newCopilot(t))
	caps := init.Capabilities.Session
	if init.Info.Name != "Copilot" || init.Info.Version != "1.0.129" {
		t.Fatalf("info = %+v", init.Info)
	}
	if caps.Fork != nil || caps.AdditionalDirectories != nil || caps.Prompt.Audio != nil || caps.Prompt.Image == nil || caps.Mcp.Http == nil {
		t.Fatalf("capabilities = %+v", caps)
	}
	// The agent cannot carry this login out, only take it up.
	if len(init.AuthMethods) != 1 || init.AuthMethods[0].Terminal == nil || init.AuthMethods[0].ID() != "copilot-login" {
		t.Fatalf("logins = %+v", init.AuthMethods)
	}
}

func TestResumeLeavesOutAHistoryNobodyAskedFor(t *testing.T) {
	ctx, c, conn, _ := connect(t, newCopilot(t))
	cwd := t.TempDir()
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.NormalPrompt, session.SessionId), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	start := len(c.kinds)
	c.mu.Unlock()
	if _, err := conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: session.SessionId, Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, kind := range []string{"user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update"} {
		if slices.Contains(c.kinds[start:], kind) {
			t.Fatalf("resume sent %q", c.kinds[start:])
		}
	}
}

// The agent forgets its open sessions with its process.
func TestAPromptReopensItsSessionAfterTheAgentExited(t *testing.T) {
	ctx, c, conn, _ := connect(t, newCopilot(t))
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.NormalPrompt, session.SessionId), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.V1ExitPrompt, session.SessionId), nil); err == nil {
		t.Fatal("the turn outlived the agent")
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.NormalPrompt, session.SessionId), nil); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if got := c.messages.String(); got != acptest.NormalText+acptest.NormalText {
		t.Fatalf("messages = %q, want one for each of the two turns", got)
	}
}

func TestASessionKeepsItsModeAfterTheAgentExited(t *testing.T) {
	agent := newCopilot(t, "V1_MODES=1").(*Agent)
	ctx, _, conn, _ := connect(t, agent)
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: session.SessionId, ConfigId: acp.ModeConfigID, Value: "plan"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.V1ExitPrompt, session.SessionId), nil); err == nil {
		t.Fatal("the turn outlived the agent")
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.V1ModePrompt, session.SessionId), nil); err != nil {
		t.Fatalf("the agent is not in the mode the user chose: %v", err)
	}
}

func TestOpenCodeIsolatesSessionsWithMCP(t *testing.T) {
	// The helper stores mode process-wide, just as OpenCode stores MCP servers.
	script, _, env := acptest.CommandHelper(t, "TestV1ContractHelper", "V1_CONTRACT_HELPER")
	a := New(Options{Name: "opencode", Path: script, Env: append(env, "V1_DIR="+t.TempDir(), "V1_NO_INFO=1", "V1_MODES=1")})
	ctx, _, conn, _ := connect(t, a)
	req := acp.NewSessionRequest{Cwd: t.TempDir(), McpServers: []acp.McpServer{
		{Stdio: &acp.McpServerStdio{Name: "host", Command: script}},
	}}
	first, err := conn.NewSession(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		SessionId: first.SessionId, ConfigId: acp.ModeConfigID, Value: "plan",
	}}); err != nil {
		t.Fatal(err)
	}
	second, err := conn.NewSession(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if second.ConfigOptions[0].Select.CurrentValue != "agent" {
		t.Fatal("second chat inherited the first chat's process state")
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.V1ExitPrompt, first.SessionId), nil); err == nil {
		t.Fatal("the turn outlived its process")
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.V1ModePrompt, first.SessionId), nil); err != nil {
		t.Fatalf("reopening the first chat: %v", err)
	}
	if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: first.SessionId}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, prompt(acptest.NormalPrompt, second.SessionId), nil); err != nil {
		t.Fatal(err)
	}
	a.startMu.Lock()
	defer a.startMu.Unlock()
	if len(a.workers) != 1 {
		t.Fatalf("got %d private processes, want just the second chat", len(a.workers))
	}
}

func TestSessionModesAreAConfigOption(t *testing.T) {
	ctx, _, conn, _ := connect(t, newCopilot(t, "V1_MODES=1"))
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(session.ConfigOptions) != 1 || session.ConfigOptions[0].ID() != acp.ModeConfigID || session.ConfigOptions[0].Select.CurrentValue != "agent" {
		t.Fatalf("config options = %+v", session.ConfigOptions)
	}
	set := func(mode acp.SessionConfigValueId) (acp.SetSessionConfigOptionResponse, error) {
		return conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: session.SessionId, ConfigId: acp.ModeConfigID, Value: mode}})
	}
	resp, err := set("plan")
	if err != nil || len(resp.ConfigOptions) != 1 || resp.ConfigOptions[0].Select.CurrentValue != "plan" {
		t.Fatalf("set mode = %+v, %v", resp, err)
	}
	if _, err := set("nonsense"); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
}

// The agent reads a login only when it starts.
func TestALoginMadeInATerminalIsTakenUp(t *testing.T) {
	login := filepath.Join(t.TempDir(), "login")
	ctx, _, conn, _ := connect(t, newCopilot(t, "V1_LOGIN="+login))
	if _, err := conn.Login(ctx, acp.LoginRequest{MethodId: "copilot-login"}); err == nil {
		t.Fatal("a terminal login was accepted")
	}
	request := acp.NewSessionRequest{Cwd: t.TempDir()}
	_, err := conn.NewSession(ctx, request)
	if refused, ok := errors.AsType[*acp.RequestError](err); !ok || refused.Code != acp.CodeAuthRequired {
		t.Fatalf("before the login: %v", err)
	}
	if err := os.WriteFile(login, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.NewSession(ctx, request); err != nil {
		t.Fatal(err)
	}
}

// A refused session must not end the turn of another one.
func TestARunningTurnKeepsTheAgentFromStartingAgain(t *testing.T) {
	agent := newCopilot(t).(*Agent)
	ctx, c, conn, _ := connect(t, agent)
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := conn.Prompt(turn, prompt(acptest.CancelPrompt, session.SessionId), nil)
		done <- err
	}()
	running := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return strings.Contains(c.messages.String(), acptest.CancelText)
	}
	for !running() {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(5 * time.Millisecond)
	}
	before, err := agent.process(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent.Restart()
	if after, err := agent.process(ctx); err != nil || after != before {
		t.Fatalf("the agent started again during a turn: %v", err)
	}
	cancel()
	<-done
}
