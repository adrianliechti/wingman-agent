package claude

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

// stubClient implements the acp.Client methods that the test clients in this
// package don't care about, so each one only needs to define the methods its
// assertions actually exercise.
type stubClient struct {
	acptest.NoElicitation
}

func (stubClient) SessionUpdate(context.Context, acp.SessionNotification) error { return nil }

func (stubClient) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
}

// directConn hands the adapter's updates and requests straight to a client,
// so a test sees them as the adapter produced them and needs no session the
// connection knows about.
type directConn struct {
	acp.Client
	done chan struct{}
}

func (c directConn) Done() <-chan struct{} { return c.done }

func newDirectConn(client acp.Client) acp.ClientConnection {
	return directConn{Client: client, done: make(chan struct{})}
}

// liveClientInfo identifies the test client in initialize requests.
var liveClientInfo = acp.Implementation{Name: "claude-acp-test", Version: "1"}

type testClient struct {
	stubClient
	mu        sync.Mutex
	text      strings.Builder
	permCalls int
}

func (c *testClient) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.mu.Lock()
	c.permCalls++
	c.mu.Unlock()
	if len(p.Options) == 0 {
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
		Selected: &acp.RequestPermissionOutcomeSelected{OptionId: p.Options[0].OptionId},
	}}, nil
}

func (c *testClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	if u := n.Update.AgentMessageChunk; u != nil && u.Content.Text != nil {
		c.mu.Lock()
		c.text.WriteString(u.Content.Text.Text)
		c.mu.Unlock()
	}
	return nil
}

func TestLiveSession(t *testing.T) {
	if os.Getenv("CLAUDE_ACP_LIVE") == "" {
		t.Skip("set CLAUDE_ACP_LIVE=1 to run the live claude integration test")
	}
	path, err := exec.LookPath("claude")
	if err != nil {
		t.Skipf("claude not found: %v", err)
	}

	client := &testClient{}
	cc := acptest.Connect(t, New(Options{Env: os.Environ(), Path: path}), client)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	if _, err := cc.Initialize(ctx, acp.InitializeRequest{Info: liveClientInfo}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	cwd, _ := os.MkdirTemp("", "claude-live")
	defer os.RemoveAll(cwd)
	ns, err := cc.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}

	r1, err := cc.Prompt(ctx, acp.PromptRequest{
		SessionId: ns.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("Create a file named live.txt containing the word PINEAPPLE using the Write tool, then stop.")},
	}, nil)
	if err != nil {
		t.Fatalf("prompt 1: %v", err)
	}
	if r1.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("prompt 1 stop = %q, want end_turn", r1.StopReason)
	}
	client.mu.Lock()
	perms := client.permCalls
	client.mu.Unlock()
	if perms == 0 {
		t.Fatalf("expected at least one permission request for the Write tool")
	}
	if _, err := os.Stat(cwd + "/live.txt"); err != nil {
		t.Fatalf("live.txt not created (permission round-trip failed): %v", err)
	}

	client.mu.Lock()
	client.text.Reset()
	client.mu.Unlock()
	if _, err := cc.Prompt(ctx, acp.PromptRequest{
		SessionId: ns.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("What word did you just write into that file? Reply with only the word.")},
	}, nil); err != nil {
		t.Fatalf("prompt 2: %v", err)
	}
	client.mu.Lock()
	got := client.text.String()
	client.mu.Unlock()
	if !strings.Contains(strings.ToUpper(got), "PINEAPPLE") {
		t.Fatalf("turn 2 lost context; reply = %q", got)
	}

	if _, err := cc.CloseSession(ctx, acp.CloseSessionRequest{SessionId: ns.SessionId}); err != nil {
		t.Fatalf("close session: %v", err)
	}
}
