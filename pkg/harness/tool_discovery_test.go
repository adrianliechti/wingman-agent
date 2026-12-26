package harness

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestDiscoveryUsesOnlyVisibleCallsAndPermittedTools(t *testing.T) {
	r := request{tools: []tool.Tool{
		{Name: "read"},
		{Name: "agent", DeferGroup: "delegation"},
		{Name: "agent_wait", DeferGroup: "delegation"},
		{Name: "chat_list", DeferGroup: "chat"},
	}}
	check := func(want ...string) {
		t.Helper()
		var declarations []struct {
			Name      string
			Type      string
			Deferred  bool `json:"defer_loading"`
			Execution string
		}
		if err := json.Unmarshal(r.encodedTools(), &declarations); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range declarations {
			if d.Type == "tool_search" {
				got = append(got, d.Execution+" search")
			} else if d.Deferred {
				got = append(got, "defer "+d.Name)
			} else {
				got = append(got, d.Name)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("declarations %v, want %v", got, want)
		}
	}
	call := func(name string) Message {
		return Message{Role: RoleAssistant, Content: []Content{{ToolCall: &ToolCall{Name: name}}}}
	}
	check("read", "defer agent", "defer agent_wait", "defer chat_list", "server search")
	r.messages = []Message{call("agent")}
	check("read", "agent", "agent_wait", "defer chat_list", "server search")
	r.messages = append(r.messages, call("chat_list"))
	check("read", "agent", "agent_wait", "chat_list")
	r.messages = []Message{call("deleted"), {Role: RoleUser, Content: []Content{{Text: "agent"}}}}
	check("read", "defer agent", "defer agent_wait", "defer chat_list", "server search")
	r.tools = r.tools[:1]
	check("read")
}
