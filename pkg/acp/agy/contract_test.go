package agy

import (
	"context"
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

func TestACPContract(t *testing.T) {
	acptest.Run(t, newContractAgent)
}

func newContractAgent(t *testing.T) acptest.Agent {
	t.Helper()
	script, _, env := acptest.CommandHelper(t, "TestAntigravityContractHelper", "ANTIGRAVITY_CONTRACT_HELPER")
	return New(Options{Path: script, Env: env})
}

// newSignedOut is Antigravity since 1.6, which says what it can do.
func newSignedOut(t *testing.T) (*Agent, string) {
	t.Helper()
	script, _, env := acptest.CommandHelper(t, "TestAntigravityContractHelper", "ANTIGRAVITY_CONTRACT_HELPER")
	login := filepath.Join(t.TempDir(), "login")
	return New(Options{Path: script, Env: append(env, "ANTIGRAVITY_LOGIN="+login)}), login
}

func TestACPContractOfAnAgentThatDescribesItself(t *testing.T) {
	acptest.Run(t, func(t *testing.T) acptest.Agent {
		a, login := newSignedOut(t)
		if err := os.WriteFile(login, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return a
	})
}

func TestLogin(t *testing.T) {
	a, login := newSignedOut(t)
	conn := acptest.Connect(t, a, &permissionClient{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	init, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "test", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if init.Info.Version != "1.6.6" || len(init.AuthMethods) != 1 || init.AuthMethods[0].ID() != loginGoogle {
		t.Fatalf("initialize = %+v", init)
	}
	state := func() acp.AuthState {
		status, err := conn.AuthStatus(ctx, acp.AuthStatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return status.State
	}
	if got := state(); got != acp.AuthStateUnauthenticated {
		t.Fatalf("state before the login = %q", got)
	}
	request := acp.NewSessionRequest{Cwd: t.TempDir()}
	if _, err := conn.NewSession(ctx, request); err == nil {
		t.Fatal("a session opened without a login")
	}
	if _, err := os.Stat(login); err == nil {
		t.Fatal("the login ran by itself")
	}
	if _, err := conn.Login(ctx, acp.LoginRequest{MethodId: loginGoogle}); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != acp.AuthStateAuthenticated {
		t.Fatalf("state after the login = %q", got)
	}
	if _, err := conn.NewSession(ctx, request); err != nil {
		t.Fatal(err)
	}
}

type permissionClient struct {
	mu       sync.Mutex
	asked    []acp.RequestPermissionRequest
	messages strings.Builder
	kinds    []string
}

func (c *permissionClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.kinds = append(c.kinds, n.Update.Kind())
	if chunk := n.Update.AgentMessageChunk; chunk != nil && chunk.Content.Text != nil {
		c.messages.WriteString(chunk.Content.Text.Text)
	}
	return nil
}

func (c *permissionClient) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, p)
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(p.Options[0].OptionId)}, nil
}

func (c *permissionClient) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound("elicitation/create")
}

func TestPermissionRequestReachesClient(t *testing.T) {
	client := &permissionClient{}
	conn := acptest.Connect(t, newContractAgent(t), client)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "test", Version: "1"}}); err != nil {
		t.Fatal(err)
	}
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(acptest.V1PermissionPrompt)}}, nil); err != nil {
		t.Fatal(err)
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.asked) != 1 {
		t.Fatalf("permission requests = %d, want 1", len(client.asked))
	}
	asked := client.asked[0]
	if asked.Title != "Write out.txt" || asked.Subject == nil || asked.Subject.ToolCall == nil || asked.Subject.ToolCall.ToolCall.ToolCallId != "call-write" {
		t.Fatalf("permission request = %+v", asked)
	}
	if got := client.messages.String(); got != "selected allow" {
		t.Fatalf("Antigravity got %q, want the client's choice", got)
	}
}

// The contract suite does not check that the history precedes replay_complete.
func TestReplaySendsHistoryBeforeReplayComplete(t *testing.T) {
	client := &permissionClient{}
	conn := acptest.Connect(t, newContractAgent(t), client)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "test", Version: "1"}}); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(acptest.NormalPrompt)}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	start := len(client.kinds)
	client.mu.Unlock()
	if _, err := conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: session.SessionId, Cwd: cwd, ReplayFrom: &acp.ReplayFrom{Start: &acp.ReplayFromStart{}}}); err != nil {
		t.Fatal(err)
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	kinds := client.kinds[start:]
	complete := slices.Index(kinds, "replay_complete")
	if complete < 0 || !slices.Contains(kinds[:complete], "user_message_chunk") || !slices.Contains(kinds[:complete], "agent_message_chunk") {
		t.Fatalf("replay sent %q, want the history before replay_complete", kinds)
	}
}

func TestAntigravityContractHelper(t *testing.T) {
	if os.Getenv("ANTIGRAVITY_CONTRACT_HELPER") != "1" {
		return
	}
	login := os.Getenv("ANTIGRAVITY_LOGIN")
	(&acptest.V1Agent{Google: login != "", Login: login}).Serve()
	os.Exit(0)
}
