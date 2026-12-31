package hostmcp

import (
	"context"
	"encoding/json"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Some agents (including Pi) discover MCP tools just once, before the host
// even has a chat. Keep the MCP surface stable and look up the chat's actual
// tools at call time. Neither call accepts a session or target selector.
func Server(list func() []tool.Tool, call func(context.Context, string, json.RawMessage) tool.Result) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: Name, Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_tools", Description: "List the tools shared with this Wingman chat for the current turn and their input schemas. Check before using call_tool.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		defs := []mcp.Tool{}
		for _, t := range list() {
			defs = append(defs, mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: t.Parameters})
		}
		data, err := json.Marshal(defs)
		if err != nil {
			return nil, nil, err
		}
		return result(tool.Text(string(data))), nil, nil
	})
	type input struct {
		Name      string         `json:"name" jsonschema:"Tool name from list_tools"`
		Arguments map[string]any `json:"arguments" jsonschema:"Object matching the tool's inputSchema"`
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: "call_tool", Description: "Call one tool shared with this Wingman chat, such as browser or computer. Use list_tools to get the current schemas.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
		// Use the typed input above for MCP schema validation. Forward the
		// original JSON to AHP so large IDs and the caller's key order survive.
		var raw struct{ Arguments json.RawMessage }
		if err := json.Unmarshal(req.Params.Arguments, &raw); err != nil {
			return nil, nil, err
		}
		return result(call(ctx, in.Name, raw.Arguments)), nil, nil
	})
	return s
}

// Only the content is model-visible. In particular, keep the computer
// target's history metadata in the host.
func result(r tool.Result) *mcp.CallToolResult {
	out := &mcp.CallToolResult{IsError: r.IsError, Content: []mcp.Content{}}
	for _, b := range r.Content {
		switch {
		case b.Text != nil:
			out.Content = append(out.Content, &mcp.TextContent{Text: *b.Text})
		case b.Image != nil:
			out.Content = append(out.Content, &mcp.ImageContent{MIMEType: b.Image.MIMEType, Data: b.Image.Data})
		}
	}
	return out
}
