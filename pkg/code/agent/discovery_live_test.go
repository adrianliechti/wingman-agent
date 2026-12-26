package agent

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
)

// Opt in with WINGMAN_URL and WINGMAN_LIVE_TOOL_MODELS (comma-separated
// model IDs with optional @effort). The chat and MCP answers are unique to
// each run. Check successful execution as well as the final answer.
func TestLiveToolDiscovery(t *testing.T) {
	models := strings.FieldsFunc(os.Getenv("WINGMAN_LIVE_TOOL_MODELS"), func(r rune) bool { return r == ',' })
	if len(models) == 0 {
		t.Skip("set WINGMAN_LIVE_TOOL_MODELS to run real inference")
	}
	if os.Getenv("WINGMAN_URL") == "" {
		t.Fatal("set WINGMAN_URL explicitly for live tool tests")
	}
	for _, spec := range models {
		model, effort, _ := strings.Cut(strings.TrimSpace(spec), "@")
		t.Run(model, func(t *testing.T) {
			for _, tc := range []struct {
				name, prompt string
				want         []string
			}{
				{"history", "Find the other project chat about Cedar. Read its last exchange and report the handoff label verbatim. Use project chat history only.", []string{"chat_list", "chat_read"}},
				{"schedules", "Check this chat's scheduled tasks using its scheduling facility. Return EMPTY if none exist. Do not make any changes.", []string{"schedule"}},
				{"mcp", "Use the connected Warehouse MCP server to look up the packing label for parcel 174. Return the label verbatim.", []string{"warehouse_packing_label"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
					defer cancel()
					ws := newOptionsTestWorkspace(t)
					label := rand.Text()[:12]
					if tc.name == "mcp" {
						attachDiscoveryServer(t, ws, label)
					}
					t.Setenv("WINGMAN_MODEL", model)
					cfg, err := DefaultConfig()
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = cfg.Telemetry.Shutdown(context.Background()) })
					cfg.MaxTurns = 10
					a := New(ws, cfg, nil)
					t.Cleanup(func() { _ = a.Close() })
					id, err := a.NewSession(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if effort != "" {
						if err := a.SetEffort(ctx, id, effort); err != nil {
							t.Fatal(err)
						}
					}
					switch tc.name {
					case "history":
						saveChat(t, a, "11111111-aaaa",
							chatMessage(harness.RoleUser, "Cedar deployment"),
							chatMessage(harness.RoleAssistant, "The package is ready."),
							chatMessage(harness.RoleUser, "What's the handoff label?"),
							chatMessage(harness.RoleAssistant, label))
						saveChat(t, a, "22222222-bbbb", chatMessage(harness.RoleUser, "Maple deployment"), chatMessage(harness.RoleAssistant, rand.Text()[:12]))
					case "schedules":
						// Plan permits listing and rejects schedule mutations.
						if err := a.SetMode(ctx, id, "plan"); err != nil {
							t.Fatal(err)
						}
						label = "EMPTY"
					}
					start := time.Now()
					stream, err := a.Send(ctx, id, []harness.Content{{Text: tc.prompt}})
					if err != nil {
						t.Fatal(err)
					}
					for _, err := range stream {
						if err != nil {
							t.Fatal(err)
						}
					}
					var reply string
					var success []string
					for _, msg := range a.Messages(id) {
						for _, part := range msg.Content {
							if msg.Role == harness.RoleAssistant && part.Text != "" && !msg.Hidden {
								reply = part.Text
							}
							if r := part.ToolResult; r != nil && !r.IsError {
								success = append(success, r.Name)
							}
						}
					}
					usage := a.Usage(id)
					t.Logf("DISCOVERY model=%s effort=%s case=%s ms=%d input=%d cached=%d output=%d tools=%s", model, effort, tc.name, time.Since(start).Milliseconds(), usage.InputTokens, usage.CacheReadInputTokens, usage.OutputTokens, strings.Join(success, ","))
					for _, name := range tc.want {
						if !slices.Contains(success, name) {
							t.Errorf("missing successful %s call", name)
						}
					}
					if !strings.Contains(reply, label) {
						t.Error("final reply did not contain the expected answer")
					}
				})
			}
		})
	}
}

// Exercise the real MCP catalog and transport. Nearby, similarly named
// tools make discovery more representative than a single obvious choice.
func attachDiscoveryServer(t *testing.T, ws *code.Workspace, label string) {
	t.Helper()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "warehouse", Version: "1.0.0"}, nil)
	for _, field := range []string{"weight", "carrier", "tracking_status", "destination", "arrival_date", "packing_label", "shelf", "origin", "volume", "insurance", "pickup_date", "freight_class"} {
		sdkmcp.AddTool(server, &sdkmcp.Tool{Name: field, Description: "Get the " + strings.ReplaceAll(field, "_", " ") + " for a warehouse parcel.", Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true}},
			func(_ context.Context, _ *sdkmcp.CallToolRequest, args struct {
				Parcel int `json:"parcel"`
			}) (*sdkmcp.CallToolResult, any, error) {
				if args.Parcel != 174 {
					return nil, nil, fmt.Errorf("unknown parcel")
				}
				value := "unavailable"
				if field == "packing_label" {
					value = label
				}
				return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: value}}}, nil, nil
			})
	}
	clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.MCP = mcp.NewManager(&mcp.Config{})
	ws.MCP.AddSession("warehouse", client)
	if err := ws.InitMCP(t.Context()); err != nil {
		t.Fatal(err)
	}
}
