package fetch

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

func TestFetchNavigatesWithScoutFromFirstRequest(t *testing.T) {
	var starts, pages, scripts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			starts.Add(1)
			if r.Method != "GET" || r.UserAgent() != browser.DefaultUserAgent || r.Header.Get("Upgrade-Insecure-Requests") != "1" {
				t.Errorf("expected Scout navigation, got %s %v", r.Method, r.Header)
			}
			if r.Header.Get("Cookie") != "" {
				t.Error("another navigation's cookies survived")
			}
			http.SetCookie(w, &http.Cookie{Name: "visit", Value: "started"})
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/page":
			pages.Add(1)
			if _, err := r.Cookie("visit"); err != nil {
				http.Error(w, "missing redirect cookie", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "page", Value: "ready"})
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<body><p id="message">initial</p><script src="/app.js"></script></body>`)
		case "/app.js":
			scripts.Add(1)
			if _, err := r.Cookie("page"); err != nil {
				http.Error(w, "missing document cookie", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `document.getElementById('message').textContent = 'loaded by Scout'`)
		default:
			t.Errorf("unexpected request to %s", r.URL)
		}
	}))
	defer server.Close()
	run := fetchTool(t)
	for range 2 {
		got, err := run(map[string]any{"url": server.URL})
		if err != nil || got != "loaded by Scout" {
			t.Fatalf("Scout navigation: %q, %v", got, err)
		}
	}
	if starts.Load() != 2 || pages.Load() != 2 || scripts.Load() != 2 {
		t.Fatalf("starts=%d pages=%d scripts=%d", starts.Load(), pages.Load(), scripts.Load())
	}
}

func TestFetchNeverRunsIncompleteHTML(t *testing.T) {
	var scripts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app.js" {
			scripts.Add(1)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/forbidden" {
			w.WriteHeader(http.StatusForbidden)
		}
		fmt.Fprint(w, `<p>preview</p><script src="/app.js"></script>`)
		if r.URL.Path == "/large" {
			fmt.Fprint(w, strings.Repeat(" ", maxReadBytes))
		}
	}))
	defer server.Close()
	run := fetchTool(t)
	if _, err := run(map[string]any{"url": server.URL + "/forbidden"}); err == nil || !strings.Contains(err.Error(), "403 Forbidden") {
		t.Fatalf("expected HTTP 403, got %v", err)
	}
	if got, err := run(map[string]any{"url": server.URL + "/large"}); err != nil || !strings.Contains(got, "preview") || !strings.Contains(got, "truncated") {
		t.Fatalf("oversized page: %.120q, %v", got, err)
	}
	if scripts.Load() != 0 {
		t.Errorf("loaded %d scripts from incomplete or rejected pages", scripts.Load())
	}
}

func TestFetchRendersScriptsOnceAndRestrictsRequests(t *testing.T) {
	var documents, scripts, blocked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		blocked.Add(1)
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/docs/index", http.StatusFound)
		case "/docs/index":
			documents.Add(1)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<!doctype html><body><p id="status">initial</p><script src="app.js"></script>
				<script src="%s"></script><script src="/redirect"></script>
				<a href="next">continue</a></body>`, other.URL)
		case "/docs/app.js":
			scripts.Add(1)
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `document.getElementById("status").textContent = "rendered content"; fetch("/post",{method:"POST"});`)
		case "/redirect":
			http.Redirect(w, r, other.URL, http.StatusFound)
		case "/post":
			blocked.Add(1)
		}
	}))
	defer server.Close()
	result, err := fetchTool(t)(map[string]any{"url": server.URL, "find": "rendered content"})
	if err != nil || !strings.Contains(result, "rendered content") || !strings.Contains(result, "[continue]("+server.URL+"/docs/next)") {
		t.Fatalf("rendered excerpt: %q, %v", result, err)
	}
	if documents.Load() != 1 || scripts.Load() != 1 || blocked.Load() != 0 {
		t.Fatalf("documents=%d scripts=%d blocked requests sent=%d", documents.Load(), scripts.Load(), blocked.Load())
	}
}
