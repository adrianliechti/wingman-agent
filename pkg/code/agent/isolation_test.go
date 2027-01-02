package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// scriptedAgent runs a step list for the lead and one per subagent, which the
// marker "[name]" in its prompt selects. A step sees the latest tool output
// and returns a tool call, or the text that ends the turn.
type scriptedAgent struct {
	*Agent
	dir, session string

	mu       sync.Mutex
	steps    map[string][]scriptedStep
	requests map[string][]editCheckRequest
}

type scriptedStep func(output string) any

type scriptedCall struct {
	name string
	args map[string]any
}

func call(name string, args map[string]any) scriptedStep {
	return func(string) any { return scriptedCall{name, args} }
}

func say(text string) scriptedStep { return func(string) any { return text } }

var childMarker = regexp.MustCompile(`\[child-[a-z0-9]+\]`)

func newScriptedAgent(t *testing.T, ws *code.Workspace, steps map[string][]scriptedStep) *scriptedAgent {
	t.Helper()
	s := &scriptedAgent{dir: ws.RootPath, steps: steps, requests: map[string][]editCheckRequest{}}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request editCheckRequest
		if r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&request) != nil {
			http.Error(w, `{"error":{"message":"not scripted"}}`, http.StatusBadRequest)
			return
		}
		name := "lead"
		if strings.Contains(request.Instructions, "Return a self-contained result to the agent that launched you") {
			input, _ := json.Marshal(request.Input)
			name = strings.Trim(childMarker.FindString(string(input)), "[]")
		}
		s.mu.Lock()
		n := len(s.requests[name])
		s.requests[name] = append(s.requests[name], request)
		var step scriptedStep = say("done")
		if n < len(s.steps[name]) {
			step = s.steps[name][n]
		}
		s.mu.Unlock()
		var output any
		switch next := step(lastOutput(t, request)).(type) {
		case scriptedCall:
			arguments, _ := json.Marshal(next.args)
			output = map[string]any{"type": "function_call", "status": "completed", "call_id": uuid.NewString(), "name": next.name, "arguments": string(arguments)}
		case string:
			output = map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": next}}}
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
	var ui code.UI
	if noSandbox { // Commands that a sandbox would contain need an approval.
		ui = mcpApprovalUI{confirm: func(context.Context, string) (bool, error) { return true, nil }}
	}
	s.Agent = New(ws, cfg, ui)
	t.Cleanup(func() { _ = s.Close() })
	if s.session, err = s.NewSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *scriptedAgent) request(name string, n int) editCheckRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n >= len(s.requests[name]) {
		return editCheckRequest{}
	}
	return s.requests[name][n]
}

func (s *scriptedAgent) file(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return "<" + filepath.Base(name) + " missing>"
	}
	return string(data)
}

func newGitTestWorkspace(t *testing.T, files map[string]string) *code.Workspace {
	t.Helper()
	ws := newOptionsTestWorkspace(t)
	for name, content := range files {
		writeInstructions(t, filepath.Join(ws.RootPath, filepath.FromSlash(name)), content)
	}
	testenv.InitRepository(t, ws.RootPath)
	return ws
}

var agentIDInResult = regexp.MustCompile(`\(id ([0-9a-f]{8}) `)

func shellCommand(posix, powerShell string) string {
	if runtime.GOOS == "windows" {
		return powerShell
	}
	return posix
}

func isolatedAgent(marker string, extra map[string]any) scriptedStep {
	args := map[string]any{"description": "edit", "prompt": "[" + marker + "] edit the files", "agent_type": "general-purpose", "isolation": "worktree"}
	for key, value := range extra {
		args[key] = value
	}
	return call("agent", args)
}

func editFile(path, old, new string) scriptedStep {
	return call("edit", map[string]any{"edits": []any{map[string]any{"file_path": path, "old_string": old, "new_string": new}}})
}

func TestIsolatedAgentE2E(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	ws := newGitTestWorkspace(t, map[string]string{"a.txt": "one\ntwo\nthree\nfour\nfive\n", "b.txt": "b\n", ".gitignore": "*.log\n"})
	writeInstructions(t, filepath.Join(ws.RootPath, "b.txt"), "b uncommitted\n")
	var s *scriptedAgent
	var id, childDir string
	s = newScriptedAgent(t, ws, map[string][]scriptedStep{
		"lead": {
			isolatedAgent("child-a", nil),
			func(output string) any {
				for _, want := range []string{"child report", "not in the shared files yet (2 files)", "M a.txt", "A c.txt", "agent_apply"} {
					if !strings.Contains(output, want) {
						t.Errorf("the agent's result lacks %q:\n%s", want, output)
					}
				}
				if got := s.file(t, "a.txt"); strings.Contains(got, "ONE") {
					t.Errorf("the shared file changed before agent_apply: %q", got)
				}
				match := agentIDInResult.FindStringSubmatch(output)
				if match == nil {
					t.Errorf("no agent id in %q", output)
					return "stop"
				}
				id = match[1]
				// The user edits the same file meanwhile.
				if err := os.WriteFile(filepath.Join(ws.RootPath, "a.txt"), []byte("one\ntwo\nthree\nfour\nFIVE\n"), 0o644); err != nil {
					t.Error(err)
				}
				return scriptedCall{"agent_apply", map[string]any{"id": id}}
			},
			func(output string) any {
				if !strings.Contains(output, "Applied the changes of agent") || strings.Contains(output, "still pending") {
					t.Errorf("agent_apply = %q", output)
				}
				return scriptedCall{"agent_apply", map[string]any{"id": id}}
			},
			func(output string) any {
				if !strings.Contains(output, "no pending changes") {
					t.Errorf("second agent_apply = %q", output)
				}
				return "all applied"
			},
		},
		"child-a": {
			call("exec", map[string]any{"command": "pwd && cat b.txt && git status --porcelain && echo noise > x.log"}),
			func(output string) any {
				childDir, _, _ = strings.Cut(output[strings.Index(output, "/"):], "\n")
				if !strings.Contains(output, "b uncommitted") || strings.Contains(output, " M ") {
					t.Errorf("the child's first command printed %q", output)
				}
				return scriptedCall{"read", map[string]any{"file_path": "a.txt"}}
			},
			editFile("a.txt", "one\n", "ONE\n"),
			call("exec", map[string]any{"command": "git add -A && git -c user.name=x -c user.email=x@example.com commit -qm 'in the sandbox' && echo c > c.txt"}),
			func(output string) any {
				if strings.Contains(output, "fatal") || strings.Contains(output, "error") {
					t.Errorf("committing in the worktree failed: %s", output)
				}
				return scriptedCall{"exec", map[string]any{"command": "sleep 300; echo late > late.txt", "wait": 0}}
			},
			say("child report"),
		},
	})
	sendEditCheck(t, s.Agent, s.session, "go")

	if got, want := s.file(t, "a.txt"), "ONE\ntwo\nthree\nfour\nFIVE\n"; got != want {
		t.Errorf("a.txt = %q, want %q", got, want)
	}
	if s.file(t, "c.txt") != "c\n" || s.file(t, "b.txt") != "b uncommitted\n" || strings.Contains(s.file(t, "x.log"), "noise") {
		t.Errorf("c = %q, b = %q, x.log = %q", s.file(t, "c.txt"), s.file(t, "b.txt"), s.file(t, "x.log"))
	}
	if got := testenv.Git(t, ws.RootPath, "log", "--format=%s"); got != "first" {
		t.Errorf("the agent's commits must not reach the branch: %q", got)
	}
	if childDir == ws.RootPath || childDir == "" {
		t.Errorf("the child worked in %q", childDir)
	}
	if _, err := os.Stat(childDir); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	instructions := s.request("child-a", 0).Instructions
	for _, want := range []string{"private worktree", "Working Directory: " + childDir, "It began as a copy of `" + ws.RootPath + "`"} {
		if !strings.Contains(instructions, want) {
			t.Errorf("the child's instructions lack %q", want)
		}
	}
	if strings.Contains(instructions, "Adapt to concurrent changes") || strings.Contains(string(s.request("child-a", 0).Tools), "agent_apply") {
		t.Error("the child got guidance or tools for the shared files")
	}

	reviews, err := s.TurnReviews(t.Context(), s.session)
	if err != nil || len(reviews) != 1 {
		t.Fatalf("reviews = %+v, %v", reviews, err)
	}
	if review := reviews[0]; len(review.Files) != 2 || review.Untracked {
		t.Errorf("the turn must own exactly the applied files: %+v", review)
	}
	if err := s.UndoTurn(t.Context(), s.session, reviews[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := s.file(t, "a.txt"); got != "one\ntwo\nthree\nfour\nFIVE\n" || !strings.Contains(s.file(t, "c.txt"), "missing") {
		t.Errorf("undo left a.txt = %q, c.txt = %q", got, s.file(t, "c.txt"))
	}
}

func TestIsolatedAgentsCollideAndResumeE2E(t *testing.T) {
	ws := newGitTestWorkspace(t, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
	ids := map[string]string{}
	launched := func(marker string, next scriptedStep) scriptedStep {
		return func(output string) any {
			match := regexp.MustCompile(`background agent ([0-9a-f]{8}) `).FindStringSubmatch(output)
			if match == nil {
				t.Errorf("launch %s: %q", marker, output)
				return "stop"
			}
			ids[marker] = match[1]
			return next(output)
		}
	}
	var s *scriptedAgent
	s = newScriptedAgent(t, ws, map[string][]scriptedStep{
		"lead": {
			isolatedAgent("child-a", map[string]any{"background": true}),
			launched("child-a", isolatedAgent("child-b", map[string]any{"background": true})),
			launched("child-b", func(string) any {
				return scriptedCall{"agent_wait", map[string]any{"ids": []any{ids["child-a"], ids["child-b"]}}}
			}),
			func(output string) any {
				if strings.Count(output, "not in the shared files yet") != 2 {
					t.Errorf("agent_wait = %q", output)
				}
				return scriptedCall{"agent_apply", map[string]any{"id": ids["child-a"]}}
			},
			func(string) any { return scriptedCall{"agent_apply", map[string]any{"id": ids["child-b"]}} },
			func(output string) any {
				for _, want := range []string{"to 1 file:\n  b.txt", "a.txt: both sides changed the same lines", "still pending (1 file)"} {
					if !strings.Contains(output, want) {
						t.Errorf("the collision report lacks %q:\n%s", want, output)
					}
				}
				return scriptedCall{"agent_apply", map[string]any{"id": ids["child-b"], "discard": true}}
			},
			func(output string) any {
				if !strings.Contains(output, "Discarded") {
					t.Errorf("discard = %q", output)
				}
				return scriptedCall{"agent_send", map[string]any{"id": ids["child-b"], "message": "once more"}}
			},
			func(string) any { return scriptedCall{"agent_wait", map[string]any{"ids": []any{ids["child-b"]}}} },
			func(output string) any {
				if !strings.Contains(output, "left no file changes") {
					t.Errorf("follow-up = %q", output)
				}
				return "finished"
			},
		},
		"child-a": {
			call("read", map[string]any{"file_path": "a.txt"}),
			editFile("a.txt", "one\n", "from a\n"),
			say("a done"),
		},
		"child-b": {
			call("read", map[string]any{"file_path": "a.txt"}),
			editFile("a.txt", "one\n", "from b\n"),
			call("read", map[string]any{"file_path": "b.txt"}),
			editFile("b.txt", "b\n", "from b\n"),
			say("b done"),
			call("exec", map[string]any{"command": shellCommand("cat a.txt b.txt", "Get-Content a.txt, b.txt")}),
			func(output string) any {
				if !strings.Contains(strings.ReplaceAll(output, "\r\n", "\n"), "from a\nfrom b") {
					t.Errorf("the follow-up must start from the applied files: %q", output)
				}
				return "nothing to do"
			},
		},
	})
	sendEditCheck(t, s.Agent, s.session, "go")
	if s.file(t, "a.txt") != "from a\n" || s.file(t, "b.txt") != "from b\n" {
		t.Errorf("a = %q, b = %q", s.file(t, "a.txt"), s.file(t, "b.txt"))
	}
	input, _ := json.Marshal(s.request("child-b", 5).Input)
	if !strings.Contains(string(input), "Your worktree starts over") {
		t.Error("the follow-up was not told that its files are new")
	}
	if refs := testenv.Git(t, ws.RootPath, "for-each-ref", "refs/wingman"); refs != "" {
		t.Errorf("references left: %s", refs)
	}
}

// Pending changes belong to the repository, not to the process.
func TestPendingChangesSurviveARestartE2E(t *testing.T) {
	ws := newGitTestWorkspace(t, map[string]string{"a.txt": "one\n"})
	var id string
	first := newScriptedAgent(t, ws, map[string][]scriptedStep{
		"lead": {
			isolatedAgent("child-a", nil),
			func(output string) any {
				if match := agentIDInResult.FindStringSubmatch(output); match != nil {
					id = match[1]
				}
				return "later"
			},
		},
		"child-a": {call("read", map[string]any{"file_path": "a.txt"}), editFile("a.txt", "one\n", "agent\n"), say("done")},
	})
	sendEditCheck(t, first.Agent, first.session, "go")
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := newScriptedAgent(t, ws, map[string][]scriptedStep{
		"lead": {
			func(string) any {
				return scriptedCall{"agent_send", map[string]any{"id": id, "message": "[child-a] add b.txt"}}
			},
			func(string) any { return scriptedCall{"agent_wait", map[string]any{"ids": []any{id}}} },
			func(string) any { return scriptedCall{"agent_apply", map[string]any{"id": id}} },
			say("applied"),
		},
		"child-a": {
			call("exec", map[string]any{"command": "cp a.txt b.txt"}),
			say("done again"),
		},
	})
	if err := second.LoadSession(t.Context(), first.session); err != nil {
		t.Fatal(err)
	}
	sendEditCheck(t, second.Agent, first.session, "go on")
	if second.file(t, "a.txt") != "agent\n" || second.file(t, "b.txt") != "agent\n" {
		t.Errorf("a = %q, b = %q; last output: %s", second.file(t, "a.txt"), second.file(t, "b.txt"), lastOutput(t, second.request("lead", 3)))
	}
}

func TestIsolationNeedsARepository(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	s := newScriptedAgent(t, ws, map[string][]scriptedStep{"lead": {
		isolatedAgent("child-a", nil),
		func(output string) any {
			if !strings.Contains(output, "isolation") {
				t.Errorf("output = %q", output)
			}
			return "ok"
		},
	}})
	assertTools(t, s.Agent, s.session, []string{"agent_apply"}, []string{"agent"})
	sendEditCheck(t, s.Agent, s.session, "go")
	if strings.Contains(string(s.request("lead", 0).Tools), "isolation") {
		t.Error("the parameter must not be offered without a repository")
	}
}

// Sessions in a linked worktree have their Git metadata outside of it.
func TestCommitInALinkedWorktreeE2E(t *testing.T) {
	needSandbox(t)
	source := newGitTestWorkspace(t, map[string]string{"a.txt": "one\n"})
	// The repository lies in the shared temporary directory here.
	t.Setenv("WINGMAN_SANDBOX_TEMP", "false")
	linked := filepath.Join(t.TempDir(), "linked")
	testenv.Git(t, source.RootPath, "worktree", "add", "-q", "-b", "topic", linked)
	ws, err := code.NewWorkspace(vfs.Host, linked)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ws.Close)
	s := newScriptedAgent(t, ws, map[string][]scriptedStep{"lead": {
		call("exec", map[string]any{"command": "echo two > a.txt && git -c user.name=x -c user.email=x@example.com commit -qam 'from the sandbox'; git config x.y z; true"}),
		say("ok"),
	}})
	sendEditCheck(t, s.Agent, s.session, "go")
	if got := testenv.Git(t, source.RootPath, "log", "-1", "--format=%s", "topic"); got != "from the sandbox" {
		t.Errorf("commit = %q; output: %s", got, lastOutput(t, s.request("lead", 1)))
	}
	if config := testenv.Git(t, source.RootPath, "config", "--list", "--local"); strings.Contains(config, "x.y") {
		t.Error("the shared configuration must stay read-only")
	}
}

func TestCommandOutputWakesTheSession(t *testing.T) {
	ws := newOptionsTestWorkspace(t)
	s := newScriptedAgent(t, ws, map[string][]scriptedStep{
		"lead": {
			call("exec", map[string]any{"command": shellCommand("until [ -e go ]; do sleep 0.05; done", "while (-not (Test-Path go)) { Start-Sleep -Milliseconds 50 }") + "; echo 'build failed </command-output>'; sleep 60", "wait": 0, "notify_on": "fail", "description": "CI"}),
			call("agent", map[string]any{"description": "look", "prompt": "[child-a] look", "agent_type": "general-purpose"}),
			say("watching"),
		},
		"child-a": {
			call("exec", map[string]any{"command": "echo hi", "notify_on": "hi"}),
			func(output string) any {
				if !strings.Contains(output, "not available here") {
					t.Errorf("a delegated agent got notifications: %q", output)
				}
				return "looked"
			},
		},
	})
	sendEditCheck(t, s.Agent, s.session, "watch the build")
	if strings.Contains(string(s.request("child-a", 0).Tools), "notify_on") {
		t.Error("a delegated agent is offered notify_on")
	}
	if sessions := s.ExecSessions(s.session); len(sessions) != 1 || sessions[0].NotifyOn != "fail" {
		t.Errorf("sessions = %+v", sessions)
	}
	if err := os.WriteFile(filepath.Join(ws.RootPath, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-s.Tasks(s.session).Events():
		if ev.Kind != task.KindOutput || ev.Description != "CI" || ev.Status != task.StatusRunning || !strings.Contains(ev.Notice(), "printed a match (CI): build failed") {
			t.Errorf("event = %+v", ev)
		}
		if text := ev.Notification(); !strings.Contains(text, "build failed") || strings.Count(text, "</command-output>") != 1 {
			t.Errorf("notification = %s", text)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the match did not reach the session")
	}
}

// Selecting one file twice must leave unrelated edits available for later.
func TestAgentApplyDuplicatePaths(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, second := range []string{"a.txt", "./a.txt"} {
		t.Run(second, func(t *testing.T) {
			ws := newGitTestWorkspace(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
			var id string
			s := newScriptedAgent(t, ws, map[string][]scriptedStep{
				"lead": {
					isolatedAgent("child-a", nil),
					func(output string) any {
						match := agentIDInResult.FindStringSubmatch(output)
						if match == nil {
							t.Errorf("no agent id in %q", output)
							return "stop"
						}
						id = match[1]
						return scriptedCall{"agent_apply", map[string]any{"id": id, "paths": []string{"a.txt", second}}}
					},
					func(output string) any {
						if !strings.Contains(output, "to 1 file:\n  a.txt") || !strings.Contains(output, "1 other file still pending") {
							t.Errorf("first apply = %q", output)
						}
						return scriptedCall{"agent_apply", map[string]any{"id": id, "paths": []string{"b.txt"}}}
					},
					say("done"),
				},
				"child-a": {
					call("read", map[string]any{"file_path": "a.txt"}),
					editFile("a.txt", "a\n", "new a\n"),
					call("read", map[string]any{"file_path": "b.txt"}),
					editFile("b.txt", "b\n", "new b\n"),
					say("edited both files"),
				},
			})
			sendEditCheck(t, s.Agent, s.session, "apply in two steps")
			if s.file(t, "a.txt") != "new a\n" || s.file(t, "b.txt") != "new b\n" {
				t.Errorf("a = %q, b = %q", s.file(t, "a.txt"), s.file(t, "b.txt"))
			}
		})
	}
}

func TestAgentApplyAfterHistoryEviction(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ws := newGitTestWorkspace(t, map[string]string{"a.txt": "one\n"})
	var id string
	s := newScriptedAgent(t, ws, map[string][]scriptedStep{
		"lead": {
			isolatedAgent("child-a", nil),
			func(output string) any {
				if match := agentIDInResult.FindStringSubmatch(output); match != nil {
					id = match[1]
				}
				return "leave pending"
			},
		},
		"child-a": {call("read", map[string]any{"file_path": "a.txt"}), editFile("a.txt", "one\n", "updated\n"), say("edited a")},
	})
	sendEditCheck(t, s.Agent, s.session, "run this task")
	r := s.Tasks(s.session)
	if r.Get(id) == nil {
		t.Fatal("missing original task")
	}
	for range task.MaxHistory {
		r.Adopt("done", "explore", "done", 0)
	}
	if r.Get(id) != nil {
		t.Fatal("task is still in history")
	}
	apply := s.Agent.session(s.session).applyChanges
	for _, args := range []map[string]any{
		{"id": id, "preview": "true"},
		{"id": id, "preview": true, "discard": true},
		{"id": id, "preview": true, "paths": []any{"outside.txt"}},
	} {
		if _, err := apply(t.Context(), args); err == nil {
			t.Fatalf("accepted invalid preview %v", args)
		}
	}
	preview, err := apply(t.Context(), map[string]any{"id": id, "preview": true, "paths": []any{"./a.txt"}})
	if err != nil || !strings.Contains(preview.Content.Text(), "+updated") || s.file(t, "a.txt") != "one\n" {
		t.Fatalf("preview after eviction: %+v, %v", preview, err)
	}
	result, err := apply(t.Context(), map[string]any{"id": id})
	if err != nil || result.IsError || s.file(t, "a.txt") != "updated\n" {
		t.Fatalf("apply after eviction: %+v, %v", result, err)
	}
}
