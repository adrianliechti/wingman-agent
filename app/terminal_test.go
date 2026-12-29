package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// The window process shows terminals itself. A window without a native
// surface shows them on the page's canvas.
func TestTerminalWindow(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	app := newTestApp(newTestHosts(t, hostsThatStay))
	if rec := serve(app, "GET", "/app/terminal/pane.js", ""); rec.Code != http.StatusOK {
		t.Fatalf("pane.js: %d", rec.Code)
	}
	window := httptest.NewServer(app)
	defer window.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, window.URL+"/app/terminal?window=none", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {window.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16 << 20)
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "size", "width": 400, "height": 300, "ratio": 2, "visible": true}); err != nil {
		t.Fatal(err)
	}
	for {
		kind, _, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			return
		}
	}
}
