package agent

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

// A notice goes with a turn that is still working and never restarts one that has answered.
func TestFileChangeNoticeDoesNotReopenFinishedTurnE2E(t *testing.T) {
	previous := fileChangeInterval
	fileChangeInterval = 10 * time.Millisecond
	t.Cleanup(func() { fileChangeInterval = previous })

	ws := newOptionsTestWorkspace(t)
	path := filepath.Join(ws.RootPath, "notes.txt")
	if err := os.WriteFile(path, []byte("observed"), 0644); err != nil {
		t.Fatal(err)
	}
	const notice = "changed on disk outside this session"
	var mu sync.Mutex
	var bodies []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		bodies = append(bodies, string(body))
		n := len(bodies)
		mu.Unlock()
		if n == 2 || n == 3 {
			// The file changes while the response is on its way, at once: a
			// write in place could also be seen empty, as a change of its own.
			next := path + ".next"
			if err := cmp.Or(os.WriteFile(next, []byte(strings.Repeat("changed ", n)), 0644), os.Rename(next, path)); err != nil {
				t.Error(err)
			}
			time.Sleep(300 * time.Millisecond)
		}
		var output any = map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}
		if n < 3 {
			output = map[string]any{"type": "function_call", "status": "completed", "call_id": fmt.Sprintf("read-%d", n), "name": "read", "arguments": `{"file_path":"notes.txt"}`}
		}
		event, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{output}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", event)
	}))
	t.Cleanup(provider.Close)
	t.Setenv("WINGMAN_URL", provider.URL)
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConfirmUnphased = false
	a := New(ws, cfg, nil)
	t.Cleanup(func() { _ = a.Close() })
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	send := func(prompt string) []string {
		stream, err := a.Send(t.Context(), id, []harness.Content{{Text: prompt}})
		if err != nil {
			t.Fatal(err)
		}
		for _, err := range stream {
			if err != nil {
				t.Fatal(err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(bodies)
	}
	requests := send("read the notes")
	if len(requests) != 3 {
		t.Fatalf("requests=%d, want 3: the notice reopened the finished turn", len(requests))
	}
	if strings.Count(requests[2], notice) != 1 {
		t.Fatal("the working turn did not get the notice")
	}
	if requests = send("continue"); len(requests) != 4 || strings.Count(requests[3], notice) != 2 {
		t.Fatalf("requests=%d, the next prompt did not carry the later notice", len(requests))
	}
}
