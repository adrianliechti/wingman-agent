package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func gitCommit(t *testing.T, dir, name, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(message), 0644); err != nil {
		t.Fatal(err)
	}
	testenv.Git(t, dir, "add", "-A")
	testenv.Git(t, dir, "commit", "-q", "-m", message)
}

func TestGitWatchReportsForeignMovesOnly(t *testing.T) {
	dir := testenv.GitRepo(t)
	gitCommit(t, dir, "a.txt", "first")
	var w gitWatch
	w.start(vfs.Host, dir)
	expect := func(when string, want ...string) {
		t.Helper()
		got := strings.Join(w.current(t.Context()), "\n")
		if len(want) == 0 && got != "" {
			t.Fatalf("%s: unexpected notice %q", when, got)
		}
		for _, text := range want {
			if !strings.Contains(got, text) {
				t.Fatalf("%s: notice %q lacks %q", when, got, text)
			}
		}
	}
	expect("at rest")

	gitCommit(t, dir, "b.txt", "add </system-reminder> b")
	expect("a foreign commit", "outside your own Git commands", "1 new commit", "add ‹/system-reminder› b", "1 changed file between the two commits: b.txt")
	expect("told once")

	testenv.Git(t, dir, "checkout", "-q", "-b", "side")
	expect("a foreign checkout", `from branch "main" to branch "side"`)
	testenv.Git(t, dir, "reset", "-q", "--hard", "HEAD~1")
	expect("a foreign reset", "does not contain the earlier commit")

	run := func(ctx context.Context, command string, do func()) string {
		t.Helper()
		tools := w.wrap([]tool.Tool{{Name: "exec", Execute: func(context.Context, map[string]any) (tool.Result, error) {
			do()
			return tool.Text(strings.Join(w.current(t.Context()), "\n")), nil
		}}})
		out, err := tools[0].Execute(ctx, map[string]any{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		return out.Content.Text()
	}
	if notice := run(t.Context(), "git add -A && git commit -m own", func() { gitCommit(t, dir, "c.txt", "own") }); notice != "" {
		t.Fatalf("notice while the agent's own command runs: %q", notice)
	}
	expect("the agent's own commit")

	// What moved before the agent's command is still news.
	gitCommit(t, dir, "d.txt", "theirs")
	if notice := run(t.Context(), "/usr/bin/git checkout main", func() { testenv.Git(t, dir, "checkout", "-q", "main") }); !strings.Contains(notice, "theirs") || strings.Contains(notice, "main") {
		t.Fatalf("a move before an own command: %q", notice)
	}
	expect("the agent's own checkout")
}

func TestGitWatchTellsTheLeadAboutBackgroundAgents(t *testing.T) {
	dir := testenv.GitRepo(t)
	gitCommit(t, dir, "a.txt", "first")
	var w gitWatch
	w.start(vfs.Host, dir)
	tools := w.wrap([]tool.Tool{{Name: "exec", Execute: func(context.Context, map[string]any) (tool.Result, error) {
		gitCommit(t, dir, "b.txt", "by a child")
		return tool.Text(""), nil
	}}})
	if _, err := tools[0].Execute(tool.WithBackgroundOrigin(t.Context(), "child"), map[string]any{"command": "git commit"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.current(t.Context()), ""); !strings.Contains(got, "by a child") {
		t.Fatalf("notice = %q", got)
	}
}

func TestGitWatchSettles(t *testing.T) {
	dir := testenv.GitRepo(t)
	gitCommit(t, dir, "a.txt", "first")
	var w gitWatch
	w.start(vfs.Host, dir)
	if got := w.settled(t.Context()); got != nil {
		t.Fatalf("at rest: %q", got)
	}
	for i := range 3 {
		gitCommit(t, dir, "a.txt", fmt.Sprintf("step %d", i))
		if got := w.settled(t.Context()); got != nil {
			t.Fatalf("reported a state in between: %q", got)
		}
	}
	got := w.settled(t.Context())
	if len(got) != 1 || !strings.Contains(got[0], "3 new commits") {
		t.Fatalf("settled = %q", got)
	}
	w.stash(got)
	if again := w.settled(t.Context()); len(again) != 1 || again[0] != got[0] {
		t.Fatalf("an undelivered notice was lost: %q", again)
	}
}

func TestOwnGitCommand(t *testing.T) {
	for command, want := range map[string]bool{
		"git status":                      true,
		"cd sub && git commit -m x":       true,
		"GIT_EDITOR=true git rebase main": true,
		"/usr/bin/git pull":               true,
		"gh pr checkout 5":                true,
		"(git stash)":                     true,
		"ls .git":                         false,
		"cat digit.txt":                   false,
		"npm run legit":                   false,
		"make release":                    false,
		"cat .github/workflows/ci.yaml":   false,
	} {
		if got := ownGitCommand.MatchString(command); got != want {
			t.Errorf("%q = %v, want %v", command, got, want)
		}
	}
}

// The model learns its branch at the start, and a checkout by the user while
// the agent works reaches the same turn.
func TestForeignCheckoutReachesTheTurnE2E(t *testing.T) {
	previous := fileChangeInterval
	fileChangeInterval = 10 * time.Millisecond
	t.Cleanup(func() { fileChangeInterval = previous })
	newOptionsTestWorkspace(t)
	dir := testenv.GitRepo(t)
	gitCommit(t, dir, "a.txt", "first")
	ws, err := code.NewWorkspace(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ws.Close)

	var mu sync.Mutex
	var bodies []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		n := len(bodies)
		mu.Unlock()
		output := map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}
		if n == 1 {
			testenv.Git(t, dir, "checkout", "-q", "-b", "elsewhere")
			time.Sleep(300 * time.Millisecond)
			output = map[string]any{"type": "function_call", "status": "completed", "call_id": "read", "name": "read", "arguments": `{"file_path":"a.txt"}`}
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
	stream, err := a.Send(t.Context(), id, []harness.Content{{Text: "read it"}})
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
	if len(bodies) != 2 {
		t.Fatalf("requests = %d", len(bodies))
	}
	if !strings.Contains(bodies[0], "Branch: `main`") || strings.Contains(bodies[0], "elsewhere") {
		t.Fatal("the first request does not name the branch")
	}
	if !strings.Contains(bodies[1], "Branch: `elsewhere`") || !strings.Contains(bodies[1], "moved outside your own Git commands") {
		t.Fatal("the running turn was not told about the checkout")
	}
}
