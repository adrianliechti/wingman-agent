package server

import (
	"errors"
	"fmt"
	"image"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	web "github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
)

func TestBrowserRetriesFailedAddress(t *testing.T) {
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<!doctype html><title>First</title>")
	}))
	defer first.Close()
	// Reserve the address and release it until the retry.
	address, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := address.Addr().String()
	address.Close()
	target := "http://" + host + "/article"

	ctx := t.Context()
	v := browserView{tab: web.New(ctx), width: 600, height: 400}
	defer v.tab.Close()
	defer v.detach()
	send := func(action, url string) {
		t.Helper()
		if err := v.input(ctx, browserInput{Type: action, URL: url, Width: 600, Height: 400}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(want string, failed bool) browserLocation {
		t.Helper()
		var loc browserLocation
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			loc, _, err = v.render(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if loc.Title == want && failed == (loc.Error != "") {
				return loc
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("waiting for %q, failed=%v: %+v", want, failed, loc)
		return loc
	}
	send("resize", "")
	send("navigate", first.URL)
	wait("First", false)
	send("navigate", target)
	if got := wait("First", true); got.FailedURL != target || !strings.Contains(got.Error, "refused") {
		t.Fatalf("failed navigation: %+v", got)
	}
	recovered := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/article" {
			t.Errorf("retried %q", r.URL.Path)
		}
		fmt.Fprint(w, "<!doctype html><title>Article</title>")
	}))
	recovered.Listener.Close()
	recovered.Listener, err = net.Listen("tcp4", host)
	if err != nil {
		t.Fatal(err)
	}
	recovered.Start()
	defer recovered.Close()
	send("reload", "")
	if got := wait("Article", false); got.URL != target || got.FailedURL != "" {
		t.Fatalf("after retry: %+v", got)
	}
}

type testBrowserSurface struct {
	frame        browser.CompositorFrame
	fail, closed bool
}

func (*testBrowserSurface) SetBounds(image.Rectangle, float64) {}
func (s *testBrowserSurface) Present(f browser.CompositorFrame) error {
	if s.fail {
		return errors.New("surface lost")
	}
	s.frame = f
	return nil
}
func (s *testBrowserSurface) Close() { s.closed = true }

func TestBrowserSurfaceFallback(t *testing.T) {
	ctx := t.Context()
	surface := new(testBrowserSurface)
	v := browserView{tab: web.New(ctx), window: BrowserWindow{Surface: surface}}
	defer v.tab.Close()
	defer v.detach()
	size := browserInput{Type: "resize", Width: 400, Height: 300, Top: 45, Left: 100, Ratio: 1.5}
	if size.bounds() != image.Rect(150, 68, 750, 518) {
		t.Fatalf("bounds %v", size.bounds())
	}
	if err := v.input(ctx, size); err != nil {
		t.Fatal(err)
	}
	if err := v.tab.Use(ctx, func(a *agent.Session) error {
		return a.Active().Page.Navigate(ctx, "data:text/html,<title>Surface</title><p>Example</p>")
	}); err != nil {
		t.Fatal(err)
	}
	check := func(native bool) {
		t.Helper()
		loc, frame, err := v.render(ctx)
		if err != nil || loc.Title != "Surface" || loc.Native != native || frame.Changed() == native {
			t.Fatalf("native=%t: %+v, frame changed=%t, %v", native, loc, frame.Changed(), err)
		}
	}
	check(true)
	if surface.frame.Scale != 1.5 || len(surface.frame.Tiles) == 0 {
		t.Fatal("no native tiles")
	}
	size.Covered = true
	if !size.bounds().Empty() {
		t.Fatal("surface over a dialog")
	}
	if err := v.input(ctx, size); err != nil {
		t.Fatal(err)
	}
	check(false)
	size.Covered = false
	if err := v.input(ctx, size); err != nil {
		t.Fatal(err)
	}
	check(true)
	surface.fail = true
	check(false)
	if !surface.closed {
		t.Fatal("failed surface still open")
	}
}

func TestBrowserTurnedOffIsRefused(t *testing.T) {
	t.Setenv("WINGMAN_BROWSER", "off")
	w := httptest.NewRecorder()
	handleBrowser(nil, w, httptest.NewRequest(http.MethodGet, "/browser", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("answered %d", w.Code)
	}
}
