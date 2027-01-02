package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/httpclient"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hostPeer struct {
	adapterProtocolAgent
	created chan []acp.McpServer
}

func (p *hostPeer) NewSession(ctx context.Context, req acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	p.created <- req.McpServers
	return p.adapterProtocolAgent.NewSession(ctx, req)
}

func (*hostPeer) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}

func connectHost(t *testing.T, ctx context.Context, servers []acp.McpServer, useHTTP bool) *mcp.ClientSession {
	t.Helper()
	if len(servers) != 1 || (servers[0].Http != nil) != useHTTP {
		t.Fatal("wrong MCP server or transport")
	}
	var transport mcp.Transport
	if h := servers[0].Http; h != nil {
		client, err := httpclient.WithOriginHeaders(&http.Client{}, h.Url, map[string]string{h.Headers[0].Name: h.Headers[0].Value})
		if err != nil {
			t.Fatal(err)
		}
		transport = &mcp.StreamableClientTransport{Endpoint: h.Url, HTTPClient: client}
	} else {
		s := servers[0].Stdio
		cmd := exec.CommandContext(ctx, s.Command, s.Args...)
		cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
		for _, v := range s.Env {
			cmd.Env = append(cmd.Env, v.Name+"="+v.Value)
		}
		transport = &mcp.CommandTransport{Command: cmd}
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, nil).Connect(ctx, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestACPHostTools(t *testing.T) {
	for _, transport := range []string{"http", "stdio"} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			t.Cleanup(cancel)
			p := &hostPeer{created: make(chan []acp.McpServer, 1)}
			p.caps.Delete = &acp.Capability{}
			if transport == "http" {
				p.caps.Mcp = &acp.McpCapabilities{Http: &acp.Capability{}}
			}
			prompts, finish := make(chan acp.PromptRequest, 1), make(chan struct{}, 1)
			p.promptFn = func(ctx context.Context, req acp.PromptRequest) (acp.TurnResult, error) {
				prompts <- req
				select {
				case <-finish:
					return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
				case <-ctx.Done():
					return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
				}
			}
			a := newAdapterForTest(t, p)
			a.EnableHostTools()
			id, err := a.NewSession(ctx)
			if err != nil || !a.HostToolsEnabled(id) {
				t.Fatalf("new session: %v", err)
			}
			client := connectHost(t, ctx, <-p.created, transport == "http")
			if err := a.LoadSession(ctx, "saved"); err != nil {
				t.Fatal(err)
			}
			other := connectHost(t, ctx, p.resumeCalls()[0].McpServers, transport == "http")
			list := func(c *mcp.ClientSession) string {
				t.Helper()
				res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "list_tools", Arguments: map[string]any{}})
				if err != nil || res.IsError {
					t.Fatalf("list: %+v, %v", res, err)
				}
				return res.Content[0].(*mcp.TextContent).Text
			}
			call := func(name string, fail bool) *mcp.CallToolResult {
				t.Helper()
				result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "call_tool", Arguments: map[string]any{
					"name": name, "arguments": map[string]any{"action": "screenshot"},
				}})
				if err != nil || result.IsError != fail {
					t.Fatalf("call %s: %+v, %v", name, result, err)
				}
				return result
			}
			if got := list(client); got != "[]" {
				t.Fatalf("idle catalog: %s", got)
			}
			call("computer", true)
			var shot bytes.Buffer
			if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
				t.Fatal(err)
			}
			turns := make(chan string, 8)
			control := tool.Tool{Name: "computer", Description: "Test screen", Parameters: map[string]any{"type": "object"},
				Effect: tool.StaticEffect(tool.EffectReadOnly),
				Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
					runtime := hook.RuntimeFromContext(ctx)
					request, ok := hook.ToolCallFromContext(ctx)
					if !ok || request.Name != "computer" || !strings.HasPrefix(request.ID, code.HostToolCallPrefix) ||
						code.SessionIDFromContext(ctx) != id || runtime.SessionID != id || runtime.TurnID == "" || args["action"] != "screenshot" {
						return tool.Result{}, errors.New("missing call context")
					}
					turns <- runtime.TurnID
					return tool.Result{Content: tool.Content{tool.TextBlock("first"), {Image: &tool.ImageContent{Data: shot.Bytes(), MIMEType: "image/png"}}, tool.TextBlock("last")},
						Metadata: map[string]any{"private": "local only"}}, nil
				}}
			if err := a.SetHostTools(id, func() []tool.Tool {
				return []tool.Tool{control, {Name: "hidden", Hidden: true, Execute: control.Execute}}
			}); err != nil {
				t.Fatal(err)
			}
			if err := a.SetHostContext(id, func() string { return "One window shared." }); err != nil {
				t.Fatal(err)
			}
			run := func(shared bool) []harness.Content {
				t.Helper()
				events, err := a.Send(ctx, id, []harness.Content{{Text: "check it"}})
				if err != nil {
					t.Fatal(err)
				}
				select {
				case req := <-prompts:
					if len(req.Prompt) != 2 || req.Prompt[0].Text.Text != "check it" || strings.Contains(req.Prompt[1].Text.Text, "One window shared") != shared {
						t.Fatalf("wrong prompt: %+v", acp.ContentFromBlocks(req.Prompt))
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if got := list(client); strings.Contains(got, "Test screen") != shared || strings.Contains(got, "hidden") || list(other) != "[]" {
					t.Fatalf("wrong catalog: %s", got)
				}
				if shared {
					// Replacing the offer mid-turn must not redirect calls.
					_ = a.SetHostTools(id, func() []tool.Tool { return nil })
					_ = a.SetHostContext(id, nil)
					call("hidden", true)
					call("shell", true)
					for range 2 {
						r := call("computer", false)
						data, _ := json.Marshal(r)
						if len(r.Content) != 3 || r.Content[0].(*mcp.TextContent).Text != "first" || !bytes.Equal(r.Content[1].(*mcp.ImageContent).Data, shot.Bytes()) ||
							r.Content[2].(*mcp.TextContent).Text != "last" || bytes.Contains(data, []byte("local only")) {
							t.Fatalf("bad model result: %s", data)
						}
					}
				} else {
					call("computer", true)
				}
				finish <- struct{}{}
				var content []harness.Content
				for msg, err := range events {
					if err != nil {
						t.Fatal(err)
					}
					content = append(content, msg.Content...)
				}
				return content
			}
			events := run(true)
			if len(events) != 4 || events[0].ToolCall == nil || events[1].ToolResult == nil || events[0].ToolCall.ID != events[1].ToolResult.ID || <-turns != <-turns {
				t.Fatalf("wrong events: %+v", events)
			}
			if len(a.Messages(id)[0].Content) != 1 || list(client) != "[]" {
				t.Fatal("leaked host prompt or grant after turn")
			}
			if calls := a.ComputerCalls(id); len(calls) != 2 || calls[0].Metadata["private"] != "local only" {
				t.Fatalf("missing computer history: %+v", calls)
			}
			run(false)
			if err := a.DeleteSession(ctx, id); err != nil {
				t.Fatal(err)
			}
			if r, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "list_tools"}); err == nil && !r.IsError {
				t.Fatal("deleted session still accepted its credential")
			}
			if !a.HostToolsEnabled("saved") {
				t.Fatal("deleting another session revoked the resumed session")
			}
			if err := a.Close(); err != nil || a.HostToolsEnabled("saved") {
				t.Fatalf("close did not revoke the resumed session: %v", err)
			}
		})
	}
}

func TestACPHostRejectsDuplicateSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p := &hostPeer{created: make(chan []acp.McpServer, 1)}
	p.caps.Mcp = &acp.McpCapabilities{Http: &acp.Capability{}}
	a := newAdapterForTest(t, p)
	a.EnableHostTools()
	// The peer's first session/new will also return this ID.
	if err := a.LoadSession(ctx, "new-1"); err != nil {
		t.Fatal(err)
	}
	original := a.session("new-1")
	if _, err := a.NewSession(ctx); err == nil || a.session("new-1") != original {
		t.Fatalf("duplicate session replaced the open chat: %v", err)
	}
	rejected := (<-p.created)[0].Http
	req, err := http.NewRequestWithContext(ctx, "POST", rejected.Url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(rejected.Headers[0].Name, rejected.Headers[0].Value)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("duplicate session kept its MCP credential: %s", resp.Status)
	}
}

func TestStandaloneACPTerminalSkills(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	ws, err := code.NewWorkspace(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	p := &hostPeer{created: make(chan []acp.McpServer, 1)}
	seen := make(chan acp.PromptRequest, 1)
	p.promptFn = func(ctx context.Context, req acp.PromptRequest) (acp.TurnResult, error) {
		seen <- req
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
	a := newAdapterForTest(t, p)
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if a.HostToolsEnabled(id) || len(<-p.created) != 0 {
		t.Fatal("standalone session started an unneeded MCP server")
	}
	const prompt = "/review a calendar $design"
	input, _, err := ws.ExpandTerminalSkills(prompt, []harness.Content{{Text: prompt}})
	if err != nil || len(input) != 2 || !input[1].Hidden || !strings.Contains(input[1].Text, "review") {
		t.Fatalf("terminal skills: %v, %d blocks", err, len(input))
	}
	events, err := a.Send(t.Context(), id, input)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range events {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := (<-seen).Prompt; len(got) != 2 || got[1].Text.Text != input[1].Text {
		t.Fatal("ACP prompt did not preserve the terminal's skill selection")
	}
}

func TestACPHostToolPolicyAndCancellation(t *testing.T) {
	f := newTurnFixture(t)
	s := f.sess
	started := make(chan struct{})
	item := tool.Tool{Name: "editor", Effect: func(args map[string]any) tool.Effect {
		if args["action"] == "read" {
			return tool.EffectReadOnly
		}
		return tool.EffectMutates
	}, Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
		if args["action"] != "read" {
			return tool.Result{}, errors.New("unexpected write")
		}
		close(started)
		<-ctx.Done()
		return tool.Result{}, ctx.Err()
	}}
	h := &sessionHost{offer: func() []tool.Tool { return []tool.Tool{item} }}
	s.host = h
	prompt := s.shareHostTools(f.turn, []harness.Content{{Text: "question"}})
	if len(prompt) != 2 {
		t.Fatal("missing host tool hint")
	}
	// Some CLIs combine user text blocks and some replay each individually.
	for _, blocks := range [][]acp.ContentBlock{acp.ContentToBlocks(prompt), {acp.TextBlock("question" + prompt[1].Text)}, {acp.TextBlock("question\n" + prompt[1].Text)}} {
		content := messageContent(userMessage, "id", blocks)
		if len(content) != 1 || content[0].Text != "question" {
			t.Fatalf("history exposed the host prompt: %+v", content)
		}
	}
	active, grant := s.hostGrant(h)
	if active != f.turn || grant == nil {
		t.Fatal("missing active grant")
	}
	for _, mode := range []string{"plan", "read-only", "https://agentclientprotocol.com/protocol/session-modes#plan", "collaboration_mode"} {
		if mode == "collaboration_mode" {
			s.config = []acp.SessionConfigOption{acp.SelectConfigOption("collaboration_mode", "Mode", "plan", nil)}
			s.config[0].Select.Category = new(acp.SessionConfigOptionCategory("_codex_collaboration_mode"))
		} else {
			s.config = modeSession("session", mode).config
		}
		result := s.callHostTool(t.Context(), active, grant, item, json.RawMessage(`{"action":"write"}`))
		if !result.IsError || !strings.Contains(result.Content.Text(), "read-only") {
			t.Fatalf("write accepted in %s: %+v", mode, result)
		}
		shown := f.emitted()
		last := shown[len(shown)-1].Content
		if r := last[len(last)-1].ToolResult; r == nil || !r.IsError || !strings.Contains(r.Content.Text(), "read-only") {
			t.Fatalf("missing refusal in transcript in %s", mode)
		}
	}
	done := make(chan tool.Result, 1)
	go func() {
		done <- s.callHostTool(t.Context(), active, grant, item, json.RawMessage(`{"action":"read"}`))
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("allowed call never ran")
	}
	f.agent.Cancel("session")
	select {
	case result := <-done:
		if !result.IsError {
			t.Fatalf("cancelled call returned success: %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not release the call")
	}
	if _, current := s.hostGrant(h); current != nil {
		t.Fatal("cancelled grant still allowed calls")
	}
	active.updateMu.Lock()
	msgs := s.cancelOutstandingToolCalls(f.agent, active)
	active.updateMu.Unlock()
	if len(msgs) != 1 || msgs[0].Content[0].ToolResult == nil || !msgs[0].Content[0].ToolResult.IsError {
		t.Fatalf("cancelled call not settled: %+v", msgs)
	}
}

func TestACPHostToolsNeedNegotiatedTransport(t *testing.T) {
	a := &Agent{sessions: map[string]*sessionState{"s": newSessionState("s")}}
	a.EnableHostTools()
	if a.bridge != nil || a.HostToolsEnabled("s") || !errors.Is(a.SetHostTools("s", nil), errors.ErrUnsupported) {
		t.Fatal("agent without MCP advertised host tools")
	}
}

func TestHostCallIdentification(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		host       bool
	}{
		{"mcp.wingman_host.call_tool", "", true},
		{"mcp__wingman_host__call_tool", "", true},
		{"mcp_wingman_host_call_tool", "", true},
		{"wingman_host-call_tool", "", true},
		{"wingman_host_call_tool", "", true},
		{"MCP Tool call_tool", `{"Arguments":{},"ServerName":"wingman_host","ToolName":"call_tool"}`, true},
		{"MCP Tool call_tool", `{"ServerName":"other","ToolName":"call_tool"}`, false},
		{"MCP Tool call_tool", "", false},
		{"mcp__wingman_host__list_tools", "", false},
		{"call_tool", "", false},
	} {
		view := toolView{name: tc.name, args: tc.args}
		if got := view.isHostCall(); got != tc.host {
			t.Errorf("identified %q with %q as host call: %t", tc.name, tc.args, got)
		}
	}
}
