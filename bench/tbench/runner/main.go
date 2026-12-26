// Command runner executes a single ACP v2 turn inside a disposable Harbor
// environment. Harbor 0.25 reads the event stream and summary to build ATIF.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type client struct {
	mu     sync.Mutex
	events *json.Encoder
}

func (c *client) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.events.Encode(map[string]any{"event_type": "session_update", "payload": n})
}

func (*client) RequestPermission(_ context.Context, r acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	for _, option := range r.Options {
		if option.Kind == acp.PermissionOptionKindAllowOnce {
			return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(option.OptionId)}, nil
		}
	}
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
}

func (*client) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound(acp.MethodElicitationCreate)
}

func run(binary, logs, instruction string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	events, err := os.OpenFile(filepath.Join(logs, "acp-events.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer events.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "acp")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()

	conn := acp.NewClientSideConnection(&client{events: json.NewEncoder(events)}, in, out)
	return runTurn(ctx, conn, cwd, logs, instruction)
}

func runTurn(ctx context.Context, conn *acp.ClientSideConnection, cwd, logs, instruction string) error {
	init, err := conn.Initialize(ctx, acp.InitializeRequest{
		Info:         acp.Implementation{Name: "wingman-tbench", Version: "1"},
		Capabilities: &acp.ClientCapabilities{},
	})
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
	if err != nil {
		return fmt.Errorf("new session: %w", err)
	}
	// Harbor also runs Claude Code and Codex without approval prompts in
	// these disposable containers. Limit the setting to this one session.
	_, err = conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{
		ValueId: &acp.SetSessionConfigOptionValueId{SessionId: session.SessionId, ConfigId: "unattended", Value: "on"},
	})
	if err != nil {
		return fmt.Errorf("enable unattended benchmark session: %w", err)
	}
	result, err := conn.Prompt(ctx, acp.PromptRequest{
		SessionId: session.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock(instruction)},
	}, nil)
	if err != nil {
		return fmt.Errorf("prompt: %w", err)
	}
	summary, err := json.Marshal(map[string]any{
		"initialize":      init,
		"agent_info":      init.Info,
		"session":         session,
		"instruction":     instruction,
		"requested_model": os.Getenv("WINGMAN_MODEL"),
		"prompt_response": map[string]any{"stopReason": result.StopReason, "usage": harborUsage(result.Usage)},
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(logs, "acp-summary.json"), summary, 0600)
}

// Wingman's ACP server reports disjoint token counts. Harbor expects input to
// include cache reads and writes, and output to include reasoning. Leave the
// original state update intact in the event log.
func harborUsage(usage *acp.Usage) *acp.Usage {
	if usage == nil {
		return nil
	}
	u := *usage
	if u.CachedReadTokens != nil {
		u.InputTokens += *u.CachedReadTokens
	}
	if u.CachedWriteTokens != nil {
		u.InputTokens += *u.CachedWriteTokens
	}
	if u.ThoughtTokens != nil {
		u.OutputTokens += *u.ThoughtTokens
	}
	return &u
}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: runner WINGMAN LOG_DIR INSTRUCTION")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
