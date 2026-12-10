package pi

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

type liveClient struct {
	acptest.NoElicitation

	mu         sync.Mutex
	text       strings.Builder
	toolTitles []string
	diffPaths  []string
}

func (c *liveClient) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if len(p.Options) == 0 {
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(p.Options[0].OptionId)}, nil
}

func (c *liveClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if u := n.Update.AgentMessageChunk; u != nil && u.Content.Text != nil {
		c.text.WriteString(u.Content.Text.Text)
	}
	if u := n.Update.ToolCallUpdate; u != nil {
		if title, ok := u.Title.Value(); ok {
			c.toolTitles = append(c.toolTitles, title)
		}
		c.recordDiffs(acptest.Value(u.Content))
	}
	return nil
}

func (c *liveClient) recordDiffs(content []acp.ToolCallContent) {
	for _, item := range content {
		if item.Diff == nil {
			continue
		}
		for _, change := range item.Diff.Changes {
			c.diffPaths = append(c.diffPaths, change.Path)
		}
	}
}

func (c *liveClient) snapshot() (string, []string, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String(), append([]string(nil), c.toolTitles...), append([]string(nil), c.diffPaths...)
}

func TestLivePiSession(t *testing.T) {
	if os.Getenv("PI_ACP_LIVE") == "" {
		t.Skip("set PI_ACP_LIVE=1 to run the live pi integration test")
	}
	path, err := exec.LookPath("pi")
	if err != nil {
		t.Skipf("pi not found: %v", err)
	}

	cwd, err := os.MkdirTemp("", "pi-live")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(cwd)

	client := &liveClient{}
	cc := acptest.Connect(t, New(Options{Path: path, Env: os.Environ()}), client)

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	if _, err := cc.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "pi-live-test", Version: "1"}}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	ns, err := cc.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}

	r, err := cc.Prompt(ctx, acp.PromptRequest{
		SessionId: ns.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("Reply with exactly: OK")},
	}, nil)
	if err != nil {
		t.Fatalf("prompt 1: %v", err)
	}
	if r.StopReason != acp.StopReasonEndTurn {
		t.Errorf("stop = %q, want end_turn", r.StopReason)
	}
	text, _, _ := client.snapshot()
	if !strings.Contains(strings.ToUpper(text), "OK") {
		t.Errorf("reply = %q, want OK", text)
	}

	if _, err := cc.Prompt(ctx, acp.PromptRequest{
		SessionId: ns.SessionId,
		Prompt: []acp.ContentBlock{acp.TextBlock(
			"Use the write tool to create a file named diff-e2e.txt containing the word HELLO. Then run `cat diff-e2e.txt` with the bash tool. Then reply DONE.")},
	}, nil); err != nil {
		t.Fatalf("prompt 2: %v", err)
	}

	text, titles, diffs := client.snapshot()
	t.Logf("tool titles: %q", titles)
	t.Logf("diff paths: %q", diffs)
	if !strings.Contains(strings.ToUpper(text), "DONE") {
		t.Errorf("reply = %q, want DONE", text)
	}
	if _, err := os.Stat(cwd + "/diff-e2e.txt"); err != nil {
		t.Errorf("diff-e2e.txt not created: %v", err)
	}

	sawDiff := false
	for _, p := range diffs {
		if strings.Contains(p, "diff-e2e.txt") {
			sawDiff = true
		}
	}
	if !sawDiff {
		t.Errorf("write tool produced no structured diff content; diffs = %q", diffs)
	}

	sawBashTitle := false
	for _, title := range titles {
		if strings.Contains(title, "cat diff-e2e.txt") {
			sawBashTitle = true
		}
	}
	if !sawBashTitle {
		t.Errorf("bash tool call not titled with command; titles = %q", titles)
	}
}
