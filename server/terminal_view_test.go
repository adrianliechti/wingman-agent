package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/terminal/pane"
	"github.com/adrianliechti/terminal/vt"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestTerminalView(t *testing.T) {
	views := httptest.NewServer(TerminalViews(TerminalWindow{}))
	defer views.Close()

	res, err := http.Get(views.URL + "/api/terminal/pane.js")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Type"), "javascript") {
		t.Fatalf("pane.js: %s %s", res.Status, res.Header.Get("Content-Type"))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, res, err := websocket.Dial(ctx, views.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://example.com"}}}); err == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("another site's page has a terminal: %v %v", res, err)
	}
	conn, _, err := websocket.Dial(ctx, views.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {views.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16 << 20)

	send := func(message map[string]any) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, message); err != nil {
			t.Fatal(err)
		}
	}
	// until reads what the view tells until fn has seen enough. It also gets
	// frames, as there is no window to draw on.
	frames := 0
	until := func(what string, fn func(event map[string]any) bool) {
		t.Helper()
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			if kind == websocket.MessageBinary {
				frames++
				send(map[string]any{"type": "drawn"})
				continue
			}
			event := map[string]any{}
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatal(err)
			}
			if fn(event) {
				return
			}
		}
	}

	send(map[string]any{"type": "configure", "name": "light"})
	send(map[string]any{"type": "mirror"})
	send(map[string]any{"type": "size", "width": 800, "height": 500, "ratio": 1, "visible": true, "focused": true})
	until("size and color of the light theme", func(e map[string]any) bool {
		return e["type"] == "state" && e["cols"].(float64) > 80 && e["color"] == "#ffffff"
	})
	send(map[string]any{"type": "output", "text": "restored\r\n\x1b[c", "replay": true})
	until("restored output", func(e map[string]any) bool {
		if e["type"] == "input" {
			t.Errorf("restored output was answered: %v", e)
		}
		return e["type"] == "screen" && strings.Contains(e["text"].(string), "restored")
	})
	send(map[string]any{"type": "output", "text": "\x1b[c"})
	until("the answer to new output", func(e map[string]any) bool {
		return e["type"] == "input" && strings.HasPrefix(e["text"].(string), "\x1b[?")
	})
	send(map[string]any{"type": "text", "text": "ls é"})
	until("typed text", func(e map[string]any) bool { return e["type"] == "input" && e["text"] == "ls é" })
	if frames == 0 {
		t.Error("nothing was drawn")
	}
}

func TestTerminalViewPreferences(t *testing.T) {
	desktop := TerminalWindow{Surface: func(string) (pane.Surface, error) { return nil, nil }}
	config := desktop.config("light?blink=0&copy=1")
	if config.Theme.Background != terminalLight.Background || config.Blink || !config.CopyOnSelect {
		t.Fatal("terminal options did not reach the renderer")
	}
	// Windows opened before an update can still send their old preferences.
	config = desktop.config("dark?cursor=underline&lines=1000")
	if config.Cursor != vt.CursorBlock || config.Scrollback != 10_000 || !config.Blink || config.CopyOnSelect {
		t.Fatal("legacy settings changed the desktop defaults")
	}
	config = TerminalWindow{}.config("dark")
	if config.Cursor != vt.CursorBar || config.Scrollback != 10_000 || !config.Blink || config.CopyOnSelect || config.Theme.Background != terminalDark.Background {
		t.Fatal("unexpected web terminal defaults")
	}
}
