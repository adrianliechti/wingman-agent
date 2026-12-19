package server

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
