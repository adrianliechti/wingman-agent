package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	web "github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestBrowserDesktopControl(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	controls := make(chan *browserControl, 1)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		c := newBrowserControl(ctx, conn)
		controls <- c
		c.serve(true)
	}))
	defer host.Close()
	conn, _, err := websocket.Dial(ctx, host.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var shared bool
	if err := wsjson.Read(ctx, conn, &shared); err != nil || !shared {
		t.Fatalf("handshake: %v, %v", shared, err)
	}
	control := <-controls
	tab := web.New(ctx)
	defer tab.Close()
	go serveBrowserCalls(ctx, conn, tab)

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<!doctype html><title>Window tab</title><p>Shared text</p>")
	}))
	defer page.Close()
	args := map[string]any{"action": "navigate", "url": page.URL}
	// A canceled approval releases the window's tab for the next action.
	waiting := make(chan struct{})
	blocked := control.Tool(&tool.Elicitation{Review: func(ctx context.Context, a tool.Approval) (tool.Verdict, error) {
		close(waiting)
		<-ctx.Done()
		return tool.Verdict{}, ctx.Err()
	}})
	callCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := blocked.Execute(callCtx, args); done <- err }()
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel review: %v", err)
	}

	reviews := 0
	active := control.Tool(&tool.Elicitation{Review: func(ctx context.Context, a tool.Approval) (tool.Verdict, error) {
		reviews++
		if a.Action["url"] != page.URL {
			t.Errorf("wrong review: %v", a)
		}
		return tool.Verdict{Allowed: reviews > 1}, nil
	}})
	if _, err := active.Execute(ctx, args); err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("decline: %v", err)
	}
	if _, err := active.Execute(ctx, args); err != nil {
		t.Fatal(err)
	}
	if reviews != 2 {
		t.Fatalf("%d approvals", reviews)
	}
	view := browserView{tab: tab, width: 480, height: 320}
	defer view.detach()
	loc, _, err := view.render(ctx)
	if err != nil || loc.Title != "Window tab" {
		t.Fatalf("agent navigation not visible in window: %+v, %v", loc, err)
	}
	result, err := active.Execute(ctx, map[string]any{"action": "screenshot"})
	if err != nil || len(result.Content) != 1 || result.Content[0].Image == nil {
		t.Fatalf("screenshot failed: %v", err)
	}
	conn.CloseNow()
	select {
	case <-control.ctx.Done():
	case <-ctx.Done():
		t.Fatal("closing window did not end browser control")
	}
	if _, err := active.Execute(ctx, args); err == nil {
		t.Fatal("tool still worked after disconnect")
	}
}
