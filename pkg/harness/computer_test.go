package harness

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

const computerCall = `{"type":"computer_call","id":"cu_1","call_id":"call_1","status":"completed","actions":[{"type":"click","x":8,"y":5,"button":"left"},{"type":"type","text":"abc"}],"pending_safety_checks":[]}`

func TestComputerDeclarationAndReplay(t *testing.T) {
	client := streamingTestClient(func(r *http.Request) string {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Tools        []map[string]any
			Instructions string
		}
		if err := json.Unmarshal(body, &req); err != nil || len(req.Tools) != 1 || req.Tools[0]["type"] != "computer" || len(req.Tools[0]) != 1 || !strings.Contains(req.Instructions, "take a screenshot") {
			t.Errorf("unexpected declaration: %s", body)
		}
		return fmt.Sprintf("data: {\"type\":\"response.output_item.done\",\"item\":%s}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"output\":[%s]}}\n\n", computerCall, computerCall)
	})
	req := &request{
		tools:        []tool.Tool{{Name: "computer", NativeComputer: true, Description: "take a screenshot"}},
		onOutputItem: func([]Message) error { t.Fatal("computer call dispatched before final safety checks"); return nil },
	}
	resp, err := (&Config{client: &client}).complete(t.Context(), req, func(Message, error) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	calls := extractToolCalls(resp.messages)
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Kind != "computer" || calls[0].Name != "computer" || calls[0].Args != computerCall {
		t.Fatalf("unexpected calls: %+v", calls)
	}
	call := calls[0]
	img := imageContentFixture(t)
	items := toInput([]Message{toolCallMessage(call), toolResultMessage(call, tool.Result{Content: img})})
	if len(items) != 2 || items[0].OfComputerCall == nil || items[1].OfComputerCallOutput == nil {
		t.Fatalf("computer pair was lost: %#v", items)
	}
	wire, err := json.Marshal(items)
	if err != nil || !strings.Contains(string(wire), computerCall) || !strings.Contains(string(wire), `"type":"computer_call_output"`) || !strings.Contains(string(wire), `"type":"computer_screenshot"`) || !strings.Contains(string(wire), `"detail":"original"`) || !strings.Contains(string(wire), img[0].Image.DataURL()) || strings.Count(string(wire), `"call_id":"call_1"`) != 2 {
		t.Fatalf("unexpected replay %s: %v", wire, err)
	}
	replay := toMessages(items)
	if len(replay) != 2 || replay[1].Content[0].ToolResult.Content[0].Image.DataURL() != img[0].Image.DataURL() {
		t.Fatal("screenshot lost during replay")
	}

	denied := toInput([]Message{toolCallMessage(call), toolResultMessage(call, tool.Error("declined"))})
	if denied[0].OfFunctionCall == nil || denied[1].OfFunctionCallOutput == nil || denied[1].OfFunctionCallOutput.Output.OfString.Value != "declined" {
		t.Fatal("failed call should replay the error, never a synthetic screenshot")
	}
}

func TestComputerStreamStopsBeforeDispatch(t *testing.T) {
	pending := strings.Replace(computerCall, `"pending_safety_checks":[]`, `"pending_safety_checks":[{"id":"check"}]`, 1)
	unfinished := strings.Replace(computerCall, `"completed"`, `"in_progress"`, 1)
	function := `{"type":"function_call","name":"computer","arguments":"{}","call_id":"call_1","status":"completed"}`
	for _, tc := range []struct {
		name, done, final, event, want string
		noTool                         bool
	}{
		{"checks in final", computerCall, pending, "completed", "safety check", false},
		{"checks in item", pending, computerCall, "completed", "safety check", false},
		{"unfinished", computerCall, unfinished, "completed", "unfinished", false},
		{"cutoff", computerCall, computerCall, "incomplete", "incomplete", false},
		{"dropped call", computerCall, "", "completed", "incomplete", false},
		{"wrong tool", function, function, "completed", "expected a native", false},
		{"unshared", computerCall, computerCall, "completed", "without a shared", true},
		{"unshared function", function, function, "completed", "without a shared", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := streamingTestClient(func(*http.Request) string {
				return fmt.Sprintf("data: {\"type\":\"response.output_item.done\",\"item\":%s}\n\ndata: {\"type\":\"response.%s\",\"response\":{\"output\":[%s]}}\n\n", tc.done, tc.event, tc.final)
			})
			req := &request{onOutputItem: func([]Message) error { t.Fatal("early input"); return nil }}
			if !tc.noTool {
				req.tools = []tool.Tool{{Name: "computer", NativeComputer: true}}
			}
			_, err := (&Config{client: &client}).complete(t.Context(), req, func(Message, error) bool { return true })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestComputerFunctionRemainsAnOrdinaryTool(t *testing.T) {
	ts := toTools([]tool.Tool{{Name: "computer", Parameters: map[string]any{"type": "object"}}})
	if len(ts) != 1 || ts[0].OfFunction == nil || ts[0].OfComputer != nil {
		t.Fatalf("function upgraded to native: %#v", ts)
	}
	call := ToolCall{ID: "call_1", Name: "computer", Args: `{"actions":[{"type":"screenshot"}]}`}
	items := toInput([]Message{toolCallMessage(call), toolResultMessage(call, tool.Result{Content: imageContentFixture(t)})})
	if items[0].OfFunctionCall == nil || items[1].OfFunctionCallOutput == nil {
		t.Fatal("function output must keep its own wire format")
	}
	if got := items[1].OfFunctionCallOutput.Output.OfResponseFunctionCallOutputItemArray[0].OfInputImage.Detail; got != "original" {
		t.Fatalf("computer screenshot detail = %q", got)
	}
}
