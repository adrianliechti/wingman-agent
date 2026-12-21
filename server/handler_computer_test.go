package server

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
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
	read("shared")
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
