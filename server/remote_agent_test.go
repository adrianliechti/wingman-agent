package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/remote"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/google/uuid"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// remoteModel answers by what the user said last. Any other request, such as
// an automatic review, gets an answer that is no verdict.
type remoteModel struct {
	modelsReady <-chan struct{}
	mu          sync.Mutex
	started     chan struct{} // receives once a slow answer has begun
	resume      chan struct{} // lets a slow answer end
	calls       int
}

func (m *remoteModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/models" {
		if m.modelsReady != nil {
			select {
			case <-m.modelsReady:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"gpt-6-sol"},{"id":"gpt-6-luna"}]}`)
		return
	}
	var request struct {
		Input []struct {
			Type, Role string
			Content    json.RawMessage
			Output     json.RawMessage
		}
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &request)
	var texts []string
	output := ""
	for _, item := range request.Input {
		if item.Type == "function_call_output" {
			output = string(item.Output)
			continue
		}
		var parts []struct{ Text string }
		if item.Role == "user" && json.Unmarshal(item.Content, &parts) == nil {
			for _, part := range parts {
				texts = append(texts, part.Text)
			}
			output = ""
		}
	}
	last := ""
	for _, text := range texts {
		if slices.Contains([]string{"hello", "slow", "command", "question"}, text) || strings.HasPrefix(text, "steer") {
			last = text
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(format string, args ...any) {
		fmt.Fprintf(w, "data: "+format+"\n\n", args...)
		w.(http.Flusher).Flush()
	}
	call := func(name string, arguments any) {
		inner, _ := json.Marshal(arguments)
		quoted, _ := json.Marshal(string(inner))
		m.mu.Lock()
		m.calls++
		id := m.calls
		m.mu.Unlock()
		event(`{"type":"response.output_item.done","sequence_number":1,"output_index":0,"item":{"type":"function_call","id":"fc_%d","call_id":"call_%d","name":"%s","arguments":%s,"status":"completed"}}`, id, id, name, quoted)
		event(`{"type":"response.completed","sequence_number":2,"response":{"usage":{"input_tokens":3,"output_tokens":1}}}`)
	}
	say := func(parts ...func() string) {
		whole, id := "", uuid.NewString()
		for i, part := range parts {
			text := part()
			whole += text
			quoted, _ := json.Marshal(text)
			event(`{"type":"response.output_text.delta","sequence_number":%d,"item_id":"%s","output_index":0,"content_index":0,"delta":%s}`, i+1, id, quoted)
		}
		quoted, _ := json.Marshal(whole)
		event(`{"type":"response.completed","sequence_number":9,"response":{"output":[{"type":"message","id":"%s","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":%s,"annotations":[]}]}],"usage":{"input_tokens":40,"output_tokens":2}}}`, id, quoted)
	}
	text := func(text string) func() string { return func() string { return text } }
	switch {
	case output != "":
		say(text("The tool said " + output))
	case strings.Contains(strings.Join(texts, "\n"), `<skill-instructions skill="design">`):
		say(text("Received the canvas guide"))
	case last == "command":
		command := "rm -rf ../elsewhere && echo from-the-other-computer"
		if runtime.GOOS == "windows" {
			command = "Remove-Item -Recurse -Force ../elsewhere; echo from-the-other-computer"
		}
		arguments := map[string]any{"command": command, "description": "Remove a folder"}
		if strings.Contains(string(body), "sandbox_permissions") {
			// In a sandbox it would run without a question.
			arguments["sandbox_permissions"], arguments["justification"] = "require_escalated", "It is outside of the project"
		}
		call("exec", arguments)
	case last == "question":
		call("elicit", map[string]any{"questions": []any{map[string]any{"question": "Which color?", "options": []any{
			map[string]any{"label": "Red", "description": "Warm"}, map[string]any{"label": "Blue", "description": "Cold"},
		}}}})
	case last == "slow":
		say(text("First "), func() string {
			m.started <- struct{}{}
			select {
			case <-m.resume:
			case <-r.Context().Done():
			}
			return "second"
		})
	default:
		say(text("Hello "), text("from Wingman"))
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// cutTransport reaches a host over connections a test can cut.
type cutTransport struct {
	http.Transport
	mu    sync.Mutex
	conns []net.Conn
	down  bool
	delay atomic.Int64 // of what the host sends
}

type delayedConn struct {
	net.Conn
	transport *cutTransport
}

func (c delayedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	time.Sleep(time.Duration(c.transport.delay.Load()))
	return n, err
}

func newCutTransport() *cutTransport {
	c := &cutTransport{}
	c.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.down {
			return nil, errors.New("the network is down")
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err == nil {
			c.conns = append(c.conns, conn)
			conn = delayedConn{conn, c}
		}
		return conn, err
	}
	return c
}

func (c *cutTransport) set(down bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = down
	if down {
		for _, conn := range c.conns {
			_ = conn.Close()
		}
		c.conns = nil
	}
}

// remoteUI answers what an agent asks and records what it was told.
type remoteUI struct {
	mu      sync.Mutex
	asked   []string
	notices []string
	confirm func(context.Context) (bool, error)
}

func (u *remoteUI) Confirm(ctx context.Context, message string) (bool, error) {
	u.mu.Lock()
	u.asked = append(u.asked, message)
	confirm := u.confirm
	u.mu.Unlock()
	if confirm != nil {
		return confirm(ctx)
	}
	return true, nil
}

func (u *remoteUI) Elicit(_ context.Context, request tool.ElicitRequest) (tool.ElicitResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.asked = append(u.asked, request.Message)
	field := request.Fields[0]
	return tool.ElicitResult{Action: tool.ElicitAccept, Content: map[string]any{field.Name: field.Enum[1]}}, nil
}

func (u *remoteUI) Notice(_ string, notice code.Notice) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.notices = append(u.notices, notice.Message)
}

type remoteSite struct {
	model     *remoteModel
	host      *Host
	endpoint  string
	folder    string
	transport *cutTransport
}

func newRemoteSite(t *testing.T) *remoteSite {
	t.Helper()
	return newRemoteSiteWithDiscovery(t, nil)
}

func newRemoteSiteWithDiscovery(t *testing.T, ready <-chan struct{}) *remoteSite {
	t.Helper()
	testenv.WingmanHome(t)
	model := &remoteModel{modelsReady: ready, started: make(chan struct{}, 8), resume: make(chan struct{}, 8)}
	gateway := httptest.NewServer(model)
	t.Cleanup(gateway.Close)
	t.Setenv("WINGMAN_URL", gateway.URL)
	t.Setenv("WINGMAN_MODEL", "gpt-6-sol")
	root := canonicalPath(t.TempDir())
	folder, _ := hostTestProject(t, root, "project")
	hostTestProject(t, root, "elsewhere")
	host, err := NewHost(t.Context(), hostTestOptions(t, root, ""))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(host.DeviceHandler())
	t.Cleanup(func() { server.CloseClientConnections(); server.Close(); host.Close() })
	return &remoteSite{model: model, host: host, endpoint: server.URL, folder: folder, transport: newCutTransport()}
}

func (s *remoteSite) agent(t *testing.T, folder string) *remote.Agent {
	t.Helper()
	return s.agentOver(t, s.transport, folder)
}

func (s *remoteSite) agentOver(t *testing.T, transport *cutTransport, folder string) *remote.Agent {
	t.Helper()
	agent, err := remote.New(t.Context(), remote.Config{Computer: "home", URL: s.endpoint, Transport: transport, Provider: "wingman", Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Close() })
	return agent
}

func (s *remoteSite) session(t *testing.T) (*remote.Agent, *remoteUI, string) {
	t.Helper()
	agent := s.agent(t, s.folder)
	ui := &remoteUI{}
	agent.SetUI(ui)
	id, err := agent.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return agent, ui, id
}

type remoteTurn struct {
	text, reasoning string
	calls, results  []string
	commits, resets int
	err             error
}

// remoteSend runs a turn to its end, calling each for every message.
func remoteSend(ctx context.Context, agent *remote.Agent, id, text string, each func()) (turn remoteTurn) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	ctx = harness.WithStreamEventHandlers(ctx, harness.StreamEventHandlers{Commit: func() { turn.commits++ }, Reset: func() { turn.resets++ }})
	stream, err := agent.Send(ctx, id, []harness.Content{{Text: text}})
	if err != nil {
		turn.err = err
		return turn
	}
	for message, err := range stream {
		if err != nil {
			turn.err = err
			break
		}
		for _, content := range message.Content {
			turn.text += content.Text
			if content.ToolCall != nil && !content.ToolCall.Partial {
				turn.calls = append(turn.calls, content.ToolCall.Name)
			}
			if content.ToolResult != nil {
				turn.results = append(turn.results, content.ToolResult.Content.String())
			}
		}
		if each != nil {
			each()
		}
	}
	return turn
}

func remoteHistory(agent *remote.Agent, id string) string {
	var lines []string
	for _, message := range agent.Messages(id) {
		for _, content := range message.Content {
			switch {
			case content.ToolCall != nil:
				lines = append(lines, "call "+content.ToolCall.Name)
			case content.ToolResult != nil:
				lines = append(lines, "result "+strings.TrimSpace(content.ToolResult.Content.String()))
			case content.Text != "":
				lines = append(lines, string(message.Role)+" "+content.Text)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func remoteWait(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out: " + what)
		}
	}
}

func TestRemoteAgentRunsATurn(t *testing.T) {
	// Finish discovery after the session receives the initial model schema.
	ready := make(chan struct{})
	site := newRemoteSiteWithDiscovery(t, ready)
	agent, _, id := site.session(t)
	var refreshed atomic.Bool
	agent.SetSessionUpdateHandler(func(session string) {
		models, _ := agent.Models(id)
		if session == id && len(models) == 2 {
			refreshed.Store(true)
		}
	})
	close(ready)
	remoteWait(t, "model discovery notification", refreshed.Load)
	agent.SetSessionUpdateHandler(nil)
	if computer, folder := agent.Location(); agent.Name() != "wingman@home" || computer != "home" || folder != filepath.ToSlash(site.folder) {
		t.Fatalf("the agent %s works on %s in %s", agent.Name(), computer, folder)
	}
	models, current := agent.Models(id)
	if current != "gpt-6-sol" || len(models) != 2 {
		t.Fatalf("models %+v, current %q", models, current)
	}
	if err := agent.SetModel(t.Context(), id, "gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	if _, current := agent.Models(id); current != "gpt-6-luna" {
		t.Fatalf("the model is still %q", current)
	}
	if modes, mode := agent.Modes(id); mode != code.AgentModeID || len(modes) < 2 {
		t.Fatalf("modes %+v, current %q", modes, mode)
	}
	if err := agent.SetUnattended(t.Context(), id, true); err != nil || !agent.Unattended(id) {
		t.Fatalf("not unattended: %v", err)
	}
	before := agent.HistoryVersion(id)
	turn := remoteSend(t.Context(), agent, id, "hello", nil)
	if turn.err != nil || turn.text != "Hello from Wingman" || turn.resets != 0 {
		t.Fatalf("the turn was %+v", turn)
	}
	if got := remoteHistory(agent, id); got != "user hello\nassistant Hello from Wingman" {
		t.Fatalf("history:\n%s", got)
	}
	if after := agent.HistoryVersion(id); after.Revision != before.Revision || after.MessageCount != 2 {
		t.Fatalf("the history went from %+v to %+v", before, after)
	}
	if usage := agent.Usage(id); usage.LastInputTokens != 40 || usage.OutputTokens != 2 || usage.ContextWindow == 0 {
		t.Fatalf("usage %+v", usage)
	}

	// Another one opens the same session, whatever folder it is in.
	other := site.agent(t, "")
	if err := other.LoadSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	_, folder := other.Location()
	if got := remoteHistory(other, id); !strings.HasPrefix(got, "user hello") || folder != site.folder {
		t.Fatalf("the other shows %q in %s", got, folder)
	}
	if err := other.LoadSession(t.Context(), "missing"); !errors.Is(err, code.ErrSessionNotFound) {
		t.Fatalf("a missing session: %v", err)
	}
}

func TestRemoteTerminalSkills(t *testing.T) {
	site := newRemoteSite(t)
	terminal, err := remote.New(t.Context(), remote.Config{
		Computer: "home", URL: site.endpoint, Transport: site.transport,
		Provider: "wingman", Folder: site.folder, TUI: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	id, err := terminal.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check := func(a *remote.Agent, wantDesign bool) {
		t.Helper()
		has := func(name string) bool {
			return slices.ContainsFunc(a.Commands(id), func(c code.Command) bool { return c.Name == name })
		}
		remoteWait(t, "missing skill completions", func() bool { return has("review") })
		if has("design") != wantDesign {
			t.Fatalf("wrong design completion for client, want %v", wantDesign)
		}
		turn := remoteSend(t.Context(), a, id, "check $design", nil)
		if turn.err != nil || (turn.text == "Received the canvas guide") != wantDesign {
			t.Fatalf("expected design instructions = %v, got %+v", wantDesign, turn)
		}
	}
	check(terminal, false)
	if turn := remoteSend(t.Context(), terminal, id, "/design calendar", nil); turn.err == nil || !strings.Contains(turn.err.Error(), "Unknown command: /design") {
		t.Fatalf("terminal command should stop at the host: %+v", turn)
	}
	other := site.agent(t, site.folder)
	if err := other.LoadSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	check(other, true)
}

func TestRemoteAgentListsAFolder(t *testing.T) {
	site := newRemoteSite(t)
	agent, _, id := site.session(t)
	if turn := remoteSend(t.Context(), agent, id, "hello", nil); turn.err != nil {
		t.Fatal(turn.err)
	}
	second, err := agent.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := agent.ListSessions(t.Context())
	if err != nil || len(sessions) != 1 || sessions[0].ID != id || sessions[0].Dir != site.folder {
		t.Fatalf("sessions %+v: %v", sessions, err)
	}
	elsewhere := site.agent(t, filepath.Join(filepath.Dir(site.folder), "elsewhere"))
	if sessions, err := elsewhere.ListSessions(t.Context()); err != nil || len(sessions) != 0 {
		t.Fatalf("sessions of another folder %+v: %v", sessions, err)
	}
	// Going back to the first session leaves nothing of the unused one.
	if err := agent.LoadSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	remoteWait(t, "the unused session stays", func() bool { return !hasSession(site.host, "ahp-session:/"+second) })
	if err := agent.DeleteSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if sessions, err := agent.ListSessions(t.Context()); err != nil || len(sessions) != 0 {
		t.Fatalf("the deleted session is listed: %+v %v", sessions, err)
	}
}

func TestRemoteAgentAsks(t *testing.T) {
	site := newRemoteSite(t)
	agent, ui, id := site.session(t)
	turn := remoteSend(t.Context(), agent, id, "command", nil)
	if turn.err != nil || !slices.Equal(turn.calls, []string{"Run command"}) || len(turn.results) != 1 || !strings.Contains(turn.results[0], "from-the-other-computer") {
		t.Fatalf("the turn was %+v, asked %q", turn, ui.asked)
	}
	if len(ui.asked) != 1 || !strings.Contains(ui.asked[0], "elsewhere") {
		t.Fatalf("asked %q", ui.asked)
	}
	turn = remoteSend(t.Context(), agent, id, "question", nil)
	if turn.err != nil || !strings.Contains(turn.text, "Blue") || len(ui.asked) != 2 || ui.asked[1] != "Which color?" {
		t.Fatalf("the turn was %+v, asked %q", turn, ui.asked)
	}
	ui.confirm = func(context.Context) (bool, error) { return false, nil }
	turn = remoteSend(t.Context(), agent, id, "command", nil)
	if turn.err != nil || len(turn.results) != 1 || !strings.Contains(turn.results[0], "denied") {
		t.Fatalf("the turn was %+v", turn)
	}
}

func TestRemoteAgentSharesASession(t *testing.T) {
	site := newRemoteSite(t)
	first, firstUI, id := site.session(t)
	if turn := remoteSend(t.Context(), first, id, "hello", nil); turn.err != nil {
		t.Fatal(turn.err)
	}
	second := site.agent(t, site.folder)
	secondUI := &remoteUI{}
	second.SetUI(secondUI)
	if err := second.LoadSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}

	// An answer on one ends the question on the other.
	ended := make(chan struct{})
	firstUI.confirm = func(ctx context.Context) (bool, error) { <-ctx.Done(); close(ended); return false, ctx.Err() }
	if turn := remoteSend(t.Context(), first, id, "command", nil); turn.err != nil || len(turn.results) != 1 || !strings.Contains(turn.results[0], "from-the-other-computer") {
		t.Fatalf("the turn was %+v", turn)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the first still asks")
	}

	done := make(chan remoteTurn, 1)
	go func() { done <- remoteSend(t.Context(), first, id, "slow", nil) }()
	<-site.model.started
	remoteWait(t, "the other sees no turn", func() bool { return second.Busy(id) })
	if first.Busy(id) {
		t.Fatal("its own turn counts as another's")
	}
	if err := second.Steer(t.Context(), id, code.TurnInput{ID: "steer-1", Content: []harness.Content{{Text: "steer it"}}}); err != nil {
		t.Fatal(err)
	}
	// Steering interrupts the answer.
	if turn := <-done; turn.err != nil || turn.text != "First Hello from Wingman" {
		t.Fatalf("the turn was %+v", turn)
	}
	remoteWait(t, "the steering was not answered", func() bool {
		return !second.Busy(id) && strings.Contains(remoteHistory(second, id), "user steer it\nassistant Hello from Wingman")
	})
	if a, b := remoteHistory(first, id), remoteHistory(second, id); a != b {
		t.Fatalf("one shows\n%s\nand the other\n%s", a, b)
	}

	go func() { done <- remoteSend(t.Context(), first, id, "slow", nil) }()
	<-site.model.started
	remoteWait(t, "the other sees no turn", func() bool { return second.Busy(id) })
	second.Cancel(id)
	if turn := <-done; !errors.Is(turn.err, context.Canceled) || t.Context().Err() != nil {
		t.Fatalf("the turn was %+v", turn)
	}
}

func TestRemoteAgentCancelsAndDetaches(t *testing.T) {
	site := newRemoteSite(t)
	agent, _, id := site.session(t)
	running := func() bool {
		client := protocolTestClient(t, "ws"+strings.TrimPrefix(site.endpoint, "http")+"/ahp", "")
		_, _ = client.Initialize(t.Context(), "check-"+uuid.NewString(), []string{"1.0.0"}, nil)
		var list types.ListSessionsResult
		if err := client.Request(t.Context(), "listSessions", types.ListSessionsParams{Channel: types.RootResourceURI}, &list); err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(list.Items, func(item types.SessionSummary) bool { return item.Status&types.SessionStatusInProgress != 0 })
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan remoteTurn, 1)
	go func() { done <- remoteSend(ctx, agent, id, "slow", nil) }()
	<-site.model.started
	cancel()
	if turn := <-done; !errors.Is(turn.err, context.Canceled) {
		t.Fatalf("the turn was %+v", turn)
	}
	if running() {
		t.Fatal("the cancelled turn still runs")
	}

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	go func() { done <- remoteSend(ctx, agent, id, "slow", nil) }()
	<-site.model.started
	agent.Detach()
	cancel()
	<-done
	if err := agent.Close(); err != nil {
		t.Fatal(err)
	}
	if !running() {
		t.Fatal("leaving stopped the turn")
	}
	again := site.agent(t, site.folder)
	if err := again.LoadSession(t.Context(), id); err != nil || !again.Busy(id) {
		t.Fatalf("the turn is not shown again: %v", err)
	}
	site.model.resume <- struct{}{}
	remoteWait(t, "the turn does not end", func() bool {
		return !again.Busy(id) && strings.HasSuffix(remoteHistory(again, id), "assistant First second")
	})
}

func TestRemoteAgentSurvivesALostConnection(t *testing.T) {
	site := newRemoteSite(t)
	agent, ui, id := site.session(t)
	done := make(chan remoteTurn, 1)
	go func() { done <- remoteSend(t.Context(), agent, id, "slow", nil) }()
	<-site.model.started
	site.transport.set(true)
	site.model.resume <- struct{}{} // the turn ends while no one listens
	remoteWait(t, "no one was told", func() bool {
		ui.mu.Lock()
		defer ui.mu.Unlock()
		return len(ui.notices) == 1 && strings.Contains(ui.notices[0], "home is lost")
	})
	if _, err := agent.Send(harness.WithInputID(t.Context(), "second"), id, []harness.Content{{Text: "hello"}}); !errors.Is(err, code.ErrTurnInProgress) {
		t.Fatalf("a second turn at the same time: %v", err)
	}
	site.transport.set(false)
	if turn := <-done; turn.err != nil || turn.text != "First second" || turn.resets != 0 {
		t.Fatalf("the turn was %+v", turn)
	}

	// A message that finds no connection waits for the next one.
	site.transport.set(true)
	go func() { done <- remoteSend(t.Context(), agent, id, "hello", nil) }()
	time.Sleep(300 * time.Millisecond)
	site.transport.set(false)
	if turn := <-done; turn.err != nil || turn.text != "Hello from Wingman" {
		t.Fatalf("the turn was %+v", turn)
	}
	if got := remoteHistory(agent, id); got != "user slow\nassistant First second\nuser hello\nassistant Hello from Wingman" {
		t.Fatalf("history:\n%s", got)
	}
}

func TestRemoteAgentKeepsASessionItJustUsed(t *testing.T) {
	site := newRemoteSite(t)
	agent, _, id := site.session(t)
	site.transport.delay.Store(int64(300 * time.Millisecond))
	go func() { _, _ = agent.Send(t.Context(), id, []harness.Content{{Text: "slow"}}) }()
	<-site.model.started
	agent.Detach()
	_ = agent.Close() // before the host's answer to the message is here
	site.model.resume <- struct{}{}
	again := site.agentOver(t, newCutTransport(), site.folder)
	if err := again.LoadSession(t.Context(), id); err != nil {
		t.Fatalf("the session is gone: %v", err)
	}
	remoteWait(t, "the turn does not end", func() bool { return remoteHistory(again, id) == "user slow\nassistant First second" })
}

func TestRemoteAgentAsksOnceTheSessionIsShown(t *testing.T) {
	site := newRemoteSite(t)
	first, firstUI, id := site.session(t)
	firstUI.confirm = func(ctx context.Context) (bool, error) { <-ctx.Done(); return false, ctx.Err() }
	done := make(chan remoteTurn, 1)
	go func() { done <- remoteSend(t.Context(), first, id, "command", nil) }()
	asked := func(ui *remoteUI) int {
		ui.mu.Lock()
		defer ui.mu.Unlock()
		return len(ui.asked)
	}
	remoteWait(t, "nobody was asked", func() bool { return asked(firstUI) == 1 })

	// Without a UI, a client does not decide about the turn of another.
	script := site.agent(t, site.folder)
	if err := script.LoadSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	queued := make(chan remoteTurn, 1)
	go func() { queued <- remoteSend(t.Context(), script, id, "hello", nil) }()

	second, secondUI := site.agent(t, site.folder), &remoteUI{}
	secondUI.confirm = func(context.Context) (bool, error) { return false, errors.New("another session is shown") }
	second.SetUI(secondUI)
	if err := second.LoadSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	remoteWait(t, "the second was not asked", func() bool { return asked(secondUI) >= 1 })
	secondUI.mu.Lock()
	secondUI.confirm = nil
	secondUI.mu.Unlock()
	second.Show(id)
	if turn := <-done; turn.err != nil || len(turn.results) != 1 || !strings.Contains(turn.results[0], "from-the-other-computer") {
		t.Fatalf("the turn was %+v", turn)
	}
	if turn := <-queued; turn.err != nil || turn.text != "Hello from Wingman" {
		t.Fatalf("the queued turn was %+v", turn)
	}
}

func TestRemoteAgentWaitsBehindAnotherTurnThroughALostConnection(t *testing.T) {
	site := newRemoteSite(t)
	first, _, id := site.session(t)
	done, waited := make(chan remoteTurn, 1), make(chan remoteTurn, 1)
	go func() { done <- remoteSend(t.Context(), first, id, "slow", nil) }()
	<-site.model.started
	transport := newCutTransport()
	second, ui := site.agentOver(t, transport, site.folder), &remoteUI{}
	second.SetUI(ui)
	if err := second.LoadSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	stream, err := second.Send(t.Context(), id, []harness.Content{{Text: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		var turn remoteTurn
		for message, err := range stream {
			turn.err = errors.Join(turn.err, err)
			for _, content := range message.Content {
				turn.text += content.Text
			}
		}
		waited <- turn
	}()
	notices := func(count int) func() bool {
		return func() bool { ui.mu.Lock(); defer ui.mu.Unlock(); return len(ui.notices) == count }
	}
	transport.set(true)
	remoteWait(t, "the connection holds", notices(1))
	transport.set(false)
	remoteWait(t, "the connection stays lost", notices(2))
	site.model.resume <- struct{}{}
	if turn := <-done; turn.err != nil {
		t.Fatal(turn.err)
	}
	if turn := <-waited; turn.err != nil || turn.text != "Hello from Wingman" {
		t.Fatalf("the turn was %+v", turn)
	}

	// A session deleted while the connection was lost does not open again.
	transport.set(true)
	remoteWait(t, "the connection holds", notices(3))
	if err := first.DeleteSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	transport.set(false)
	remoteWait(t, "the connection stays lost", notices(4))
	if err := second.LoadSession(t.Context(), id); err == nil {
		t.Fatal("opened a deleted session")
	}
	if _, err := second.Send(t.Context(), id, []harness.Content{{Text: "hello"}}); err == nil {
		t.Fatal("sent a message to a deleted session")
	}
}

func TestRemoteAgentThroughTheRelay(t *testing.T) {
	home, office := deviceTestPair(t)
	protocolTestGateway(t)
	root := canonicalPath(t.TempDir())
	folder, _ := hostTestProject(t, root, "a")
	host, _ := hostTestStart(t, root, "local-token")
	ctx, cancel := context.WithCancel(context.Background())
	online, served := make(chan struct{}, 1), make(chan error, 1)
	go func() {
		served <- home.Serve(ctx, host.DeviceHandler(), func(err error) {
			if err == nil {
				online <- struct{}{}
			}
		})
	}()
	t.Cleanup(func() { cancel(); <-served })
	select {
	case <-online:
	case <-time.After(10 * time.Second):
		t.Fatal("the home computer did not reach the relay")
	}
	devices, err := office.NewClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(devices.Close)
	agent, err := remote.New(t.Context(), remote.Config{Computer: "home", URL: device.URL(home.ID), Transport: devices.Transport(), Provider: "wingman", Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Close() })
	id, err := agent.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if turn := remoteSend(t.Context(), agent, id, "hello", nil); turn.err != nil || turn.text != "Hello from Wingman" {
		t.Fatalf("the turn was %+v", turn)
	}
}
