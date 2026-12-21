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
	var opens atomic.Int32
	windows := make(chan *testComputerTarget, 2)
	s := &Server{Project: p, computerTargets: func() ([]ComputerTarget, error) {
		return []ComputerTarget{{Kind: "window", Label: "Test app", Open: func(context.Context) (computer.Surface, error) {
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
	if opens.Load() != 0 || len(ch.offerTools()) != 0 {
		t.Fatal("opening the tab shared a computer")
	}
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
	start(connect(), 1, "error")
	tools := ch.offerTools()
	if opens.Load() != 1 || len(tools) != 1 || tools[0].Name != "computer" || !tools[0].NativeComputer {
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
	decide := func(review computer.Update, action string) {
		t.Helper()
		if err := wsjson.Write(ctx, first, map[string]any{"type": "review", "reviewId": review.ReviewID, "action": action}); err != nil {
			t.Fatal(err)
		}
	}
	result := input()
	review := read(first, "review")
	if review.ReviewID == "" || review.Recipient != "Test app" || len(review.Markers) != 1 || window.inputs.Load() != 0 {
		t.Fatalf("missing review %+v", review)
	}
	decide(review, "once")
	read(first, "running")
	read(first, "done")
	if err := <-result; err != nil || window.inputs.Load() != 1 {
		t.Fatalf("one-time approval: %v", err)
	}
	result = input()
	next := read(first, "review")
	if next.ReviewID == review.ReviewID {
		t.Fatal("reused review ID")
	}
	decide(review, "once") // stale answer cannot approve the next batch
	decide(next, "window")
	if !read(first, "control").WindowControl {
		t.Fatal("window grant missing")
	}
	read(first, "running")
	read(first, "done")
	if err := <-result; err != nil || window.inputs.Load() != 2 {
		t.Fatalf("window approval: %v", err)
	}
	result = input()
	read(first, "running")
	read(first, "done")
	if err := <-result; err != nil || window.inputs.Load() != 3 {
		t.Fatalf("window approval did not persist: %v", err)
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
	result = input()
	read(second, "review")
	h.mu.Lock()
	ch.closeLiveTools()
	h.mu.Unlock()
	if err := <-result; err == nil {
		t.Fatal("closing the chat approved a pending input")
	}
	select {
	case <-(<-windows).closed:
	case <-ctx.Done():
		t.Fatal("chat teardown didn't close the surface")
	}
}
