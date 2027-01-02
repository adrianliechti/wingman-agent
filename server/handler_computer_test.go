package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type testComputerTarget struct {
	label  string
	closed chan struct{}
	inputs atomic.Int32
}

func (w *testComputerTarget) View() (computer.View, error) {
	return computer.View{Target: w.label, Size: image.Pt(100, 80)}, nil
}
func (w *testComputerTarget) Screenshot(context.Context) ([]byte, error) {
	var b bytes.Buffer
	frame := image.NewRGBA(image.Rect(0, 0, 100, 80))
	frame.SetRGBA(0, 0, color.RGBA{R: uint8(w.inputs.Load()), A: 255})
	err := png.Encode(&b, frame)
	return b.Bytes(), err
}
func (w *testComputerTarget) Input(context.Context, computer.View, computer.Action) error {
	w.inputs.Add(1)
	return nil
}
func (w *testComputerTarget) Close() { close(w.closed) }

func TestComputerSharingLifetime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	h := &Host{chats: make(map[string]*Chat)}
	p := &Project{host: h}
	ch := &Chat{project: p, session: &Session{}}
	h.chats[ch.chat.Resource] = ch
	controller := &sessionController{chat: ch, backend: &backendRuntime{Project: p, agent: &agent.Agent{}}}
	var picks atomic.Int32
	var allowed atomic.Bool
	windows := make(chan *testPicked, 2)
	s := &Server{Project: p, computerPicker: func(context.Context) (DesktopSurface, error) {
		picks.Add(1)
		w := newTestPicked("Test app")
		w.allowed.Store(allowed.Load())
		windows <- w
		return w, nil
	}}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleComputer(controller, w, r)
	}))
	defer web.Close()
	endpoint := "ws" + strings.TrimPrefix(web.URL, "http")
	if conn, res, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://other.test"}}}); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		if conn != nil {
			conn.CloseNow()
		}
		t.Fatal("accepted foreign origin")
	}
	connect := func() *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.Dial(ctx, endpoint, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.CloseNow() })
		var ready computer.Update
		if err := wsjson.Read(ctx, conn, &ready); err != nil || ready.Status != "ready" {
			t.Fatalf("ready %+v: %v", ready, err)
		}
		return conn
	}
	send := func(conn *websocket.Conn, msg map[string]any, status string) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, msg); err != nil {
			t.Fatal(err)
		}
		var u computer.Update
		if err := wsjson.Read(ctx, conn, &u); err != nil || u.Status != status {
			t.Fatalf("%v: got %+v, want %s: %v", msg, u, status, err)
		}
		if status == "shared" {
			if kind, preview, err := conn.Read(ctx); err != nil || kind != websocket.MessageBinary || len(preview) == 0 {
				t.Fatalf("preview: %v", err)
			}
		}
	}
	pick := map[string]any{"type": "pick"}

	first := connect()
	if picks.Load() != 0 || len(ch.offerTools()) != 0 || !strings.Contains(ch.tabContext(), "no computer target is shared") {
		t.Fatal("opening the tab shared a computer")
	}
	send(first, pick, "blocked")
	window := <-windows
	if len(ch.offerTools()) != 0 {
		t.Fatal("missing input permission shared the window")
	}
	allowed.Store(true)
	window.allowed.Store(true)
	send(first, map[string]any{"type": "check"}, "shared")
	if !strings.Contains(ch.tabContext(), "one window") || strings.Contains(ch.tabContext(), window.label) {
		t.Fatalf("unexpected shared window state %q", ch.tabContext())
	}
	send(connect(), pick, "error")
	tools := ch.offerTools()
	if picks.Load() != 1 || len(tools) != 1 || tools[0].Name != "computer" || !tools[0].NativeComputer {
		t.Fatalf("picks=%d tools=%+v", picks.Load(), tools)
	}
	capture := map[string]any{"actions": []any{map[string]any{"type": "screenshot"}}}
	if _, err := tools[0].Execute(ctx, capture); err != nil {
		t.Fatal(err)
	}
	var done computer.Update
	if err := wsjson.Read(ctx, first, &done); err != nil || done.Status != "running" {
		t.Fatalf("activity %v: %v", done, err)
	}
	if err := wsjson.Read(ctx, first, &done); err != nil || done.Status != "done" {
		t.Fatalf("activity %v: %v", done, err)
	}
	if kind, frame, err := first.Read(ctx); err != nil || kind != websocket.MessageBinary || len(frame) == 0 {
		t.Fatalf("frame: %v", err)
	}

	click := map[string]any{"actions": []any{map[string]any{"type": "click", "x": 4, "y": 5, "button": "left"}}}
	input := func() <-chan error {
		result := make(chan error, 1)
		go func() { _, err := tools[0].Execute(ctx, click); result <- err }()
		return result
	}
	read := func(conn *websocket.Conn, status string) computer.Update {
		t.Helper()
		var msg computer.Update
		if err := wsjson.Read(ctx, conn, &msg); err != nil || msg.Status != status {
			t.Fatalf("got %+v, expected %s: %v", msg, status, err)
		}
		if status == "done" {
			if kind, _, err := conn.Read(ctx); err != nil || kind != websocket.MessageBinary {
				t.Fatalf("screenshot: %v", err)
			}
		}
		return msg
	}
	for i := int32(1); i <= 2; i++ {
		result := input()
		read(first, "running")
		read(first, "done")
		if err := <-result; err != nil || window.inputs.Load() != i {
			t.Fatalf("shared input: %v", err)
		}
	}
	first.CloseNow()
	select {
	case <-window.closed:
	case <-ctx.Done():
		t.Fatal("disconnect didn't release the surface")
	}
	for len(ch.offerTools()) != 0 {
		if ctx.Err() != nil {
			t.Fatal("disconnected tool still offered")
		}
		time.Sleep(time.Millisecond)
	}
	// The pick itself starts sharing once macOS allows input.
	second := connect()
	send(second, pick, "shared")
	if _, err := tools[0].Execute(ctx, capture); err == nil {
		t.Fatal("old grant reached a replacement window")
	}
	tools = ch.offerTools()
	if _, err := tools[0].Execute(ctx, capture); err != nil {
		t.Fatal(err)
	}
	read(second, "running")
	read(second, "done")
	h.mu.Lock()
	ch.closeLiveTools()
	h.mu.Unlock()
	if err := <-input(); err == nil {
		t.Fatal("closed chat still accepted input")
	}
	select {
	case <-(<-windows).closed:
	case <-ctx.Done():
		t.Fatal("chat teardown didn't close the surface")
	}
}

// testPicked is a target chosen in the native picker. The test controls
// its macOS input grant.
type testPicked struct {
	*testComputerTarget
	kind    string
	allowed atomic.Bool
	prompts atomic.Int32
}

func newTestPicked(label string) *testPicked {
	return &testPicked{testComputerTarget: &testComputerTarget{label: label, closed: make(chan struct{})}}
}

func (w *testPicked) Kind() string {
	if w.kind == "" {
		return "window"
	}
	return w.kind
}

func (w *testPicked) ControlAccess(prompt bool) ComputerAccess {
	if prompt {
		w.prompts.Add(1)
	}
	return ComputerAccess{App: "Notes", Control: w.allowed.Load()}
}

func TestComputerSharesOnlyTheChosenSource(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	h := &Host{chats: make(map[string]*Chat)}
	p := &Project{host: h}
	ch := &Chat{project: p, session: &Session{}}
	h.chats[ch.chat.Resource] = ch
	controller := &sessionController{chat: ch, backend: &backendRuntime{Project: p, agent: &agent.Agent{}}}
	opened := make(chan string, 2)
	source := func(kind, title string) DesktopSource {
		return DesktopSource{Kind: kind, Title: title, Image: []byte("preview"), Open: func(context.Context) (DesktopSurface, error) {
			opened <- title
			w := newTestPicked(title)
			w.allowed.Store(true)
			return w, nil
		}}
	}
	var prompts, checks atomic.Int32
	s := &Server{Project: p, computerSources: func(_ context.Context, prompt bool) ([]DesktopSource, error) {
		if prompt {
			prompts.Add(1)
		}
		if checks.Add(1) < 3 {
			return nil, &ScreenAccessError{Panel: "Screen Recording"}
		}
		return []DesktopSource{source("display", "Display 1"), source("window", "Notes")}, nil
	}}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleComputer(controller, w, r)
	}))
	defer web.Close()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(web.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	read := func(status string) computerPrompt {
		t.Helper()
		var u computerPrompt
		if err := wsjson.Read(ctx, conn, &u); err != nil || u.Status != status {
			t.Fatalf("expected %s, got %+v %v", status, u, err)
		}
		return u
	}
	send := func(msg map[string]any) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, msg); err != nil {
			t.Fatal(err)
		}
	}
	read("ready")
	send(map[string]any{"type": "pick"})
	if u := read("blocked"); u.Access == nil || !u.Access.Screen || u.Access.Panel != "Screen Recording" {
		t.Fatalf("unexpected access %+v", u.Access)
	}
	send(map[string]any{"type": "choose", "source": 0}) // nothing is offered yet
	send(map[string]any{"type": "check"})
	read("blocked")
	send(map[string]any{"type": "check"})
	if u := read("choose"); prompts.Load() != 1 || len(u.Sources) != 2 || u.Sources[1].Title != "Notes" || string(u.Sources[1].Image) != "preview" {
		t.Fatalf("unexpected choices %+v", u.Sources)
	}
	// None of these names an entry of the list.
	for _, msg := range []map[string]any{{"type": "choose"}, {"type": "choose", "source": 2}, {"type": "choose", "source": -1}, {"type": "check", "source": 0}} {
		send(msg)
	}
	send(map[string]any{"type": "choose", "source": 1})
	read("shared")
	if title := <-opened; title != "Notes" || len(opened) != 0 || len(ch.offerTools()) != 1 {
		t.Fatalf("shared %q", title)
	}
}

func TestComputerSystemPickerNeedsNoScreenAccess(t *testing.T) {
	picked := newTestPicked("Notes")
	s := &Server{
		computerPicker: func(context.Context) (DesktopSurface, error) { return picked, nil },
		computerSources: func(context.Context, bool) ([]DesktopSource, error) {
			return nil, &ScreenAccessError{Panel: "Screen Recording"}
		},
	}
	messages := make(chan computerMessage, 1)
	messages <- computerMessage{Type: "system"}
	got, err := s.pickComputer(t.Context(), messages, func(computerPrompt) {})
	if err != nil || got != DesktopSurface(picked) {
		t.Fatalf("%v: %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.pickComputer(ctx, messages, func(computerPrompt) {}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestComputerPickerAndInputPermissions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h := &Host{chats: make(map[string]*Chat)}
	p := &Project{host: h}
	ch := &Chat{project: p, session: &Session{}}
	h.chats[ch.chat.Resource] = ch
	controller := &sessionController{chat: ch, backend: &backendRuntime{Project: p, agent: &agent.Agent{}}}
	windows := make(chan *testPicked, 1)
	s := &Server{Project: p, computerPicker: func(context.Context) (DesktopSurface, error) {
		w := newTestPicked("Notes — Draft")
		windows <- w
		return w, nil
	}}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleComputer(controller, w, r)
	}))
	defer web.Close()

	var conn *websocket.Conn
	send := func(msg computerMessage) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, msg); err != nil {
			t.Fatal(err)
		}
	}
	read := func(status string) computerPrompt {
		t.Helper()
		var u computerPrompt
		if err := wsjson.Read(ctx, conn, &u); err != nil || u.Status != status {
			t.Fatalf("expected %s, got %+v %v", status, u, err)
		}
		switch status {
		case "shared", "done":
			if kind, data, err := conn.Read(ctx); err != nil || kind != websocket.MessageBinary || len(data) == 0 {
				t.Fatalf("%s frame: %v", status, err)
			}
		}
		return u
	}
	connect := func() {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(web.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		conn = ws
		t.Cleanup(func() { ws.CloseNow() })
		read("ready")
	}
	connect()
	send(computerMessage{Type: "start"})
	read("error")
	if len(windows) != 0 {
		t.Fatal("started without a native selection")
	}
	pick := func() *testPicked {
		t.Helper()
		connect()
		send(computerMessage{Type: "pick"})
		u := read("blocked")
		w := <-windows
		// Only the first check after the pick may show the macOS prompt.
		if u.Target != w.label || u.Access == nil || u.Access.Control || u.Access.App != "Notes" ||
			len(ch.offerTools()) > 0 || w.prompts.Load() != 1 {
			t.Fatalf("invalid selection %+v", u)
		}
		return w
	}
	previous := pick()
	conn.CloseNow()
	select {
	case <-previous.closed:
	case <-ctx.Done():
		t.Fatal("selection leaked on disconnect")
	}
	// Wait for the previous handler to release the chat.
	waitIdle := func() {
		t.Helper()
		for {
			h.mu.Lock()
			idle := ch.computer == nil
			h.mu.Unlock()
			if idle {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("selection retained chat")
			case <-time.After(time.Millisecond):
			}
		}
	}
	waitIdle()

	window := pick()
	if got := ch.tabContext(); !strings.Contains(got, "no computer target is shared") || strings.Contains(got, "Notes") {
		t.Fatalf("leaked private selection: %s", got)
	}
	send(computerMessage{Type: "check"})
	if u := read("blocked"); u.Access.Control || window.prompts.Load() != 1 || len(ch.offerTools()) != 0 {
		t.Fatal("a check without a grant shared the window or prompted again")
	}
	window.allowed.Store(true)
	send(computerMessage{Type: "check"})
	if u := read("shared"); u.Kind != "window" || u.Target != window.label {
		t.Fatalf("shared %+v", u)
	}
	control := ch.offerTools()[0]
	if _, err := control.Execute(ctx, map[string]any{"actions": []any{map[string]any{"type": "screenshot"}}}); err != nil {
		t.Fatal(err)
	}
	read("running")
	read("done")
	// The pick approved input. A revoked grant is the surface's input error.
	result := make(chan error, 1)
	go func() {
		_, err := control.Execute(ctx, map[string]any{"actions": []any{map[string]any{"type": "click", "button": "left", "x": 1, "y": 2}, map[string]any{"type": "type", "text": "abc"}}})
		result <- err
	}()
	read("running")
	read("running")
	read("done")
	if err := <-result; err != nil || window.inputs.Load() != 2 {
		t.Fatalf("click and type: %v", err)
	}
	conn.CloseNow()
	waitIdle()
	if got := ch.tabContext(); got != "" {
		t.Fatalf("closed tab still in context: %s", got)
	}
}

type computerHistoryAgent struct {
	code.Agent
	results []harness.ToolResult
}

func (a computerHistoryAgent) ComputerCalls(string) []harness.ToolResult { return a.results }

func TestComputerHistory(t *testing.T) {
	target := &testComputerTarget{label: "Notes", closed: make(chan struct{})}
	session := computer.New(t.Context(), target, nil)
	defer session.Close()
	control := session.Tool(computer.Options{Approve: func(context.Context, computer.Update) (bool, error) { return true, nil }})
	results := []harness.ToolResult{{ID: "other", Name: "computer"}}
	for _, call := range []struct{ id, actions string }{
		{"look", `[{"type":"screenshot"}]`},
		{"fill", `[{"type":"click","button":"left","x":50,"y":20},{"type":"type","text":"secret"}]`},
		{"bad", `[{"type":"click","button":"left","x":500,"y":20}]`},
	} {
		var actions []any
		if err := json.Unmarshal([]byte(call.actions), &actions); err != nil {
			t.Fatal(err)
		}
		ctx := hook.WithToolCall(t.Context(), tool.ToolCall{ID: call.id})
		result, _ := control.Execute(ctx, map[string]any{"actions": actions})
		results = append(results, harness.ToolResult{ID: call.id, Name: "computer", Content: result.Content, Metadata: result.Metadata})
	}
	c := &sessionController{backend: &backendRuntime{agent: computerHistoryAgent{results: results}}}
	get := func(id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.SetPathValue("callID", id)
		w := httptest.NewRecorder()
		handleComputerHistory(c, w, r)
		return w
	}
	list := get("")
	var calls []savedComputerCall
	if err := json.Unmarshal(list.Body.Bytes(), &calls); err != nil || len(calls) != 3 || strings.Contains(list.Body.String(), "secret") {
		t.Fatalf("history %s: %v", list.Body, err)
	}
	if fill := calls[1]; fill.ID != "fill" || !fill.Screenshot || fill.Target != "Notes" || len(fill.Steps) != 2 || fill.Steps[0].Points[0] != [2]float64{0.5, 0.25} || fill.Time.IsZero() {
		t.Fatalf("saved call %+v", fill)
	}
	if bad := calls[2]; bad.Screenshot || !strings.Contains(bad.Error, "inside the 100 × 80 screenshot") {
		t.Fatalf("failed call %+v", bad)
	}
	if shot := get("fill"); shot.Code != http.StatusOK || shot.Header().Get("Content-Type") != "image/png" || !bytes.Equal(shot.Body.Bytes(), results[2].Content[0].Image.Data) {
		t.Fatalf("screenshot %d %s", shot.Code, shot.Header())
	}
	for _, id := range []string{"bad", "other", "missing"} {
		if shot := get(id); shot.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", id, shot.Code)
		}
	}
	c.backend.agent = struct{ code.Agent }{}
	if empty := get(""); strings.TrimSpace(empty.Body.String()) != "[]" {
		t.Fatalf("agent without computer use: %s", empty.Body)
	}
}

func TestComputerTurnedOffIsRefused(t *testing.T) {
	t.Setenv("WINGMAN_COMPUTER", "off")
	s := &Server{computerPicker: func(context.Context) (DesktopSurface, error) { return nil, nil }}
	w := httptest.NewRecorder()
	s.handleComputer(nil, w, httptest.NewRequest(http.MethodGet, "/computer", nil))
	if w.Code != http.StatusForbidden || s.sharesComputer() {
		t.Fatalf("answered %d, offered %t", w.Code, s.sharesComputer())
	}
}

func TestComputerViewOnlyNeedsNoControlAccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	h := &Host{chats: make(map[string]*Chat)}
	p := &Project{host: h}
	ch := &Chat{project: p, session: &Session{}}
	h.chats[ch.chat.Resource] = ch
	workspace, err := code.NewWorkspace(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	a := agent.New(workspace, agent.Config{Options: agent.Options{ComputerViewOnly: true}}, nil)
	defer a.Close()
	controller := &sessionController{chat: ch, backend: &backendRuntime{Project: p, agent: a}}
	picked := newTestPicked("Notes") // macOS does not allow input
	s := &Server{Project: p, computerPicker: func(context.Context) (DesktopSurface, error) { return picked, nil }}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleComputer(controller, w, r)
	}))
	defer web.Close()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(web.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var msg computerPrompt
	if err := wsjson.Read(ctx, conn, &msg); err != nil || msg.Status != "ready" || !msg.ViewOnly {
		t.Fatalf("ready %+v: %v", msg, err)
	}
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "pick"}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Read(ctx, conn, &msg); err != nil || msg.Status != "shared" {
		t.Fatalf("shared %+v: %v", msg, err)
	}
	tools := ch.offerTools()
	if len(tools) != 1 || picked.prompts.Load() != 0 || !strings.Contains(ch.tabContext(), "cannot click or type") {
		t.Fatalf("%d tools, %d permission prompts, context %q", len(tools), picked.prompts.Load(), ch.tabContext())
	}
	click := map[string]any{"actions": []any{map[string]any{"type": "click", "x": 4, "y": 5, "button": "left"}}}
	if _, err := tools[0].Execute(ctx, click); err == nil || picked.inputs.Load() != 0 {
		t.Fatalf("view only accepted input: %v", err)
	}
}
