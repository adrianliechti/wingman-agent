//go:build !windows

package shell

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func fastWatch(t *testing.T) {
	t.Helper()
	settle, interval, longest := watchSettle, watchInterval, maxWatchInterval
	watchSettle, watchInterval, maxWatchInterval = 30*time.Millisecond, 200*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { watchSettle, watchInterval, maxWatchInterval = settle, interval, longest })
}

func watchedTools(t *testing.T) (tools []tool.Tool, output chan ExecOutput, exits chan ExecExit) {
	t.Helper()
	fastWatch(t)
	output, exits = make(chan ExecOutput, 100), make(chan ExecExit, 10)
	m := NewExecManager(func(e ExecExit) { exits <- e })
	m.OnOutput(func(e ExecOutput) { output <- e })
	t.Cleanup(m.CloseAndWait)
	return ExecTools(m, t.TempDir(), nil, &Options{DisableSandbox: true}), output, exits
}

func runTool(t *testing.T, tl tool.Tool, args map[string]any) tool.Result {
	t.Helper()
	result, err := tl.Execute(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func nextOutput(t *testing.T, output chan ExecOutput) ExecOutput {
	t.Helper()
	select {
	case e := <-output:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no notification arrived")
		return ExecOutput{}
	}
}

func noOutput(t *testing.T, output chan ExecOutput, d time.Duration) {
	t.Helper()
	select {
	case e := <-output:
		t.Fatalf("unexpected notification %+v", e)
	case <-time.After(d):
	}
}

func TestOutputNotifiesWhileTheCommandRuns(t *testing.T) {
	tools, output, exits := watchedTools(t)
	started := runTool(t, tools[0], map[string]any{
		"command": "sleep 0.2; echo noise; echo ERROR one; printf '\\033[31mERROR two\\033[0m\\n'; sleep 0.6; echo ERROR three; sleep 60",
		"wait":    0, "notify_on": "^ERROR", "description": "app log",
	})
	if !strings.Contains(started.Content.Text(), "will notify you") {
		t.Errorf("result = %q", started.Content.Text())
	}
	first := nextOutput(t, output)
	if strings.Join(first.Lines, "|") != "ERROR one|ERROR two" || first.Total != 2 || first.Description != "app log" || first.Pattern != "^ERROR" {
		t.Errorf("first = %+v", first)
	}
	if second := nextOutput(t, output); strings.Join(second.Lines, "|") != "ERROR three" {
		t.Errorf("second = %+v", second)
	}
	// The notifications do not consume the output.
	id := sessionID(t, started)
	if polled := runTool(t, tools[1], map[string]any{"session_id": id, "wait": 0}); !strings.Contains(polled.Content.Text(), "noise\nERROR one") {
		t.Errorf("poll = %q", polled.Content.Text())
	}
	runTool(t, tools[1], map[string]any{"session_id": id, "kill": true})
	if len(exits) != 0 {
		t.Error("a kill the agent asked for needs no notification")
	}
}

func TestMatchEndsTheWait(t *testing.T) {
	tools, output, _ := watchedTools(t)
	begin := time.Now()
	started := runTool(t, tools[0], map[string]any{
		"command": "echo starting; sleep 0.2; echo listening on 8080; sleep 60", "wait": 30, "notify_on": "listening|error",
	})
	if time.Since(begin) > 5*time.Second {
		t.Errorf("waited %s", time.Since(begin))
	}
	if text := started.Content.Text(); !strings.Contains(text, "listening on 8080") || !strings.Contains(text, "matches notify_on") {
		t.Errorf("result = %q", text)
	}
	// The result showed that line already.
	noOutput(t, output, 300*time.Millisecond)

	finished := runTool(t, tools[0], map[string]any{"command": "echo done", "notify_on": "done"})
	if finished.Metadata["exit_code"] != 0 || !strings.Contains(finished.Content.Text(), "Command completed") {
		t.Errorf("a command that ends must report its exit: %+v", finished)
	}
}

func TestPollingTakesPrecedenceOverNotifications(t *testing.T) {
	tools, output, _ := watchedTools(t)
	started := runTool(t, tools[0], map[string]any{"command": "sleep 0.3; echo hit; sleep 0.3; echo other; sleep 60", "wait": 0, "notify_on": "hit"})
	id := sessionID(t, started)
	if polled := runTool(t, tools[1], map[string]any{"session_id": id, "wait": 5}); !strings.Contains(polled.Content.Text(), "hit") {
		t.Errorf("poll = %q", polled.Content.Text())
	}
	noOutput(t, output, 200*time.Millisecond)

	// The pattern can change while the command runs.
	if result := runTool(t, tools[1], map[string]any{"session_id": id, "notify_on": "oth", "wait": 0}); !strings.Contains(result.Content.Text(), "will notify you") {
		t.Errorf("result = %q", result.Content.Text())
	}
	if e := nextOutput(t, output); e.Lines[0] != "other" {
		t.Errorf("notification = %+v", e)
	}
	if result := runTool(t, tools[1], map[string]any{"session_id": id, "notify_on": "", "wait": 0}); !strings.Contains(result.Content.Text(), "no longer notifies") {
		t.Errorf("result = %q", result.Content.Text())
	}
}

// Output that matches all the time must not turn into a stream of model turns.
func TestFloodIsBatchedAtGrowingIntervals(t *testing.T) {
	tools, output, _ := watchedTools(t)
	runTool(t, tools[0], map[string]any{"command": `while true; do printf 'tick\ntick\ntick\ntick\ntick\ntick\ntick\ntick\n'; sleep 0.005; done`, "wait": 0, "notify_on": "."})
	deadline := time.After(1500 * time.Millisecond)
	var reports []ExecOutput
	for done := false; !done; {
		select {
		case e := <-output:
			reports = append(reports, e)
		case <-deadline:
			done = true
		}
	}
	if len(reports) < 2 || len(reports) > 6 {
		t.Errorf("%d notifications in 1.5s", len(reports))
	}
	if last := reports[len(reports)-1]; len(last.Lines) > maxReportedLines || last.Total <= len(last.Lines) {
		t.Errorf("last = %d of %d lines", len(last.Lines), last.Total)
	}
}

func TestOutputWatchLines(t *testing.T) {
	w := newOutputWatch(regexp.MustCompile("x"))
	for _, chunk := range []string{"a", "x\r", "\nsecond x", "\n", strings.Repeat("y", 3*maxWatchedLine) + "x\n", "x" + strings.Repeat("z", 2*maxWatchedLine), "tail\nx unfinished"} {
		w.write([]byte(chunk))
	}
	if w.total != 3 || w.lines[0] != "ax" || w.lines[1] != "second x" || len(w.lines[2]) > maxReportedLine+100 {
		t.Errorf("total = %d, lines = %.60q", w.total, w.lines)
	}
	if len(w.partial) != len("x unfinished") {
		t.Errorf("partial = %q", w.partial)
	}
}

func TestWatchArguments(t *testing.T) {
	tools, _, _ := watchedTools(t)
	for _, pattern := range []any{"(", ".*", strings.Repeat("a", maxPatternBytes+1), 5} {
		if _, err := tools[0].Execute(t.Context(), map[string]any{"command": "echo hi", "notify_on": pattern}); err == nil {
			t.Errorf("pattern %.20v must be refused", pattern)
		}
	}
	m := NewExecManager(nil)
	m.OnOutput(func(ExecOutput) {})
	defer m.Close()
	for name, tools := range map[string][]tool.Tool{
		"no receiver":    ExecTools(NewExecManager(nil), t.TempDir(), nil, &Options{DisableSandbox: true}),
		"delegated work": ExecTools(m, t.TempDir(), nil, &Options{DisableSandbox: true, NoOutputWatch: true}),
	} {
		for _, tl := range tools {
			if properties := tl.Parameters["properties"].(map[string]any); properties["notify_on"] != nil || strings.Contains(tl.Description, "notify_on") {
				t.Errorf("%s: %s offers notify_on", name, tl.Name)
			}
		}
		if _, err := tools[0].Execute(t.Context(), map[string]any{"command": "echo hi", "notify_on": "hi"}); err == nil {
			t.Errorf("%s: notify_on must be refused", name)
		}
	}
}
