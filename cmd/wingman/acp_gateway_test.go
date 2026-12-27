package main

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

// Exercise the command's real gateway configuration, CLI and stdio protocol.
// Setup mode performs discovery and session management without model prompts.
func TestLiveACPGateway(t *testing.T) {
	mode := os.Getenv("WINGMAN_ACP_GATEWAY_LIVE")
	if mode != "setup" && mode != "prompt" {
		t.Skip("set WINGMAN_ACP_GATEWAY_LIVE=setup or prompt to test installed CLIs")
	}
	for _, name := range []string{"codex", "pi", "claude"} {
		t.Run(name, func(t *testing.T) {
			testenv.UserHome(t)
			testenv.WingmanHome(t)
			for _, key := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR"} {
				t.Setenv(key, t.TempDir())
			}
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
			cwd := t.TempDir()
			t.Chdir(cwd)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			in, toAgent := io.Pipe()
			fromAgent, out := io.Pipe()
			app := command()
			app.Reader, app.Writer = in, out
			done := make(chan error, 1)
			go func() {
				err := app.Run(ctx, []string{"wingman", "acp", name, "--backend", "wingman"})
				_ = out.CloseWithError(err)
				_ = in.CloseWithError(err)
				done <- err
			}()
			defer func() {
				_ = toAgent.Close()
				_ = fromAgent.Close()
				select {
				case err := <-done:
					if err != nil {
						t.Errorf("bridge: %v", err)
					}
				case <-time.After(10 * time.Second):
					t.Error("bridge did not exit after EOF")
				}
			}()
			client := &gatewayClient{}
			conn := acp.NewClientSideConnection(client, toAgent, fromAgent)
			init, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "gateway-test", Version: "1"}})
			if err != nil {
				t.Fatal(err)
			}
			if init.Capabilities == nil || init.Capabilities.Session == nil || init.Capabilities.Session.Options == nil || init.Capabilities.Session.Title == nil {
				t.Fatal("missing session options or title capability")
			}
			options, err := conn.SessionOptions(ctx, acp.SessionOptionsRequest{Cwd: cwd})
			if err != nil {
				t.Fatal(err)
			}
			if len(client.take()) != 0 {
				t.Fatal("session/options emitted session updates")
			}
			wantModel := gatewayTestModel(t, options.ConfigOptions)
			initial := []acp.InitialSessionConfigOption{
				{ConfigId: "model", ValueId: &wantModel},
				{ConfigId: acp.EffortConfigID, ValueId: new(acp.SessionConfigValueId("low"))},
			}
			session, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, ConfigOptions: initial})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(session.ConfigOptions, func(o acp.SessionConfigOption) bool {
				return o.Select != nil && o.ID() == "model" && o.Select.CurrentValue == wantModel
			}) {
				t.Fatalf("session/new did not select the requested model %q", wantModel)
			}
			id := session.SessionId
			title, err := conn.SetSessionTitle(ctx, acp.SetSessionTitleRequest{SessionId: id, Title: "Gateway test"})
			if err != nil {
				t.Fatal(err)
			}
			var cursor string
			if mode == "prompt" {
				result, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: id, Prompt: []acp.ContentBlock{
					acp.TextBlock("Reply only with ORCHID. Do not use any tools or modify any files."),
				}}, nil)
				if err != nil || result.StopReason != acp.StopReasonEndTurn {
					t.Fatalf("prompt stopped with %q, error %v", result.StopReason, err)
				}
				cursor = checkGatewayReply(t, client.take(), false)
			}
			list, err := conn.ListSessions(ctx, acp.ListSessionsRequest{Cwd: &cwd})
			if err != nil {
				t.Fatal(err)
			}
			if title.Title != "Gateway test" || !slices.ContainsFunc(list.Sessions, func(s acp.SessionInfo) bool {
				return s.SessionId == id && s.Title != nil && *s.Title == title.Title
			}) {
				t.Fatal("renamed session missing from session/list")
			}
			if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: id}); err != nil {
				t.Fatal(err)
			}
			if mode != "prompt" {
				return
			}
			client.take()
			if _, err := conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: id, Cwd: cwd, ReplayFrom: &acp.ReplayFrom{Start: &acp.ReplayFromStart{}}}); err != nil {
				t.Fatal(err)
			}
			replayed := checkGatewayReply(t, client.take(), true)
			if name != "pi" && replayed != cursor {
				t.Fatal("saved reply changed cursor after resume")
			}
			child, err := conn.ForkSession(ctx, acp.ForkSessionRequest{SessionId: id, Cwd: cwd, CursorId: &replayed})
			if err != nil {
				t.Fatal(err)
			}
			if child.SessionId == "" || child.SessionId == id {
				t.Fatal("fork did not create a distinct session")
			}
			if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: child.SessionId}); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: id}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func gatewayTestModel(t *testing.T, options []acp.SessionConfigOption) acp.SessionConfigValueId {
	t.Helper()
	for _, o := range options {
		if o.Select == nil || o.ID() != "model" {
			continue
		}
		id := o.Select.CurrentValue
		for _, choice := range acp.ConfigValues(o.Select.Options) {
			if model.ClassOf(string(choice.Value)) == model.ClassSmall {
				id = choice.Value
				break
			}
		}
		t.Logf("requesting model %s", id)
		return id
	}
	t.Fatal("no model picker returned by session/options")
	return ""
}

func checkGatewayReply(t *testing.T, updates []acp.SessionUpdate, replay bool) string {
	t.Helper()
	var reply strings.Builder
	var cursor string
	complete := false
	for _, u := range updates {
		if chunk := u.AgentMessageChunk; chunk != nil && chunk.Content.Text != nil {
			reply.WriteString(chunk.Content.Text.Text)
		}
		if replay && u.TokenUsage != nil {
			t.Error("token_usage was replayed")
		}
		if u.CursorUpdate != nil {
			if caps := u.CursorUpdate.Capabilities.Ptr(); caps != nil && caps.Fork != nil {
				cursor = u.CursorUpdate.CursorId
			}
		}
		complete = complete || u.ReplayComplete != nil
	}
	if !strings.Contains(strings.ToUpper(reply.String()), "ORCHID") || complete != replay {
		t.Fatalf("missing expected reply or incorrect replay marker (replay=%v)", replay)
	}
	if cursor == "" {
		t.Fatalf("no fork cursor for reply (replay=%v)", replay)
	}
	return cursor
}

type gatewayClient struct {
	mu      sync.Mutex
	updates []acp.SessionUpdate
}

func (c *gatewayClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updates = append(c.updates, n.Update)
	return nil
}

func (c *gatewayClient) take() []acp.SessionUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	updates := c.updates
	c.updates = nil
	return updates
}

func (*gatewayClient) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
}

func (*gatewayClient) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{}}, nil
}
