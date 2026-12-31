package harness

import (
	"context"
	"slices"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// ExecuteHostTool runs one tool for a host whose model loop and transcript
// live in another agent. The caller authorizes the call. Reuse the normal
// executor for deadlines, call context, panic recovery and result limits
// without exposing any of the built-in agent's tools or session state.
func ExecuteHostTool(ctx context.Context, call ToolCall, item tool.Tool) tool.Result {
	a := &Agent{Config: &Config{}}
	return a.executeSingleToolCall(ctx, call, []tool.Tool{item})
}

func (a *Agent) pinTools() {
	if !a.PinTools {
		return
	}
	var tools []tool.Tool
	if a.Tools != nil {
		tools = slices.Clone(a.Tools())
	}
	a.queueMu.Lock()
	a.turnTools, a.toolsPinned = tools, true
	a.queueMu.Unlock()
}

// AvailableTools returns the active catalog with current host policy applied.
// With PinTools, catalog changes become visible on the next turn, while policy
// changes remain visible at every request boundary. Callbacks must not mutate
// tool definitions after publishing them.
func (a *Agent) AvailableTools() []tool.Tool {
	a.queueMu.Lock()
	tools, pinned := slices.Clone(a.turnTools), a.toolsPinned
	a.queueMu.Unlock()
	if !pinned && a.Tools != nil {
		tools = slices.Clone(a.Tools())
	}
	if a.FilterTools != nil {
		tools = a.FilterTools(tools)
	}
	return tools
}
