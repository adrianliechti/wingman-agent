package server

import (
	"bytes"
	"context"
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
	var opens atomic.Int32
	var allowed atomic.Bool
	var tests atomic.Int32
	windows := make(chan *testComputerTarget, 2)
	s := &Server{Project: p, computerTargets: func() ([]ComputerTarget, error) {
		return []ComputerTarget{{Kind: "window", Label: "Test app", Access: func(bool) ComputerAccess {
			return ComputerAccess{Control: allowed.Load(), Screen: true}
		}, TestControl: func() error {
			tests.Add(1)
			return nil
		}, Open: func(context.Context) (computer.Surface, error) {
			opens.Add(1)
			w := &testComputerTarget{label: "Test app", closed: make(chan struct{})}
			windows <- w
			return w, nil
		}}, {Kind: "display", Label: "Display 1", Open: func(context.Context) (computer.Surface, error) { panic("a window selection must never open a display") }}}, nil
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
		var ready struct {
			Status  string
			Targets []ComputerTarget
		}
		if err := wsjson.Read(ctx, conn, &ready); err != nil || ready.Status != "ready" || len(ready.Targets) != 2 || ready.Targets[0].Label != "Test app" || ready.Targets[1].Kind != "display" {
			t.Fatalf("picker %+v: %v", ready, err)
		}
		return conn
	}
	start := func(conn *websocket.Conn, id int, status string) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "start", "kind": "window", "target": id}); err != nil {
			t.Fatal(err)
		}
		var msg computer.Update
		if err := wsjson.Read(ctx, conn, &msg); err != nil || msg.Status != status {
			t.Fatalf("start %+v, want %s: %v", msg, status, err)
		}
		if status == "shared" {
			if kind, preview, err := conn.Read(ctx); err != nil || kind != websocket.MessageBinary || len(preview) == 0 {
				t.Fatalf("preview: %v", err)
			}
		}
	}

	first := connect()
	if opens.Load() != 0 || len(ch.offerTools()) != 0 || !strings.Contains(ch.tabContext(), "no computer target is shared") {
		t.Fatal("opening the tab shared a computer")
	}
	start(first, 1, "blocked")
	if tests.Load() != 0 || opens.Load() != 0 || len(ch.offerTools()) != 0 {
		t.Fatal("missing input permission allowed a probe or capture")
	}
	allowed.Store(true)
	start(connect(), 2, "error")
	display := connect()
	if err := wsjson.Write(ctx, display, map[string]any{"type": "start", "kind": "display", "target": 2, "windowControl": true}); err != nil {
		t.Fatal(err)
	}
	var rejected computer.Update
	if err := wsjson.Read(ctx, display, &rejected); err != nil || rejected.Status != "error" {
		t.Fatalf("display accepted window control: %+v %v", rejected, err)
	}
	start(first, 1, "shared")
	window := <-windows
	if tests.Load() != 1 || !strings.Contains(ch.tabContext(), "one window") || strings.Contains(ch.tabContext(), window.label) {
		t.Fatalf("unexpected shared window state %q, probes=%d", ch.tabContext(), tests.Load())
	}
	start(connect(), 1, "error")
	tools := ch.offerTools()
	if opens.Load() != 1 || tests.Load() != 1 || len(tools) != 1 || tools[0].Name != "computer" || !tools[0].NativeComputer {
		t.Fatalf("opens=%d tools=%+v", opens.Load(), tools)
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
	second := connect()
	start(second, 1, "shared")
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

type testPickedWindow struct {
	*testComputerTarget
	allowed atomic.Bool
	prompts atomic.Int32
}

func (w *testPickedWindow) ControlAccess(prompt bool) ComputerAccess {
	if prompt {
		w.prompts.Add(1)
	}
	return ComputerAccess{App: "Notes", Screen: true, Control: w.allowed.Load()}
}

func TestComputerPickerAndInputPermissions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h := &Host{chats: make(map[string]*Chat)}
	p := &Project{host: h}
	ch := &Chat{project: p, session: &Session{}}
	h.chats[ch.chat.Resource] = ch
	controller := &sessionController{chat: ch, backend: &backendRuntime{Project: p, agent: &agent.Agent{}}}
	windows := make(chan *testPickedWindow, 1)
	var probes atomic.Int32
	s := &Server{Project: p, computerTargets: func() ([]ComputerTarget, error) {
		return []ComputerTarget{{Kind: "window", SystemPicker: true, TestControl: func() error {
			if probes.Add(1) == 1 {
				return errors.New("pointer moved")
			}
			return nil
		}, Open: func(context.Context) (computer.Surface, error) {
			w := &testPickedWindow{testComputerTarget: &testComputerTarget{label: "Notes — Draft", closed: make(chan struct{})}}
			windows <- w
			return w, nil
		}}}, nil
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
		case "selected", "shared", "done":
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
	send(computerMessage{Type: "start", Kind: "window", Target: 1})
	read("error")
	if len(windows) != 0 {
		t.Fatal("started without a native selection")
	}
	pick := func() (*testPickedWindow, computerMessage) {
		t.Helper()
		connect()
		msg := computerMessage{Type: "pick", Kind: "window", Target: 1}
		send(msg)
		u := read("selected")
		w := <-windows
		if u.PickID == "" || u.Target != w.label || u.Access == nil || u.Access.Control || u.Access.App != "Notes" ||
			!u.Access.Screen || len(ch.offerTools()) > 0 || w.prompts.Load() != 0 {
			t.Fatalf("invalid preview %+v", u)
		}
		msg.PickID = u.PickID
		return w, msg
	}
	previous, stale := pick()
	conn.CloseNow()
	select {
	case <-previous.closed:
	case <-ctx.Done():
		t.Fatal("preview leaked on disconnect")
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
				t.Fatal("preview retained chat")
			case <-time.After(time.Millisecond):
			}
		}
	}
	waitIdle()
	pick()
	stale.Type = "start"
	send(stale)
	read("error")
	waitIdle()

	window, msg := pick()
	if got := ch.tabContext(); !strings.Contains(got, "no computer target is shared") || strings.Contains(got, "Notes") {
		t.Fatalf("leaked private preview: %s", got)
	}
	msg.Type = "request"
	send(msg)
	if u := read("access"); u.Access.Control || u.PickID != msg.PickID || window.prompts.Load() != 1 {
		t.Fatal("permission request authorized input")
	}
	window.allowed.Store(true)
	msg.Type = "check"
	send(msg)
	if !read("access").Access.Control || len(ch.offerTools()) != 0 {
		t.Fatal("OS permission alone changed sharing")
	}
	msg.Type = "start"
	window.allowed.Store(false)
	send(msg)
	if u := read("blocked"); u.Access.Control || u.PickID != msg.PickID || probes.Load() != 0 || len(ch.offerTools()) != 0 {
		t.Fatal("stale grant enabled a probe or shared the preview")
	}
	window.allowed.Store(true)
	send(msg)
	if u := read("blocked"); u.Access.Control || u.Access.Issue != "pointer moved" || u.PickID != msg.PickID || len(ch.offerTools()) != 0 {
		t.Fatal("failed pointer test lost the selection or started sharing")
	}
	send(msg)
	read("shared")
	control := ch.offerTools()[0]
	if _, err := control.Execute(ctx, map[string]any{"actions": []any{map[string]any{"type": "screenshot"}}}); err != nil {
		t.Fatal(err)
	}
	read("running")
	read("done")
	window.allowed.Store(false)
	result := make(chan error, 1)
	go func() {
		_, err := control.Execute(ctx, map[string]any{"actions": []any{map[string]any{"type": "click", "button": "left", "x": 1, "y": 2}, map[string]any{"type": "type", "text": "abc"}}})
		result <- err
	}()
	review := read("review")
	if review.Access == nil || review.Access.Control || window.prompts.Load() != 1 {
		t.Fatal("permission check did not reflect revocation")
	}
	send(computerMessage{Type: "review", ReviewID: review.ReviewID, Action: "once"})
	send(computerMessage{Type: "check", ReviewID: review.ReviewID})
	if read("review").Access.Control || window.inputs.Load() != 0 {
		t.Fatal("client bypassed OS permission")
	}
	window.allowed.Store(true)
	send(computerMessage{Type: "check", ReviewID: review.ReviewID})
	read("running")
	read("running")
	read("done")
	if err := <-result; err != nil || window.inputs.Load() != 2 || probes.Load() != 2 {
		t.Fatalf("click and type: %v", err)
	}

	window.allowed.Store(false)
	go func() {
		_, err := control.Execute(ctx, map[string]any{"actions": []any{map[string]any{"type": "type", "text": "cancelled"}}})
		result <- err
	}()
	read("review")
	conn.CloseNow()
	if err := <-result; err == nil || window.inputs.Load() != 2 {
		t.Fatal("disconnect allowed pending input")
	}
	waitIdle()
	if got := ch.tabContext(); got != "" {
		t.Fatalf("closed tab still in context: %s", got)
	}
}
