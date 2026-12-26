package subagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func taskTools(tasks *task.Registry) []tool.Tool {
	return []tool.Tool{
		{
			Name:        "agent_output",
			Description: "List agents, or get status and clipped result by task ID. Avoid polling.",
			Effect:      tool.StaticEffect(tool.EffectReadOnly),
			Hidden:      true,

			Parameters: map[string]any{
				"type": "object",

				"properties": map[string]any{
					"id": map[string]any{"type": "string"},
				},

				"additionalProperties": false,
			},

			Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
				if err := ctx.Err(); err != nil {
					return tool.Result{}, err
				}
				raw, present := args["id"]
				if !present {
					return tool.Text(formatTaskList(tasks)), nil
				}
				id, ok := raw.(string)
				id = strings.TrimSpace(id)
				if !ok || id == "" {
					return tool.Result{}, fmt.Errorf("id must be a non-empty string; omit it to list agents")
				}

				t := tasks.Get(id)
				if t == nil {
					return tool.Result{}, fmt.Errorf("no agent with id %s", id)
				}

				info := t.Info()
				if info.Status == task.StatusRunning {
					out := fmt.Sprintf("%s — still running.", formatTaskLine(info))
					if info.Activity != "" {
						out += fmt.Sprintf(" Currently: %s.", info.Activity)
					}
					return tool.Text(out), nil
				}
				return tool.Text(fmt.Sprintf("%s\n\n%s", formatTaskLine(info), info.Result)), nil
			},
		},
		{
			Name:        "agent_send",
			Description: "Send guidance before the agent's next step, or resume one of the last 50 finished tasks in the background with its context.",
			Effect:      tool.StaticEffect(tool.EffectMutates),

			Parameters: map[string]any{
				"type": "object",

				"properties": map[string]any{
					"id":      map[string]any{"type": "string"},
					"message": map[string]any{"type": "string"},
				},

				"required":             []string{"id", "message"},
				"additionalProperties": false,
			},

			Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
				if err := ctx.Err(); err != nil {
					return tool.Result{}, err
				}
				id, _ := args["id"].(string)
				id = strings.TrimSpace(id)
				if id == "" {
					return tool.Result{}, fmt.Errorf("id is required")
				}
				message, err := validateMessage(args["message"])
				if err != nil {
					return tool.Result{}, err
				}

				t := tasks.Get(id)
				if t == nil {
					return tool.Result{}, fmt.Errorf("no agent with id %s", id)
				}
				resumed, err := t.Send(ctx, message)
				if err != nil {
					return tool.Result{}, err
				}
				if !resumed {
					return tool.Text(fmt.Sprintf("Sent to running agent %s, which reads it before its next step. Its report still arrives as a task notification.", id)), nil
				}
				return tool.Text(fmt.Sprintf("Follow-up sent to background agent %s; it resumed with its prior context. The reply arrives as a task notification — never assume or invent it.", id)), nil
			},
		},
		{
			Name:        "agent_stop",
			Description: "Cancel task. Wait for stopped status. Edits persist.",
			Effect:      tool.StaticEffect(tool.EffectMutates),

			Parameters: map[string]any{
				"type": "object",

				"properties": map[string]any{
					"id": map[string]any{"type": "string"},
				},

				"required":             []string{"id"},
				"additionalProperties": false,
			},

			Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
				if err := ctx.Err(); err != nil {
					return tool.Result{}, err
				}
				id, _ := args["id"].(string)
				id = strings.TrimSpace(id)
				if id == "" {
					return tool.Result{}, fmt.Errorf("id is required")
				}
				if err := tasks.Stop(id); err != nil {
					return tool.Result{}, err
				}
				return tool.Text(fmt.Sprintf("Stop requested for agent %s.", id)), nil
			},
		},
		{
			Name:        "agent_wait",
			Description: "Wait for background results (default all). Messages interrupt. Timeout returns status.",
			Effect:      tool.StaticEffect(tool.EffectReadOnly),
			Timeout:     -1,

			Parameters: map[string]any{
				"type": "object",

				"properties": map[string]any{
					"ids": map[string]any{
						"type":     "array",
						"items":    map[string]any{"type": "string"},
						"minItems": 1,
					},
					"mode": map[string]any{
						"type": "string",
						"enum": []string{"all", "any"},
					},
					"timeout_seconds": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     600,
						"description": "Default 120.",
					},
				},

				"required":             []string{"ids"},
				"additionalProperties": false,
			},

			Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
				if err := ctx.Err(); err != nil {
					return tool.Result{}, err
				}
				rawIDs, ok := args["ids"].([]any)
				if !ok || len(rawIDs) == 0 {
					return tool.Result{}, fmt.Errorf("ids must be a non-empty array of task id strings")
				}
				ids := make([]string, 0, len(rawIDs))
				seen := make(map[string]bool, len(rawIDs))
				for _, raw := range rawIDs {
					s, ok := raw.(string)
					s = strings.TrimSpace(s)
					if !ok || s == "" {
						return tool.Result{}, fmt.Errorf("each entry in ids must be a non-empty string")
					}
					if !seen[s] {
						seen[s] = true
						ids = append(ids, s)
					}
				}

				waitAll := true
				if rawMode, present := args["mode"]; present {
					m, ok := rawMode.(string)
					if !ok {
						return tool.Result{}, fmt.Errorf("mode must be \"all\" or \"any\"")
					}
					switch strings.ToLower(strings.TrimSpace(m)) {
					case "all", "":
						waitAll = true
					case "any":
						waitAll = false
					default:
						return tool.Result{}, fmt.Errorf("unknown mode %q (use \"all\" or \"any\")", m)
					}
				}

				timeoutSec := 120
				if rawTimeout, hasTimeout := tool.IntArg(args, "timeout_seconds"); hasTimeout {
					if rawTimeout < 1 || rawTimeout > 600 {
						return tool.Result{}, fmt.Errorf("timeout_seconds must be between 1 and 600")
					}
					timeoutSec = rawTimeout
				}

				waitCtx, cancel := tool.UntilUserInput(ctx)
				defer cancel()
				result, err := tasks.Wait(waitCtx, ids, waitAll, time.Duration(timeoutSec)*time.Second)
				if errors.Is(err, context.Canceled) && ctx.Err() == nil && context.Cause(waitCtx) == tool.ErrUserInput {
					return tool.Text("Stopped waiting because the user sent a new message; handle it first. Agents notify you when they finish, and you can wait for them again."), nil
				}
				if err != nil {
					return tool.Result{}, err
				}

				var b strings.Builder
				for _, message := range result.Messages {
					fmt.Fprintf(&b, "Message from agent %s (%s), which keeps running. Answer with agent_send if it needs an answer, then wait again:\n\n%s\n\n---\n\n", message.ID, message.Description, message.Result)
				}
				if result.TimedOut {
					fmt.Fprintf(&b, "Timed out after %ds waiting for agents; some are still running:\n\n", timeoutSec)
				}
				for i, info := range result.Infos {
					if i > 0 {
						b.WriteString("\n\n---\n\n")
					}
					if info.Status == task.StatusRunning {
						line := fmt.Sprintf("%s — still running.", formatTaskLine(info))
						if info.Activity != "" {
							line += fmt.Sprintf(" Currently: %s.", info.Activity)
						}
						b.WriteString(line)
						continue
					}
					fmt.Fprintf(&b, "%s\n\n%s", formatTaskLine(info), info.Result)
				}
				return tool.Text(b.String()), nil
			},
		},
	}
}

func formatTaskList(tasks *task.Registry) string {
	list := tasks.List()
	if len(list) == 0 {
		return "No tracked agents in this session."
	}

	var b strings.Builder
	for _, t := range list {
		info := t.Info()
		line := formatTaskLine(info)
		if info.Status == task.StatusRunning && info.Activity != "" {
			line += " — " + info.Activity
		}
		fmt.Fprintf(&b, "%s\n", line)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatTaskLine(t task.Info) string {
	return fmt.Sprintf("%s [%s] %s (%s, %s)", t.ID, t.Status, t.Description, t.AgentType, t.Elapsed.Round(time.Second))
}
