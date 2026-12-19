package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestBrowserControlsAndClose(t *testing.T) {
	var loads atomic.Int32
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loads.Add(1)
		fmt.Fprint(w, `<!doctype html><title>Form</title><input id="field" aria-label="Message">
			<button onclick="document.title = document.getElementById('field').value">Apply</button>
			<p><a href="/next">Continue here</a></p>`)
	}))
	defer page.Close()
	tab := New(t.Context())
	defer tab.Close()
	var reviews []string
	browser := tab.Tool(&tool.Elicitation{Review: func(ctx context.Context, req tool.Approval) (tool.Verdict, error) {
		reviews = append(reviews, req.Action["action"].(string))
		return tool.Verdict{Allowed: true}, nil
	}})
	call := func(in map[string]any) tool.Result {
		t.Helper()
		result, err := browser.Execute(t.Context(), in)
		if err != nil {
			t.Fatalf("%v: %v", in, err)
		}
		return result
	}
	if got := call(map[string]any{"action": "navigate", "url": page.URL}).Content.Text(); !strings.Contains(got, "[1] textbox") || !strings.Contains(got, "[2] button") {
		t.Fatalf("missing element ids: %s", got)
	}
	call(map[string]any{"action": "type", "id": 1, "text": "Updated"})
	if got := call(map[string]any{"action": "click", "id": 2}).Content.Text(); !strings.Contains(got, "[state] Updated") {
		t.Fatalf("form didn't update: %s", got)
	}
	if got := call(map[string]any{"action": "read", "offset": 1, "limit": 1}).Content.Text(); !strings.Contains(got, "1\t# Updated") || strings.Contains(got, "Continue here") {
		t.Fatalf("read missed the live page title or limit: %s", got)
	}
	excerpt := call(map[string]any{"action": "read", "find": "continue here"})
	if !strings.Contains(excerpt.Content.Text(), "[Continue here]("+page.URL+"/next)") || loads.Load() != 1 {
		t.Fatalf("live excerpt: %s, page loaded %d times", excerpt.Content.Text(), loads.Load())
	}
	for _, args := range []map[string]any{{"action": "read", "limit": 0}, {"action": "read", "url": page.URL + "/next"}} {
		if _, err := browser.Execute(t.Context(), args); err == nil {
			t.Errorf("accepted invalid read: %v", args)
		}
	}
	if image := call(map[string]any{"action": "screenshot"}).Content[0].Image; image == nil || !image.Valid() {
		t.Fatal("missing screenshot")
	}
	if got := strings.Join(reviews, ","); got != "navigate,type,click" {
		t.Fatalf("reviews: %s", got)
	}
	for _, action := range []string{"state", "read", "screenshot", "navigate", "type", "click", "press", "back", "scroll"} {
		readonly := browser.Effect(map[string]any{"action": action}) == tool.EffectReadOnly
		if readonly != (action == "state" || action == "read" || action == "screenshot") {
			t.Errorf("incorrect effect for %s", action)
		}
	}
	tab.Close()
	if _, err := browser.Execute(t.Context(), map[string]any{"action": "state"}); err == nil {
		t.Fatal("a pinned tool retained access after close")
	}
}

func TestBrowserRestrictsOrigins(t *testing.T) {
	var requests atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer other.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL, http.StatusFound)
			return
		}
		fmt.Fprintf(w, `<!doctype html><script src="%s"></script><p>Source</p>`, other.URL)
	}))
	defer source.Close()
	tab := New(t.Context())
	defer tab.Close()
	var approvals int
	browser := tab.Tool(&tool.Elicitation{Confirm: func(ctx context.Context, message string) (bool, error) {
		approvals++
		return strings.Contains(message, source.URL), nil
	}})
	visit := func(raw string) error {
		_, err := browser.Execute(t.Context(), map[string]any{"action": "navigate", "url": raw})
		return err
	}
	for _, url := range []string{"file:///tmp/page", "javascript:alert(1)", "data:text/html,hi", "http://user:pass@example.org"} {
		if err := visit(url); err == nil {
			t.Errorf("accepted %q", url)
		}
	}
	if err := visit(source.URL); err != nil {
		t.Fatal(err)
	}
	if err := visit(source.URL + "/redirect"); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("redirect: %v", err)
	}
	if err := visit(other.URL); err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("denial: %v", err)
	}
	if requests.Load() != 0 || approvals != 2 {
		t.Fatalf("requests=%d approvals=%d", requests.Load(), approvals)
	}
}

func TestCloseCancelsBrowserApproval(t *testing.T) {
	tab := New(t.Context())
	waiting := make(chan struct{})
	browser := tab.Tool(&tool.Elicitation{Confirm: func(ctx context.Context, _ string) (bool, error) {
		close(waiting)
		<-ctx.Done()
		return false, ctx.Err()
	}})
	done := make(chan error, 1)
	go func() {
		_, err := browser.Execute(t.Context(), map[string]any{"action": "navigate", "url": "https://example.org"})
		done <- err
	}()
	<-waiting
	go tab.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("approval survived tab close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tab close did not cancel approval")
	}
}

func TestBrowserSiteRedirect(t *testing.T) {
	tab := New(t.Context())
	defer tab.Close()
	for _, tc := range []struct {
		from, to, dest string
		want           bool
	}{
		{"https://example.org/", "https://www.example.org/news", "document", true},
		{"https://www.example.co.uk/", "https://example.co.uk/", "document", true},
		{"http://example.org/", "https://example.org/", "document", true},
		{"https://example.org/", "https://www.example.org/", "script", false},
		{"https://example.org/", "https://www.example.org/", "iframe", false},
		{"https://example.org/", "https://other.example.org/", "document", false},
		{"https://example.org/", "https://www.example.org.evil.net/", "document", false},
		{"https://example.org/", "http://www.example.org/", "document", false},
		{"https://example.org/", "https://www.example.org:8443/", "document", false},
		{"https://example.org:8443/", "https://www.example.org/", "document", false},
		{"https://github.io/", "https://www.github.io/", "document", false},
	} {
		first, _ := http.NewRequest("GET", tc.from, nil)
		next, _ := http.NewRequest("GET", tc.to, nil)
		next.Header.Set("Sec-Fetch-Dest", tc.dest)
		next.Header.Set("Sec-Fetch-Site", "none")
		key, _ := origin(first.URL)
		tab.allow(key)
		if tab.siteRedirect(next) {
			t.Fatal("allowed a direct request")
		}
		next.Response = &http.Response{Request: first}
		if tab.siteRedirect(next) != tc.want {
			t.Errorf("redirect from %s to %s (%s), want %t", tc.from, tc.to, tc.dest, tc.want)
		}
		next.Header.Set("Sec-Fetch-Site", "same-origin")
		if tab.siteRedirect(next) {
			t.Error("allowed a script-initiated navigation")
		}
	}
}
