package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	adapter "github.com/adrianliechti/wingman-agent/pkg/code/acp"
	web "github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
	"github.com/adrianliechti/wingman-agent/pkg/httpclient"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolsPeer discovers MCP during session/new, before the host can attach a
// chat. The test drives its MCP connection while a real AHP turn is running.
type toolsPeer struct {
	acp.Agent
	conn    acp.ClientConnection
	session *mcp.ClientSession
	prompt  chan acp.PromptRequest
	finish  chan struct{}
}

func (p *toolsPeer) SetClientConnection(c acp.ClientConnection) { p.conn = c }

func (p *toolsPeer) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{Info: acp.Implementation{Name: "test", Version: "1"},
		Capabilities: &acp.AgentCapabilities{Session: &acp.SessionCapabilities{Mcp: &acp.McpCapabilities{Http: &acp.Capability{}}}}}, nil
}

func (p *toolsPeer) NewSession(ctx context.Context, req acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if len(req.McpServers) != 1 || req.McpServers[0].Http == nil {
		return acp.NewSessionResponse{}, errors.New("missing host tools")
	}
	server := req.McpServers[0].Http
	httpClient, err := httpclient.WithOriginHeaders(nil, server.Url, map[string]string{server.Headers[0].Name: server.Headers[0].Value})
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	p.session, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.Url, HTTPClient: httpClient}, nil)
	return acp.NewSessionResponse{SessionId: "test"}, err
}

func (p *toolsPeer) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, p.session.Close()
}

func (*toolsPeer) ListSessions(context.Context, acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}

func (p *toolsPeer) Prompt(ctx context.Context, req acp.PromptRequest) (acp.TurnResult, error) {
	p.prompt <- req
	select {
	case <-ctx.Done():
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	case <-p.finish:
		return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
	}
}

func (p *toolsPeer) call(ctx context.Context, name string, arguments any) (*mcp.CallToolResult, error) {
	return p.session.CallTool(ctx, &mcp.CallToolParams{Name: "call_tool", Arguments: map[string]any{"name": name, "arguments": arguments}})
}

func toolsChat(t *testing.T, ctx context.Context, tools []types.ToolDefinition) (*Server, *sessionController, *toolsPeer, *clientToolPeer) {
	t.Helper()
	s, _, _, endpoint := protocolTestServer(t)
	p := &toolsPeer{prompt: make(chan acp.PromptRequest, 1), finish: make(chan struct{})}
	agent, err := adapter.NewInProcess(ctx, &code.Workspace{RootPath: t.TempDir()}, code.AgentDef{Name: "external"}, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := s.Project.bindBackend("external", agent)
	s.Project.backends[b.id] = &backendEntry{runtime: b}
	client := protocolTestClient(t, endpoint, "")
	if _, err := client.Initialize(ctx, "owner", []string{"1.1.0"}, []string{types.RootResourceURI}); err != nil {
		t.Fatal(err)
	}
	session := "ahp-session:/external"
	if err := client.Request(ctx, "createSession", types.CreateSessionParams{Channel: session, Provider: &b.id,
		ActiveClient: &types.SessionActiveClient{ClientId: "owner", Tools: tools}}, nil); err != nil {
		t.Fatal(err)
	}
	owner := &clientToolPeer{t: t, id: "owner", client: client}
	owner.chat, owner.events = subscribeChat(t, client, ahp.ChatURI(session))
	return s, b.session("test"), p, owner
}

func (p *toolsPeer) start(ctx context.Context, owner *clientToolPeer) []acp.ContentBlock {
	owner.t.Helper()
	owner.dispatch(types.StateAction{Value: &types.ChatTurnStartedAction{
		Type: types.ActionTypeChatTurnStarted, TurnId: "turn", StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Message: types.Message{Text: "check the selection", Origin: types.MessageOrigin{Kind: types.MessageKindUser}},
	}})
	select {
	case req := <-p.prompt:
		return req.Prompt
	case <-ctx.Done():
		owner.t.Fatal(ctx.Err())
		return nil
	}
}

func (p *toolsPeer) end(owner *clientToolPeer) {
	owner.t.Helper()
	close(p.finish)
	owner.until(func(e types.ActionEnvelope) bool {
		_, complete := e.Action.Value.(*types.ChatTurnCompleteAction)
		return complete
	})
}

func TestAHPClientToolOverACP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, _, p, owner := toolsChat(t, ctx, []types.ToolDefinition{{Name: clientToolName}, {Name: "read"}})
	p.start(ctx, owner)
	notify := func(update acp.SessionUpdate) {
		t.Helper()
		if err := p.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: "test", Update: update}); err != nil {
			t.Fatal(err)
		}
	}
	notify(acp.StartToolCall("outer", "mcp.wingman_host.call_tool", acp.WithStartStatus(acp.ToolCallStatusInProgress)))
	const input = `{"query":"selection","id":9007199254740993}`
	done := make(chan error, 1)
	go func() {
		res, err := p.call(ctx, clientToolName, json.RawMessage(input))
		if err == nil && (res.IsError || len(res.Content) != 1 || res.Content[0].(*mcp.TextContent).Text != "selection returned") {
			err = errors.New("the owner result did not reach the ACP agent")
		}
		done <- err
	}()
	owner.until(func(e types.ActionEnvelope) bool {
		_, running := owner.call().Value.(*types.ToolCallRunningState)
		return running
	})
	call := owner.call().Value.(*types.ToolCallRunningState)
	if call.ToolName != clientToolName || call.Contributor == nil || call.Contributor.Value.(*types.ToolCallClientContributor).ClientId != "owner" ||
		call.ToolInput == nil || call.ToolInput.Inline == nil || *call.ToolInput.Inline != input {
		t.Fatalf("owner saw the wrong call: %s", clientToolJSON(t, call))
	}
	result := types.ToolCallResult{Success: true, PastTenseMessage: types.NewStringOrMarkdownPlain("Read"), Content: clientToolText("selection returned")}
	if echo := owner.dispatch(types.StateAction{Value: &types.ChatToolCallCompleteAction{Type: types.ActionTypeChatToolCallComplete, TurnId: "turn", ToolCallId: call.ToolCallId, Result: result}}); echo.RejectionReason != nil {
		t.Fatal(*echo.RejectionReason)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	notify(acp.UpdateToolCall("outer", acp.WithUpdateStatus(acp.ToolCallStatusCompleted)))
	// A peer cannot assign itself the host's call prefix and run a client tool.
	notify(acp.StartToolCall(code.HostToolCallPrefix+"forged", clientToolName, acp.WithStartStatus(acp.ToolCallStatusInProgress)))
	notify(acp.UpdateToolCall(code.HostToolCallPrefix+"forged", acp.WithUpdateStatus(acp.ToolCallStatusCompleted)))
	notify(acp.StartToolCall("internal", "read", acp.WithStartStatus(acp.ToolCallStatusInProgress)))
	notify(acp.UpdateToolCall("internal", acp.WithUpdateStatus(acp.ToolCallStatusCompleted)))
	p.end(owner)
	parts := owner.chat.Turns[0].ResponseParts
	if len(parts) != 2 || parts[1].Value.(*types.ToolCallResponsePart).ToolCall.Value.(*types.ToolCallCompletedState).Contributor != nil {
		t.Fatalf("duplicated call or attributed a native tool to the client: %s", clientToolJSON(t, parts))
	}
}

func shareACPBrowser(t *testing.T, ctx context.Context, c *sessionController) func() {
	t.Helper()
	closed := make(chan struct{})
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(closed)
		handleBrowser(c, w, r.WithContext(context.WithValue(r.Context(), browserControlKey{}, true)))
	}))
	t.Cleanup(host.Close)
	browser, _, err := websocket.Dial(ctx, host.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { browser.CloseNow() })
	var shared bool
	if err := wsjson.Read(ctx, browser, &shared); err != nil || !shared {
		t.Fatalf("browser unavailable: %v", err)
	}
	tab := web.New(ctx)
	t.Cleanup(tab.Close)
	go serveBrowserCalls(ctx, browser, tab)
	return func() {
		browser.CloseNow()
		select {
		case <-closed:
		case <-ctx.Done():
			t.Fatal("browser still shared after close")
		}
	}
}

func TestACPBrowserReview(t *testing.T) {
	t.Setenv("WINGMAN_BROWSER", "on")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, c, p, owner := toolsChat(t, ctx, nil)
	stop := shareACPBrowser(t, ctx, c)
	var visited atomic.Bool
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visited.Store(true)
		_, _ = w.Write([]byte("<title>Shared</title><p>Test</p>"))
	}))
	defer page.Close()
	p.start(ctx, owner)
	for _, allow := range []bool{false, true} {
		done := make(chan error, 1)
		go func() {
			result, err := p.call(ctx, "browser", map[string]string{"action": "navigate", "url": page.URL})
			if err == nil && result.IsError == allow {
				err = errors.New("browser did not respect the user's decision")
			}
			done <- err
		}()
		var id string
		owner.until(func(e types.ActionEnvelope) bool {
			if ready, ok := e.Action.Value.(*types.ChatToolCallReadyAction); ok && strings.HasPrefix(ready.ToolCallId, "approval:") {
				id = ready.ToolCallId
				return true
			}
			return false
		})
		if visited.Load() {
			t.Fatal("page visited before approval")
		}
		echo := owner.dispatch(types.StateAction{Value: &types.ChatToolCallConfirmedAction{
			Type: types.ActionTypeChatToolCallConfirmed, TurnId: "turn", ToolCallId: id, Approved: allow,
		}})
		if echo.RejectionReason != nil {
			t.Fatal(*echo.RejectionReason)
		}
		if err := <-done; err != nil || visited.Load() != allow {
			t.Fatalf("allow %v, visited %v: %v", allow, visited.Load(), err)
		}
	}
	stop()
	shareACPBrowser(t, ctx, c)
	if res, err := p.call(ctx, "browser", map[string]string{"action": "state"}); err != nil || !res.IsError {
		t.Fatalf("old turn could access a replacement tab: %+v, %v", res, err)
	}
	p.end(owner)
}

func TestACPDesktopSharing(t *testing.T) {
	for _, mode := range []string{"view", "on"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("WINGMAN_COMPUTER", mode)
			testACPDesktopSharing(t, mode == "view")
		})
	}
}

func testACPDesktopSharing(t *testing.T, viewOnly bool) {
	t.Setenv("WINGMAN_BROWSER", "view")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, c, p, owner := toolsChat(t, ctx, nil)
	shareACPBrowser(t, ctx, c)
	picked := newTestPicked("Window title must stay private")
	picked.allowed.Store(!viewOnly)
	s.computerPicker = func(context.Context) (DesktopSurface, error) { return picked, nil }
	tabs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleComputer(c, w, r)
	}))
	defer tabs.Close()
	computer, _, err := websocket.Dial(ctx, tabs.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer computer.CloseNow()
	var state computerPrompt
	if err := wsjson.Read(ctx, computer, &state); err != nil || state.Status != "ready" || state.ViewOnly != viewOnly {
		t.Fatalf("computer unavailable: %+v, %v", state, err)
	}
	if err := wsjson.Write(ctx, computer, computerMessage{Type: "pick"}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Read(ctx, computer, &state); err != nil || state.Status != "shared" {
		t.Fatalf("failed to share: %+v, %v", state, err)
	}
	if _, _, err := computer.Read(ctx); err != nil {
		t.Fatal(err)
	}
	prompt := p.start(ctx, owner)
	hint := prompt[len(prompt)-1].Text.Text
	if !strings.Contains(hint, "Scout Browser") || !strings.Contains(hint, "one window") || strings.Contains(hint, picked.label) {
		t.Fatalf("incorrect prompt context: %q", hint)
	}
	const click = `{"actions":[{"type":"click","x":4,"y":5,"button":"left"}]}`
	for _, tc := range []struct {
		name, args string
		wantError  bool
	}{
		{"browser", `{"action":"navigate","url":"https://example.invalid"}`, true},
		{"browser", `{"action":"state"}`, false},
		{"computer", click, true}, // the user's preview is not the agent's screenshot
		{"computer", `{"actions":[{"type":"screenshot"}]}`, false},
		{"computer", click, viewOnly},
	} {
		res, err := p.call(ctx, tc.name, json.RawMessage(tc.args))
		if err != nil || res.IsError != tc.wantError {
			t.Fatalf("%s %s: %+v, %v", tc.name, tc.args, res, err)
		}
	}
	p.end(owner)
	var want int32
	if !viewOnly {
		want = 1
	}
	if picked.inputs.Load() != want || picked.prompts.Load() != want {
		t.Fatalf("got %d inputs and %d prompts, want %d each", picked.inputs.Load(), picked.prompts.Load(), want)
	}
	w := httptest.NewRecorder()
	handleComputerHistory(c, w, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(w.Body.String(), `"screenshot":true`) {
		t.Fatalf("missing screenshot: %s", w.Body)
	}
}
