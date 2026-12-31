package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestBrowserWindow(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	testGateway(t)
	app := newTestApp(newTestHosts(t, hostsThatStay))
	dir := t.TempDir()
	openFolder(t, app, dir)
	var workspace struct {
		InstanceID string `json:"instanceId"`
	}
	rec := serve(app, "GET", "/api/workspace", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &workspace); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ahp := dialAHP(t, app)
	request := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"createSession","params":{"channel":"ahp-session:/browser","provider":"wingman","workingDirectories":[%q]}}`, fileuri.FromPath(dir))
	if err := ahp.Write(ctx, websocket.MessageText, []byte(request)); err != nil {
		t.Fatal(err)
	}
	for {
		var reply struct {
			ID    int
			Error json.RawMessage
		}
		if err := wsjson.Read(ctx, ahp, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.ID == 2 {
			if reply.Error != nil {
				t.Fatalf("create session: %s", reply.Error)
			}
			break
		}
	}

	window := httptest.NewServer(app)
	defer window.Close()
	chat := url.PathEscape("ahp-chat:/browser")
	if rec := serve(app, "GET", "/__wingman/api/v2/chats/"+chat+"/browser", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("control route exposed by window: %d", rec.Code)
	}
	addr := window.URL + "/app/browser/" + chat + "?surface=1&instance=" + workspace.InstanceID
	conn, _, err := websocket.Dial(ctx, addr, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {window.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(2 << 20)
	var loc struct {
		Shared, Native bool
		Title          string
	}
	if err := wsjson.Read(ctx, conn, &loc); err != nil || !loc.Shared {
		t.Fatalf("window not shared: %+v %v", loc, err)
	}

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<!doctype html><title>Desktop</title>Window")
	}))
	defer page.Close()
	if err := wsjson.Write(ctx, conn, map[string]string{"type": "navigate", "url": page.URL}); err != nil {
		t.Fatal(err)
	}
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			if loc.Title != "Desktop" || loc.Native || len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
				t.Fatalf("window without a surface: %+v", loc)
			}
			break
		}
		if err := json.Unmarshal(data, &loc); err != nil {
			t.Fatal(err)
		}
	}
}

type recordedSurface struct {
	bounds image.Rectangle
	layers []shell.Layer
}

func (s *recordedSurface) Present(bounds image.Rectangle, layers []shell.Layer) error {
	s.bounds, s.layers = bounds, layers
	return nil
}
func (s *recordedSurface) Close() {}

func TestBrowserNativeLayers(t *testing.T) {
	s := new(recordedSurface)
	n := &nativePage{surface: s}
	n.SetBounds(image.Rect(12, 24, 612, 624), 1.5)
	p := image.NewRGBA(image.Rect(0, 0, 32, 32))
	f := browser.CompositorFrame{
		Reset: true, Scale: 2, TileSize: 512, LayersChanged: true,
		Layers:   []browser.CompositorLayer{{ID: 1}, {ID: 2, Kind: browser.FixedLayer}},
		Tiles:    []browser.TileUpdate{{TileRef: browser.TileRef{Layer: 1}, Size: p.Rect.Size(), Image: p}},
		Contents: []browser.LayerContent{{Layer: 2, Y: 10, Image: p}},
	}
	if err := n.Present(f); err != nil {
		t.Fatal(err)
	}
	if len(s.layers) != 2 || s.layers[0].Bounds != image.Rect(0, 0, 24, 24) || s.layers[1].Bounds.Min.Y != 15 {
		t.Fatalf("initial layers: %+v", s.layers)
	}
	id := s.layers[0].ID
	if err := n.Present(browser.CompositorFrame{ScrollY: 100, Scale: 2}); err != nil {
		t.Fatal(err)
	}
	if s.layers[0].ID != id || s.layers[0].Bounds.Min.Y != -150 || len(s.layers[0].Updates) != 0 || s.layers[1].Bounds.Min.Y != 15 {
		t.Fatalf("scroll: %+v", s.layers)
	}
	n.SetBounds(image.Rectangle{}, 0)
	if !s.bounds.Empty() {
		t.Fatal("hidden surface still visible")
	}
	n.Close()
}

func TestBrowserTabMute(t *testing.T) {
	start := time.Now()
	player := mediaPlayer{updated: start, state: browser.MediaPlayback{Time: 12, Rate: 1.5, Volume: 0.4}}
	if got := player.playback(start.Add(time.Second), true); !got.Muted || got.Time != 13.5 || got.Volume != .4 {
		t.Fatalf("muted: %+v", got)
	}
	if got := player.playback(start.Add(4*time.Second), false); got.Muted || got.Time != 18 || got.Volume != .4 {
		t.Fatalf("unmuted: %+v", got)
	}
	player.state.Muted = true
	player.state.Rate = 0
	if got := player.playback(start.Add(time.Minute), false); !got.Muted || got.Time != 12 {
		t.Fatalf("muted by page: %+v", got)
	}
}
