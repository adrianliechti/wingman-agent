package browser

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/scout/agent"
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

func TestBrowserReviewsAgentOrigins(t *testing.T) {
	var requests atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, "<!doctype html><title>Other</title>")
	}))
	defer other.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL, http.StatusFound)
			return
		}
		fmt.Fprint(w, "<!doctype html><p>Source</p>")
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
	if err := visit(other.URL); err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("denial: %v", err)
	}
	if requests.Load() != 0 || approvals != 2 {
		t.Fatalf("requests=%d approvals=%d", requests.Load(), approvals)
	}
	if err := visit(source.URL + "/redirect"); err != nil || requests.Load() != 1 {
		t.Fatalf("redirect: requests=%d, %v", requests.Load(), err)
	}
	// Following a redirect does not let the agent choose that origin itself.
	if err := visit(other.URL); err == nil || approvals != 3 {
		t.Fatalf("after redirect: approvals=%d, %v", approvals, err)
	}
}

func TestBrowserLoadsOtherOrigins(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 80, 40))); err != nil {
		t.Fatal(err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/image.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(data.Bytes())
		case "/script.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `document.title += " script"`)
		}
	}))
	defer other.Close()
	// Another host name makes the requests cross-site.
	otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<!doctype html><title>Page</title>
<img src="%[1]s/image.png" onload="document.title += ' image=' + this.naturalWidth">
<img src="data:image/png," onerror="document.title += ' error'">
<script src="%[1]s/script.js"></script>`, otherURL)
	}))
	defer source.Close()
	tab := New(t.Context())
	defer tab.Close()
	if err := tab.Open(t.Context(), source.URL); err != nil {
		t.Fatal(err)
	}
	var title string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := tab.Use(t.Context(), func(a *agent.Session) error {
			title = a.Active().Page.Title()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(title, "image=80") && strings.Contains(title, "error") && strings.Contains(title, "script") {
			return
		}
	}
	t.Fatalf("title %q", title)
}

// Pages reach any host, so only CORS keeps them from reading other sites.
func TestBrowserEnforcesCORS(t *testing.T) {
	var writes atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			writes.Add(1)
		}
		if r.URL.Path == "/open" {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		fmt.Fprint(w, "secret")
	}))
	defer other.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<!doctype html><title>Page</title><iframe id="frame" src="%[1]s/frame"></iframe><script>
const read = async (path, init) => { try { return await (await fetch("%[1]s" + path, init)).text() || "empty" } catch { return "blocked" } }
onload = async () => {
	const results = [await read("/open"), await read("/closed"), await read("/closed", { mode: "no-cors" }), await read("/closed", { method: "PUT" }), frame.contentDocument]
	document.title = "Done " + results.join(" ")
}</script>`, strings.Replace(other.URL, "127.0.0.1", "localhost", 1))
	}))
	defer source.Close()
	tab := New(t.Context())
	defer tab.Close()
	if err := tab.Open(t.Context(), source.URL); err != nil {
		t.Fatal(err)
	}
	var title string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !strings.HasPrefix(title, "Done"); time.Sleep(10 * time.Millisecond) {
		if err := tab.Use(t.Context(), func(a *agent.Session) error {
			title = a.Active().Page.Title()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Joining an array turns the null document into an empty string.
	if strings.TrimSpace(title) != "Done secret blocked empty blocked" || writes.Load() != 0 {
		t.Fatalf("title %q, writes=%d", title, writes.Load())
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

func TestBrowserViewOnlyReadsWithoutActing(t *testing.T) {
	var loads atomic.Int32
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loads.Add(1)
		fmt.Fprint(w, `<!doctype html><title>Account</title><p>Balance 42</p><button onclick="document.title='Deleted'">Delete</button>`)
	}))
	defer page.Close()
	tab := New(t.Context())
	defer tab.Close()
	control := tab.Tool(&tool.Elicitation{Review: func(context.Context, tool.Approval) (tool.Verdict, error) {
		return tool.Verdict{Allowed: true}, nil
	}})
	if _, err := control.Execute(t.Context(), map[string]any{"action": "navigate", "url": page.URL}); err != nil {
		t.Fatal(err)
	}
	loaded := loads.Load()
	view := ViewOnly(control)
	for _, args := range []map[string]any{
		{"action": "navigate", "url": page.URL}, {"action": "click", "id": 1}, {"action": "type", "id": 1, "text": "x"},
		{"action": "select", "id": 1, "text": "x"}, {"action": "press", "text": "Enter"}, {"action": "back"}, {"action": "forward"}, {},
	} {
		if _, err := view.Execute(t.Context(), args); err == nil || !strings.Contains(err.Error(), "turned off") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, action := range []string{"state", "read", "scroll", "screenshot"} {
		if _, err := view.Execute(t.Context(), map[string]any{"action": action}); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if result, err := view.Execute(t.Context(), map[string]any{"action": "state"}); err != nil || !strings.Contains(result.Content.Text(), "Account") || loads.Load() != loaded {
		t.Fatalf("the page changed or loaded again: %v", err)
	}
	if properties := control.Parameters["properties"].(map[string]any); properties["url"] == nil {
		t.Fatal("view only changed the full tool")
	}
}
