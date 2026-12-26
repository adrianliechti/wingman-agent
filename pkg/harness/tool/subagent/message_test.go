package subagent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func messageCall(id string, args map[string]any) []any {
	data, _ := json.Marshal(args)
	return []any{map[string]any{"type": "function_call", "id": "fc_" + id, "call_id": id, "name": "agent_message", "arguments": string(data), "status": "completed"}}
}

// scriptedAgents serves every agent from its own script. script gets the name
// of the agent, taken from its prompt "you are <name>", the number of its
// request and the request body, and returns the output items.
func scriptedAgents(t *testing.T, script func(name string, request int, body string) []any) (map[string]tool.Tool, *task.Registry) {
	t.Helper()
	var mu sync.Mutex
	requests := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body := string(data)
		_, rest, _ := strings.Cut(body, "you are ")
		name, _, _ := strings.Cut(rest, ".")
		mu.Lock()
		requests[name]++
		n := requests[name]
		mu.Unlock()
		event, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"output": script(name, n, body)}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", event)
	}))
	t.Cleanup(server.Close)
	t.Setenv("WINGMAN_URL", server.URL)
	cfg, err := harness.ConfigFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	registry := task.NewRegistry()
	t.Cleanup(registry.Close)
	tools := map[string]tool.Tool{}
	for _, tl := range Tools(cfg, nil, registry) {
		tools[tl.Name] = tl
	}
	return tools, registry
}

func startAgent(t *testing.T, tools map[string]tool.Tool, registry *task.Registry, name string) *task.Task {
	t.Helper()
	if _, err := tools["agent"].Execute(t.Context(), map[string]any{
		"description": name, "prompt": "you are " + name + ".", "agent_type": "explore", "background": true,
	}); err != nil {
		t.Fatal(err)
	}
	list := registry.List()
	return list[len(list)-1]
}

// A message to a running agent joins its turn instead of being refused.
func TestAgentSendReachesARunningAgent(t *testing.T) {
	started, sent := make(chan struct{}), make(chan struct{})
	tools, registry := scriptedAgents(t, func(_ string, request int, body string) []any {
		if request == 1 {
			close(started)
			<-sent
			return messageCall("list", map[string]any{})
		}
		if strings.Contains(body, "skip the vendor directory") {
			return reviewText("skipped vendor")
		}
		return reviewText("message missing")
	})
	child := startAgent(t, tools, registry, "worker")
	<-started
	out, err := tools["agent_send"].Execute(t.Context(), map[string]any{"id": child.ID, "message": "skip the vendor directory"})
	if err != nil {
		t.Fatal(err)
	}
	close(sent)
	if text := out.Content.Text(); !strings.Contains(text, "running agent "+child.ID) {
		t.Fatalf("agent_send = %q", text)
	}
	ev := reviewEvent(t, registry)
	if ev.Kind != "" || ev.Seq != 1 || !strings.Contains(ev.Result, "skipped vendor") {
		t.Fatalf("event = %+v; the message must be part of the first run", ev)
	}
}

// The child asks, the lead's reply ends its wait.
func TestAgentAsksTheLeadAndWaitsForTheReply(t *testing.T) {
	tools, registry := scriptedAgents(t, func(_ string, request int, body string) []any {
		if request == 1 {
			return messageCall("ask", map[string]any{"to": "lead", "message": "Postgres or SQLite?", "wait_seconds": 600})
		}
		if strings.Contains(body, "use SQLite") {
			return reviewText("built on SQLite")
		}
		return reviewText("no answer")
	})
	child := startAgent(t, tools, registry, "worker")

	ev := reviewEvent(t, registry)
	if ev.Kind != task.KindMessage || ev.ID != child.ID || ev.Result != "Postgres or SQLite?" || ev.Verb() != "sent a message" {
		t.Fatalf("event = %+v", ev)
	}
	if text := ev.Notification(); !strings.Contains(text, "not user input") || !strings.Contains(text, "agent_send") || !strings.Contains(text, "Postgres or SQLite?") {
		t.Fatalf("notification = %q", text)
	}
	if _, err := tools["agent_send"].Execute(t.Context(), map[string]any{"id": child.ID, "message": "use SQLite"}); err != nil {
		t.Fatal(err)
	}
	done := reviewEvent(t, registry)
	if done.Kind != "" || !strings.Contains(done.Result, "built on SQLite") {
		t.Fatalf("completion = %+v", done)
	}
	if done.Key() == ev.Key() {
		t.Fatalf("message and completion share the key %q", ev.Key())
	}
}

// agent_wait hands over a message at once, and only once.
func TestAgentWaitReturnsMessages(t *testing.T) {
	waiting := make(chan struct{})
	tools, registry := scriptedAgents(t, func(_ string, request int, body string) []any {
		if request == 1 {
			<-waiting
			return messageCall("ask", map[string]any{"to": "lead", "message": "which port?", "wait_seconds": 600})
		}
		return reviewText("done")
	})
	child := startAgent(t, tools, registry, "worker")
	time.AfterFunc(50*time.Millisecond, func() { close(waiting) })
	out, err := tools["agent_wait"].Execute(t.Context(), map[string]any{"ids": []any{child.ID}, "timeout_seconds": 20})
	if err != nil {
		t.Fatal(err)
	}
	if text := out.Content.Text(); !strings.Contains(text, "which port?") || !strings.Contains(text, "still running") || strings.Contains(text, "Timed out") {
		t.Fatalf("agent_wait = %q", text)
	}
	if _, err := tools["agent_send"].Execute(t.Context(), map[string]any{"id": child.ID, "message": "8080"}); err != nil {
		t.Fatal(err)
	}
	if ev := reviewEvent(t, registry); ev.Kind == task.KindMessage {
		t.Fatalf("the message agent_wait returned was delivered again: %+v", ev)
	}
}

func TestAgentsMessageEachOther(t *testing.T) {
	ready, told := make(chan struct{}), make(chan struct{})
	tools, registry := scriptedAgents(t, func(name string, request int, body string) []any {
		if name == "reader" {
			if request == 1 {
				close(ready)
				<-told
				return messageCall("list", map[string]any{})
			}
			if strings.Contains(body, "agent-message from=") && strings.Contains(body, "config.go moved") && strings.Contains(body, "not from the agent that launched you") {
				return reviewText("reader was told")
			}
			return reviewText("reader was not told")
		}
		switch request {
		case 1:
			<-ready
			return messageCall("list", map[string]any{})
		case 2:
			if !strings.Contains(body, "reader (explore") {
				return reviewText("writer sees nobody")
			}
			return messageCall("tell", map[string]any{"to": "all", "message": "config.go moved"})
		}
		close(told)
		return reviewText("writer finished")
	})
	startAgent(t, tools, registry, "reader")
	startAgent(t, tools, registry, "writer")
	results := reviewEvent(t, registry).Result + reviewEvent(t, registry).Result
	if !strings.Contains(results, "reader was told") || !strings.Contains(results, "writer finished") {
		t.Fatalf("results = %q", results)
	}
}

// Its launcher is blocked on an inline agent and could not read the message.
func TestInlineAgentCannotMessageTheLead(t *testing.T) {
	tools, registry := scriptedAgents(t, func(_ string, request int, body string) []any {
		if request == 1 {
			return messageCall("ask", map[string]any{"to": "lead", "message": "hello", "wait_seconds": 600})
		}
		if strings.Contains(body, "waiting for your final report") {
			return reviewText("refused")
		}
		return reviewText("sent")
	})
	out, err := tools["agent"].Execute(t.Context(), map[string]any{"description": "d", "prompt": "you are inline.", "agent_type": "explore"})
	if err != nil {
		t.Fatal(err)
	}
	if text := out.Content.Text(); !strings.Contains(text, "refused") {
		t.Fatalf("result = %q", text)
	}
	select {
	case ev := <-registry.Events():
		t.Fatalf("unexpected event %+v", ev)
	default:
	}
}

func TestAgentMessageValidation(t *testing.T) {
	registry := task.NewRegistry()
	t.Cleanup(registry.Close)
	block := func(ctx context.Context, _ *task.Task) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	self, err := registry.Launch("self", "explore", block)
	if err != nil {
		t.Fatal(err)
	}
	message := messageTool(registry, self)
	for name, test := range map[string]struct {
		args map[string]any
		want string
	}{
		"no receiver":   {map[string]any{"message": "hi"}, "to is required"},
		"no message":    {map[string]any{"to": "lead"}, "message is required"},
		"itself":        {map[string]any{"to": self.ID, "message": "hi"}, "your own id"},
		"unknown agent": {map[string]any{"to": "nobody", "message": "hi"}, "no running agent with id nobody"},
		"nobody else":   {map[string]any{"to": "all", "message": "hi"}, "no other agent"},
		"too long":      {map[string]any{"to": "lead", "message": strings.Repeat("x", maxMessageLength+1)}, "put the material in a file"},
		"long wait":     {map[string]any{"to": "lead", "message": "hi", "wait_seconds": float64(maxReplyWait + 1)}, "wait_seconds must be"},
	} {
		if _, err := message.Execute(t.Context(), test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", name, err, test.want)
		}
	}
}

// A message that arrives after the structured report lets the agent revise it.
func TestMessageReopensTheReport(t *testing.T) {
	collector, err := newReportCollector(map[string]any{"type": "string"})
	if err != nil {
		t.Fatal(err)
	}
	report := func(value string) error {
		_, err := collector.tool().Execute(t.Context(), map[string]any{"result": value})
		return err
	}
	if err := report("first"); err != nil {
		t.Fatal(err)
	}
	if err := report("again"); err == nil {
		t.Fatal("a second report was accepted without a message")
	}
	collector.reopen()
	if err := report("revised"); err != nil {
		t.Fatal(err)
	}
	if err := report("once more"); err == nil {
		t.Fatal("one message allowed two revisions")
	}
	if got := collector.take(); got != `"revised"` {
		t.Fatalf("report = %s", got)
	}
}
