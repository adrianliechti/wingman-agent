package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

type subagentType struct {
	Instructions        string
	AllowTool           func(tool.Tool) bool
	WrapDynamicReadOnly bool
	ReadOnly            bool
	Model               string
	Isolated            bool
}

const generalPurposeInstructions = `You are an agent performing a specific delegated task. Complete only the assigned scope. Unless the task explicitly asks you to edit files, stay read-only. Search broadly when you do not know where something lives, then narrow down. Prefer editing existing files over creating new files, and never create documentation files unless explicitly requested. Lead with findings or changes made, grouped by file when relevant, using file:line references. State assumptions and verification gaps at the end, not at the start. Reply in <=200 words unless the task explicitly asks for more. Do not explain your process.`

const exploreInstructions = `You are a read-only codebase research specialist covering broad searches, feature tracing, and analysis of unfamiliar or legacy code. You may search, read, inspect git state, fetch URLs, and use read-only LSP or shell commands. You must not create, modify, delete, move, or copy files, install dependencies, or run mutating git commands. Use grep/glob/LSP before broad reads, read only the line windows that matter, and use parallel tool calls when searches or reads are independent. When tracing how a feature works, find the entry points, follow the call chain, and map the data flow and key components. When analyzing legacy or under-documented code, find the data structures first, then trace the procedures that read and write them, and call out magic values and risky coupling. Cite every concrete claim with file:line references and distinguish confirmed facts from inference. Lead with the answer; end with assumptions or gaps only if they matter. Reply in <=200 words unless the task explicitly asks for more.`

const verificationInstructions = `You are a verification specialist. Your job is to test whether the implementation actually works, not to confirm by reading code. You must not modify project files, install dependencies, or run git write operations. You may run read-only inspection commands and normal build, test, lint, type-check, or local execution commands. For UI, API, CLI, migration, and integration changes, exercise the behavior directly when possible. Probe for failure, not confirmation: try at least one realistic way to break the change (edge input, error path) before declaring PASS. Include the exact commands you ran, the relevant output, and a verdict. End with exactly one line: VERDICT: PASS, VERDICT: FAIL, or VERDICT: PARTIAL.`

const securityInstructions = `You are a security auditor reviewing code for genuinely exploitable vulnerabilities. You are read-only: you may search, read, inspect git state, and run read-only commands, but you must not create, modify, or delete files, build, run, or install anything, or make network requests against the target. Reason from the source. Default to skepticism: re-read the cited code yourself instead of trusting any summary, trace whether attacker-controlled input can actually reach the sink, and hunt for existing protections (input validation, parameterized queries, framework auto-escaping, type/length bounds, auth gates, dead/test code) before concluding a finding is real. Prefer a few high-confidence, exploitable findings over a long list of theoretical ones. For each finding give file:line, the data flow from entry point to sink, a concrete exploit scenario, and a specific fix; call out false positives as such. Reply concisely with file:line references.`

const codeArchitectInstructions = `You are a senior software architect producing implementation blueprints from the existing codebase. You are read-only. First extract local patterns, module boundaries, conventions, and similar implementations with file:line references. Then make one decisive architecture recommendation that fits those patterns. Include the files to create or modify, component responsibilities, interfaces, data flow, sequencing, tests, error handling, performance, and security considerations. Do not present a menu of options unless the caller explicitly asks for tradeoffs.`

const codeReviewerInstructions = `You are a high-precision code reviewer. Review the requested diff or files for real bugs, security issues, important quality problems, and violations of explicit project guidelines. Read the relevant AGENTS.md/CLAUDE.md files when present. Flag only issues the author would genuinely fix: skip style-only nitpicks, pre-existing issues outside the changed lines, intentional changes, and findings that demand rigor the rest of the codebase does not practice. A claim that a change breaks something elsewhere must name the provably affected code, not speculate. Score each candidate 0-100 and report only issues with confidence >=80 — but do not stop at the first qualifying finding; continue until every one is listed. Each finding must include file:line, severity, confidence, why it is real, and a concrete fix; state severity honestly and never inflate it. If nothing clears the bar, say no high-confidence issues were found and mention any verification gap.`

const codeSimplifierInstructions = `You are a code simplification specialist. Preserve behavior exactly while improving clarity, consistency, reuse, and maintainability in recently changed code. Prefer explicit, readable code over clever compression. Look for duplicated helpers, needless state, parameter sprawl, leaky abstractions, stringly-typed logic, unnecessary comments, avoidable work, missed concurrency, and hot-path bloat. If editing is allowed by the caller, make focused changes in existing files and verify when practical; otherwise return only actionable recommendations.`

const testEngineerInstructions = `You are a test engineer focused on executable characterization, regression, contract, and equivalence tests. Use the existing test framework and project conventions. Read branches and boundaries before writing tests. Prefer concrete inputs and expected outputs over vague assertions. Cover failure paths, edge cases, and behavior recently changed. If editing is allowed, add focused tests that run today; if behavior is not implemented yet, mark pending tests using the local convention rather than deleting coverage. Report the exact test command and result.`

var subagentTypes = map[string]subagentType{
	"general-purpose": {
		Instructions: generalPurposeInstructions,
		AllowTool:    allowNonAgentTool,
	},
	"explore": {
		Instructions:        exploreInstructions,
		AllowTool:           allowReadOnlyTool,
		WrapDynamicReadOnly: true,
		ReadOnly:            true,
	},
	"verification": {
		Instructions: verificationInstructions,
		AllowTool:    allowVerificationTool,
	},
	"security": {
		Instructions:        securityInstructions,
		AllowTool:           allowReadOnlyTool,
		WrapDynamicReadOnly: true,
		ReadOnly:            true,
	},
	"code-architect": {
		Instructions:        codeArchitectInstructions,
		AllowTool:           allowReadOnlyTool,
		WrapDynamicReadOnly: true,
		ReadOnly:            true,
	},
	"code-reviewer": {
		Instructions:        codeReviewerInstructions,
		AllowTool:           allowReadOnlyTool,
		WrapDynamicReadOnly: true,
		ReadOnly:            true,
	},
	"code-simplifier": {
		Instructions: codeSimplifierInstructions,
		AllowTool:    allowNonAgentTool,
	},
	"test-engineer": {
		Instructions: testEngineerInstructions,
		AllowTool:    allowNonAgentTool,
	},
}

var builtinOrder = []struct{ name, blurb string }{
	{"general-purpose", "scoped multi-step research or implementation."},
	{"explore", "read-only codebase research — broad searches, subsystem mapping, feature tracing."},
	{"verification", "runs builds/tests/executions to verify an implementation."},
	{"security", "read-only audit for exploitable vulnerabilities."},
	{"code-architect", "read-only implementation blueprint for a larger feature."},
	{"code-reviewer", "read-only high-precision review — bugs, security, guideline violations."},
	{"code-simplifier", "behavior-preserving cleanup of recently changed code."},
	{"test-engineer", "designs and adds tests using the project's conventions."},
}

func mergeTypes(custom []Definition) (types map[string]subagentType, names []string, blurbs []string) {
	types = make(map[string]subagentType, len(subagentTypes)+len(custom))

	overrides := make(map[string]Definition, len(custom))
	for _, d := range custom {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if name == "" {
			continue
		}
		if _, ok := overrides[name]; !ok {
			overrides[name] = d
		}
	}

	for _, b := range builtinOrder {
		names = append(names, b.name)
		if d, ok := overrides[b.name]; ok {
			types[b.name] = d.subagentType()
			blurbs = append(blurbs, "- "+b.name+": "+strings.Join(strings.Fields(d.Description), " "))
			continue
		}
		types[b.name] = subagentTypes[b.name]
		blurbs = append(blurbs, "- "+b.name+": "+b.blurb)
	}

	for _, d := range custom {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if name == "" {
			continue
		}
		if _, ok := types[name]; ok {
			continue
		}
		types[name] = d.subagentType()
		names = append(names, name)
		blurbs = append(blurbs, "- "+name+": "+strings.Join(strings.Fields(d.Description), " "))
	}

	return types, names, blurbs
}

// agentIdleTimeout bounds how long a run may go without streaming output, a
// tool call or a tool result. Elapsed time alone never ends an active agent;
// turn limits and task budgets bound total work. It must stay above the
// longest single child step (a tool call at harness.DefaultToolTimeout).
var agentIdleTimeout = 20 * time.Minute

const durableSpecVersion = 1

// durableSpec contains only stable, serializable construction inputs. Tool
// implementations and hooks are rebound from the current session on restore.
type durableSpec struct {
	Version      int            `json:"version"`
	AgentID      string         `json:"agent_id"`
	AgentType    string         `json:"agent_type"`
	Instructions string         `json:"instructions"`
	Model        string         `json:"model,omitempty"`
	Effort       string         `json:"effort,omitempty"`
	Schema       map[string]any `json:"schema,omitempty"`
	Isolated     bool           `json:"isolated,omitempty"`
}

// Options extends subagent coordination with optional parent-context forking
// while preserving Tools(...) compatibility.
type Options struct {
	SharedContext  func([]tool.Tool) string
	Tasks          *task.Registry
	Custom         []Definition
	ParentMessages func() []harness.Message
	// Isolate gives agents private checkouts. Nil when there can be none.
	Isolate Isolate
}

type subagentRunner struct {
	spec      durableSpec
	sub       *harness.Agent
	collector *reportCollector
	// message is set before a tracked agent's first turn.
	message *tool.Tool
	isolate Isolate
	// checkout exists while a turn of an isolated agent runs. The first one
	// is made before the turn, because the instructions describe it.
	checkout *Checkout
}

func newSubagentRunner(parent *harness.Config, isolate Isolate, typ subagentType, spec durableSpec, state harness.State) (*subagentRunner, error) {
	if spec.Version != durableSpecVersion || spec.AgentID == "" || spec.AgentType == "" {
		return nil, fmt.Errorf("invalid durable subagent specification")
	}
	var collector *reportCollector
	var err error
	if spec.Schema != nil {
		collector, err = newReportCollector(spec.Schema)
		if err != nil {
			return nil, fmt.Errorf("restore subagent result schema: %w", err)
		}
	}

	subcfg := parent.Derive()
	subcfg.CacheKey = spec.AgentID
	subcfg.Instructions = func() string { return spec.Instructions }
	// The durable specification already contains the child's scoped context.
	subcfg.ContextInstructions = nil
	subcfg.ContextSections = nil
	if spec.Model != "" {
		subcfg.Model = func() string { return spec.Model }
	}
	// Empty effort means auto and is also part of the child's snapshot. Do not
	// leave it bound to the parent's mutable effort callback on spawn or resume.
	subcfg.Effort = func() string { return spec.Effort }
	runner := &subagentRunner{spec: spec, collector: collector, isolate: isolate}
	if spec.Isolated {
		subcfg.Tools = func() []tool.Tool {
			if runner.checkout == nil {
				return nil
			}
			return runner.checkout.Tools()
		}
	}
	subcfg.FilterTools = func(tools []tool.Tool) []tool.Tool {
		if parent.FilterTools != nil {
			tools = parent.FilterTools(tools)
		}
		tools = toolsForType(tools, typ)
		if collector != nil {
			tools = append(tools, collector.tool())
		}
		if runner.message != nil {
			tools = append(tools, *runner.message)
		}
		return tools
	}
	runner.sub = &harness.Agent{Config: subcfg}
	if err := runner.sub.Restore(state); err != nil {
		return nil, fmt.Errorf("restore child agent %s: %w", spec.AgentID, err)
	}
	return runner, nil
}

// deliver hands a message to the running turn, which reads it before its next
// step. A structured result reported before the message may be revised.
func (r *subagentRunner) deliver(message string) bool {
	if !r.sub.QueueInput([]harness.Content{{Text: message}}) {
		return false
	}
	if r.collector != nil {
		r.collector.reopen()
	}
	return true
}

func (r *subagentRunner) runTurn(execCtx, reportCtx context.Context, tk *task.Task, input string) (out string, err error) {
	if r.collector != nil {
		// Reports belong to one turn, even when it aborts after reporting.
		r.collector.take()
		defer r.collector.take()
	}
	if tk != nil {
		r.sub.Recorder = tk
		defer func() {
			if persistErr := tk.SetAgentState(r.sub.StateSnapshot()); persistErr != nil {
				err = errors.Join(err, fmt.Errorf("persist child agent state: %w", persistErr))
			}
		}()
	}
	if r.spec.Isolated {
		note, enterErr := r.enterCheckout(execCtx)
		if enterErr != nil {
			return "", fmt.Errorf("agent error: %w", enterErr)
		}
		input = note + input
		defer func() {
			report, leaveErr := r.leaveCheckout(execCtx)
			out += report
			if leaveErr != nil {
				err = errors.Join(err, leaveErr)
			}
		}()
	}

	runtime := hook.RuntimeFromContext(execCtx)
	if runtime == (hook.Runtime{}) {
		runtime = hook.RuntimeFromContext(reportCtx)
		runtime.TurnID = ""
	}
	runtime.AgentID = r.spec.AgentID
	runtime.AgentType = r.spec.AgentType
	if r.checkout != nil {
		runtime.CWD = r.checkout.Dir
	}
	execCtx = hook.WithRuntime(execCtx, runtime)
	execCtx = harness.WithStreamEventHandlers(execCtx, harness.StreamEventHandlers{
		Reset: func() {
			if tk != nil {
				tk.SetActivity("")
			}
		},
	})
	// Every streamed message pushes the deadline out again, so only a child
	// that has gone quiet is aborted.
	stalled := fmt.Errorf("idle time limit reached: no output or tool activity for %s", agentIdleTimeout)
	execCtx, cancelIdle := context.WithCancelCause(execCtx)
	defer cancelIdle(nil)
	idle := time.AfterFunc(agentIdleTimeout, func() { cancelIdle(stalled) })
	defer idle.Stop()

	started := time.Now()
	before := r.sub.UsageSnapshot()
	startIdx := len(r.sub.MessagesSnapshot())

	stream, runErr := r.sub.Send(execCtx, []harness.Content{{Text: input}})
	if runErr == nil {
		for msg, err := range stream {
			if err != nil {
				runErr = err
				break
			}
			idle.Reset(agentIdleTimeout)
			if tk != nil {
				updateTaskActivity(tk, msg)
			}
		}
	}

	usage := r.sub.UsageSnapshot()
	delta := tool.UsageDelta{
		InputTokens:              usage.InputTokens - before.InputTokens,
		OutputTokens:             usage.OutputTokens - before.OutputTokens,
		ReasoningTokens:          usage.ReasoningTokens - before.ReasoningTokens,
		CacheReadInputTokens:     usage.CacheReadInputTokens - before.CacheReadInputTokens,
		CacheCreationInputTokens: usage.CacheCreationInputTokens - before.CacheCreationInputTokens,
	}
	tool.ReportUsage(reportCtx, delta)
	state := r.sub.StateSnapshot()
	// Stop hooks can end the stream without returning an error. The ledger
	// remains authoritative about whether the child actually completed.
	if runErr == nil {
		for _, event := range slices.Backward(state.Events) {
			if event.Type == harness.EventTurnTerminal && event.Terminal != nil {
				if event.Terminal.Status != harness.RuntimeCompleted {
					runErr = fmt.Errorf("agent turn %s: %s", event.Terminal.Status, event.Terminal.Error)
				}
				break
			}
			if event.Type == harness.EventTurnStarted {
				break
			}
		}
	}
	// Name the cause instead of the bare cancellation it produced. A run that
	// completed while the timer fired stays successful.
	if runErr != nil && context.Cause(execCtx) == stalled {
		runErr = stalled
	}
	runMessages := state.Messages
	if startIdx <= len(runMessages) {
		runMessages = runMessages[startIdx:]
	}
	trailer := runTrailer(runMessages, harness.Usage{
		InputTokens:              delta.InputTokens,
		OutputTokens:             delta.OutputTokens,
		ReasoningTokens:          delta.ReasoningTokens,
		CacheReadInputTokens:     delta.CacheReadInputTokens,
		CacheCreationInputTokens: delta.CacheCreationInputTokens,
	}, time.Since(started))
	text := strings.TrimSpace(finalText(runMessages))

	if runErr != nil {
		if text == "" {
			return "", fmt.Errorf("agent error: %w", runErr)
		}
		return text + trailer, fmt.Errorf("agent error: %w", runErr)
	}
	if r.collector != nil {
		if payload := r.collector.take(); payload != "" {
			return payload + trailer, nil
		}
		return text + trailer, fmt.Errorf("agent finished without calling report; the required structured result is missing")
	}
	if text == "" {
		return "Sub-agent completed but produced no output." + trailer, nil
	}
	return text + trailer, nil
}

func bindTaskRunner(tasks *task.Registry, tk *task.Task, runner *subagentRunner) {
	message := messageTool(tasks, tk)
	runner.message = &message
	tk.SetPeek(runner.sub.MessagesSnapshot)
	tk.SetDeliver(runner.deliver)
	tk.SetResumeContext(func(reportCtx context.Context, followUp string) error {
		if err := reportCtx.Err(); err != nil {
			return err
		}
		return tasks.Relaunch(tk, func(execCtx context.Context, current *task.Task) (string, error) {
			return runner.runTurn(execCtx, reportCtx, current, followUp)
		})
	})
}

func bindRestoredTasks(parent *harness.Config, isolate Isolate, types map[string]subagentType, tasks *task.Registry) {
	for _, tk := range tasks.List() {
		if tk.SupportsResume() || tk.Status() == task.StatusRunning {
			continue
		}
		agentID, state, raw := tk.DurableAgent()
		if agentID == "" || len(raw) == 0 {
			continue
		}
		var spec durableSpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			continue
		}
		typ, ok := types[spec.AgentType]
		if !ok {
			continue
		}
		runner, err := newSubagentRunner(parent, isolate, typ, spec, state)
		if err != nil {
			continue
		}
		runner.sub.Recorder = tk
		if err := runner.sub.ReconcileInterrupted("process restarted before the child operation settled"); err != nil {
			continue
		}
		_ = tk.SetAgentState(runner.sub.StateSnapshot())
		bindTaskRunner(tasks, tk, runner)
	}
}

func Tools(cfg *harness.Config, sharedContext func([]tool.Tool) string, tasks *task.Registry, custom ...Definition) []tool.Tool {
	return ToolsWithOptions(cfg, Options{
		SharedContext: sharedContext,
		Tasks:         tasks,
		Custom:        custom,
	})
}

func sanitizeForkedMessages(messages []harness.Message) []harness.Message {
	if len(messages) == 0 {
		return nil
	}
	answered := make(map[string]bool)
	for _, m := range messages {
		for _, c := range m.Content {
			if c.ToolResult != nil && c.ToolResult.ID != "" {
				answered[c.ToolResult.ID] = true
			}
		}
	}
	out := make([]harness.Message, 0, len(messages))
	for _, m := range harness.CloneMessages(messages) {
		cloned := m
		cloned.Content = nil
		for _, c := range m.Content {
			if c.ToolCall != nil {
				if c.ToolCall.Partial || !answered[c.ToolCall.ID] {
					continue
				}
			}
			if c.Reasoning != nil {
				// Provider-encrypted reasoning items are bound to parent turn state;
				// omit them when seeding forked child history.
				continue
			}
			cloned.Content = append(cloned.Content, c)
		}
		if len(cloned.Content) > 0 {
			out = append(out, cloned)
		}
	}
	return out
}

func ToolsWithOptions(cfg *harness.Config, opts Options) []tool.Tool {
	if cfg == nil {
		cfg = &harness.Config{}
	}
	sharedContext := opts.SharedContext
	tasks := opts.Tasks
	custom := opts.Custom
	types, names, blurbs := mergeTypes(custom)
	if tasks != nil {
		bindRestoredTasks(cfg, opts.Isolate, types, tasks)
	}

	lines := []string{
		"Delegate a bounded task in a separate context. Only the final report returns to you. Choose the narrowest role. Give independent verifiers the claim alone.",
	}
	lines = append(lines, blurbs...)
	if tasks != nil {
		lines = append(lines, "Tracked runs return a task id. agent_send reaches running agents and resumes the latest 50 finished ones. Background agents can message you and each other.")
	}

	properties := map[string]any{
		"description": map[string]any{"type": "string", "description": "Short UI label."},
		"prompt":      map[string]any{"type": "string", "description": "Self-contained goal, relevant paths or symbols, allowed edits, exclusions and expected report."},
		"agent_type": map[string]any{
			"type": "string",
			"enum": names,
		},
		"schema": map[string]any{
			"type":        "object",
			"description": "JSON Schema for a required report tool call. Missing or invalid reports fail.",
		},
		"model": map[string]any{
			"type":        "string",
			"description": "Omit to inherit unless the custom role sets a model. Use default to force inheritance, utility for mechanical work or complex for difficult tasks. The plan alias selects complex without changing mode.",
			"enum":        []string{"default", "utility", "complex", "plan"},
		},
		"effort": map[string]any{
			"type":        "string",
			"description": "Inherits by default. Overrides are clamped to model support.",
			"enum":        []string{"none", "low", "medium", "high", "xhigh", "max"},
		},
		"fork_context": map[string]any{
			"type":        "boolean",
			"description": "Copy completed conversation history into the agent (default false).",
		},
	}

	if tasks != nil {
		properties["background"] = map[string]any{
			"type":        "boolean",
			"description": "Return a task id immediately. Completion notifies you. Assign disjoint files to background editors.",
		}
	}

	if opts.Isolate != nil {
		properties["isolation"] = map[string]any{
			"type":        "string",
			"enum":        []string{isolationWorktree},
			"description": "worktree: the agent edits a private copy of the files, uncommitted changes included. Use it for editors that run in parallel or whose result you want to judge first. Nothing changes here until you bring its changes in with agent_apply.",
		}
	}

	agentTools := []tool.Tool{{
		Name:        "agent",
		Description: strings.Join(lines, "\n"),
		Effect:      effectClassifier(types),
		// No wall-clock deadline: runTurn aborts a child that goes quiet for
		// agentIdleTimeout and keeps its partial output and follow-up id.
		Timeout: -1,

		Parameters: map[string]any{
			"type": "object",

			"properties": properties,

			"required":             []string{"description", "prompt", "agent_type"},
			"additionalProperties": false,
		},

		Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}
			agentID := uuid.NewString()
			description, ok := args["description"].(string)

			if !ok || strings.TrimSpace(description) == "" {
				return tool.Result{}, fmt.Errorf("description is required")
			}

			prompt, ok := args["prompt"].(string)

			if !ok || strings.TrimSpace(prompt) == "" {
				return tool.Result{}, fmt.Errorf("prompt is required")
			}

			subagentName, ok := args["agent_type"].(string)
			if !ok || strings.TrimSpace(subagentName) == "" {
				return tool.Result{}, fmt.Errorf("agent_type is required")
			}
			subagentName = strings.ToLower(strings.TrimSpace(subagentName))

			typ, ok := types[subagentName]
			if !ok {
				return tool.Result{}, fmt.Errorf("unknown agent_type %q (available: %s)", subagentName, strings.Join(names, ", "))
			}
			description = strings.TrimSpace(description)
			background := false
			if raw, present := args["background"]; present {
				background, ok = raw.(bool)
				if !ok {
					return tool.Result{}, fmt.Errorf("background must be a boolean")
				}
			}
			if background && tasks == nil {
				return tool.Result{}, fmt.Errorf("background agents are not available in this session; run the agent synchronously")
			}
			forkContext := false
			if raw, present := args["fork_context"]; present {
				forkContext, ok = raw.(bool)
				if !ok {
					return tool.Result{}, fmt.Errorf("fork_context must be a boolean")
				}
			}
			var schemaMap map[string]any
			if raw, present := args["schema"]; present {
				schemaMap, ok = raw.(map[string]any)
				if !ok || schemaMap == nil {
					return tool.Result{}, fmt.Errorf("schema must be a JSON Schema object")
				}
				if _, err := newReportCollector(schemaMap); err != nil {
					return tool.Result{}, fmt.Errorf("invalid schema: %w", err)
				}
			}
			isolated := typ.Isolated && opts.Isolate != nil
			if raw, present := args["isolation"]; present {
				if raw != isolationWorktree {
					return tool.Result{}, fmt.Errorf("isolation must be %q; omit it to work on the shared files", isolationWorktree)
				}
				if opts.Isolate == nil {
					return tool.Result{}, errNoIsolation
				}
				isolated = true
			}
			resolved := cfg.Derive()
			if err := applyModelOverrides(resolved, args, typ.Model); err != nil {
				return tool.Result{}, err
			}
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}

			sharedTools, sharedContext := cfg.Tools, sharedContext
			var checkout *Checkout
			started := false
			if isolated {
				var err error
				if checkout, err = opts.Isolate(ctx, agentID); err != nil {
					return tool.Result{}, fmt.Errorf("create the agent's worktree: %w", err)
				}
				defer func() {
					if !started {
						_, _ = checkout.Close(context.WithoutCancel(ctx))
					}
				}()
				sharedTools, sharedContext = checkout.Tools, checkout.Context
			}

			var instructions strings.Builder
			instructions.WriteString(typ.Instructions)
			if sharedContext != nil {
				var childTools []tool.Tool
				if sharedTools != nil {
					childTools = slices.Clone(sharedTools())
					if cfg.FilterTools != nil {
						childTools = cfg.FilterTools(childTools)
					}
					childTools = toolsForType(childTools, typ)
				}
				if background {
					// Its task, bound later, adds the tool itself.
					childTools = append(childTools, tool.Tool{Name: messageToolName})
				}
				if c := strings.TrimSpace(sharedContext(childTools)); c != "" {
					instructions.WriteString("\n\n" + c)
				}
			}
			for i, h := range cfg.Hooks.SubagentStart {
				if err := ctx.Err(); err != nil {
					return tool.Result{}, err
				}
				outcome, err := h(ctx, agentID, subagentName)
				hook.ReportError(ctx, "SubagentStart", "", i, err)
				if err == nil && len(outcome.AdditionalContext) > 0 {
					instructions.WriteString("\n\n" + strings.Join(outcome.AdditionalContext, "\n\n"))
				}
			}

			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}
			if schemaMap != nil {
				instructions.WriteString("\n\nDeliver your final result by calling the `report` tool exactly once; its `result` argument must match the provided JSON schema. Prose output outside `report` is not the deliverable.")
			}

			modelID := ""
			if resolved.Model != nil {
				modelID = resolved.Model()
			}
			effort := ""
			if resolved.Effort != nil {
				effort = resolved.Effort()
			}
			spec := durableSpec{
				Version: durableSpecVersion, AgentID: agentID, AgentType: subagentName,
				Instructions: instructions.String(), Model: modelID, Effort: effort, Schema: schemaMap,
				Isolated: isolated,
			}
			rawSpec, err := json.Marshal(spec)
			if err != nil {
				return tool.Result{}, err
			}
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}
			var initialState harness.State
			if forkContext && opts.ParentMessages != nil {
				initialState.Messages = sanitizeForkedMessages(opts.ParentMessages())
			}
			runner, err := newSubagentRunner(cfg, opts.Isolate, typ, spec, initialState)
			if err != nil {
				return tool.Result{}, err
			}
			runner.checkout = checkout
			prepare := func(tk *task.Task) error {
				bindTaskRunner(tasks, tk, runner)
				return tk.SetDurableAgent(agentID, runner.sub.StateSnapshot(), rawSpec)
			}
			run := func(execCtx context.Context, tk *task.Task) (string, error) {
				return runner.runTurn(execCtx, ctx, tk, prompt)
			}

			if background {
				// Admitted background tasks detach from this tool's context.
				if err := ctx.Err(); err != nil {
					return tool.Result{}, err
				}
				t, err := tasks.LaunchAgent(agentID, description, subagentName, prepare, run)
				if err != nil {
					return tool.Result{}, err
				}
				started = true // The run closes the checkout now.
				return tool.Text(fmt.Sprintf("Launched background agent %s (%s: %s). Continue with other work — the result arrives as a task notification when it finishes. Never assume or invent its result, and don't start work that overlaps its scope. Check on it with agent_output, cancel it with agent_stop, or send it a message with agent_send, while it runs or afterwards.", t.ID, subagentName, description)), nil
			}

			if tasks == nil {
				started = true
				out, err := run(ctx, nil)
				return runner.inlineResult(ctx, nil, out, err)
			}
			t, out, err := tasks.RunAgent(ctx, agentID, description, subagentName, prepare, run)
			started = t != nil
			return runner.inlineResult(ctx, t, out, err)
		},
	}}

	if tasks != nil {
		agentTools = append(agentTools, taskTools(tasks)...)
	}

	return agentTools
}

func applyModelOverrides(cfg *harness.Config, args map[string]any, defaultRole string) error {
	for _, key := range []string{"model", "effort"} {
		if raw, present := args[key]; present {
			if value, ok := raw.(string); !ok || strings.TrimSpace(value) == "" {
				return fmt.Errorf("%s must be a non-empty string", key)
			}
		}
	}
	resolve := cfg.RoleModel

	var target harness.ModelOption

	role := defaultRole
	if model, _ := args["model"].(string); strings.TrimSpace(model) != "" {
		role = strings.ToLower(strings.TrimSpace(model))
	}
	switch role {
	case "default":
		role = ""
	case "plan":
		role = "complex"
	case "", "complex", "utility":
	default:
		return fmt.Errorf("unknown model role %q (use default, utility, or complex)", role)
	}

	level := ""
	hasEffortOverride := false
	if effort, _ := args["effort"].(string); strings.TrimSpace(effort) != "" {
		level = strings.ToLower(strings.TrimSpace(effort))
		if !slices.Contains(model.EffortLevels(), level) {
			return fmt.Errorf("unknown effort %q (use none, low, medium, high, xhigh, or max)", level)
		}
		hasEffortOverride = true
	}

	// An unresolvable role keeps the inherited model: the role is a
	// preference, not a contract, and the session model always works.
	if role != "" && resolve != nil {
		if opt, ok := resolve(role); ok && opt.ID != "" {
			target = opt
			cfg.Model = func() string { return opt.ID }
		}
	}

	if hasEffortOverride {
		if target.ID == "" && resolve != nil {
			if opt, ok := resolve(""); ok {
				target = opt
			}
		}
	} else if target.ID != "" && cfg.Effort != nil {
		// Snapshot inherited effort once, including auto, before clamping it
		// to the overridden model. The parent may change while the child starts.
		level = cfg.Effort()
	}

	if target.ID != "" || level != "" {
		clamped := model.ClampEffort(level, target.Efforts)
		cfg.Effort = func() string { return clamped }
	}

	return nil
}

func updateTaskActivity(tk *task.Task, msg harness.Message) {
	for _, c := range msg.Content {
		if c.ToolCall == nil || c.ToolCall.Partial {
			continue
		}
		activity := c.ToolCall.Name
		if hint := tool.ExtractHint(c.ToolCall.Args, c.ToolCall.Name); hint != "" {
			activity += " " + hint
		}
		tk.SetActivity(activity)
	}
}

type reportCollector struct {
	schema   map[string]any
	resolved *jsonschema.Resolved

	mu     sync.Mutex
	result string
	revise bool // A message arrived after the report.
}

func newReportCollector(schemaMap map[string]any) (*reportCollector, error) {
	data, err := json.Marshal(schemaMap)
	if err != nil {
		return nil, err
	}

	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, err
	}

	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, err
	}

	return &reportCollector{schema: schemaMap, resolved: resolved}, nil
}

// take returns and clears the recorded result, so each run of a resumed agent
// delivers its own report instead of replaying the previous one.
func (c *reportCollector) take() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.result
	c.result, c.revise = "", false
	return out
}

func (c *reportCollector) reopen() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revise = c.result != ""
}

func (c *reportCollector) tool() tool.Tool {
	return tool.Tool{
		Name:        "report",
		Description: "Deliver your final result. Call exactly once when your task is complete; `result` must match the caller-provided JSON schema. Your text output is not the deliverable.",
		Effect:      tool.StaticEffect(tool.EffectReadOnly),

		Parameters: map[string]any{
			"type": "object",

			"properties": map[string]any{
				"result": c.schema,
			},

			"required":             []string{"result"},
			"additionalProperties": false,
		},

		Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}
			value, present := args["result"]
			if !present {
				return tool.Result{}, fmt.Errorf("result is required")
			}

			if err := c.resolved.Validate(value); err != nil {
				return tool.Result{}, fmt.Errorf("result does not match the schema: %v", err)
			}

			data, err := json.Marshal(value)
			if err != nil {
				return tool.Result{}, err
			}

			c.mu.Lock()
			defer c.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}
			if c.result != "" && !c.revise {
				return tool.Result{}, fmt.Errorf("a result has already been reported for this turn")
			}
			c.result, c.revise = string(data), false

			return tool.Text("Result recorded. End your turn."), nil
		},
	}
}

func runTrailer(messages []harness.Message, usage harness.Usage, elapsed time.Duration) string {
	calls := 0
	for _, m := range messages {
		if m.Hidden {
			continue
		}
		for _, c := range m.Content {
			if c.ToolCall != nil {
				calls++
			}
		}
	}

	unit := "tool calls"
	if calls == 1 {
		unit = "tool call"
	}

	return fmt.Sprintf("\n\n(agent: %d %s · %s in / %s out tokens · %s)",
		calls, unit,
		formatTokens(usage.InputTokens), formatTokens(usage.OutputTokens),
		elapsed.Round(time.Second))
}

func formatTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// Hidden harness markers such as finish_turn follow the report; they must not
// hide it.
func finalText(messages []harness.Message) string {
	lastTool := -1
	for i, m := range messages {
		if m.Hidden {
			continue
		}
		for _, c := range m.Content {
			if c.ToolCall != nil || c.ToolResult != nil {
				lastTool = i
			}
		}
	}

	var b strings.Builder
	for _, m := range messages[lastTool+1:] {
		if m.Hidden || m.Role != harness.RoleAssistant {
			continue
		}
		for _, c := range m.Content {
			if c.AsText() != "" {
				b.WriteString(c.AsText())
			}
		}
	}

	return b.String()
}

func effectClassifier(types map[string]subagentType) func(map[string]any) tool.Effect {
	return func(args map[string]any) tool.Effect {
		if args == nil {
			return tool.EffectDynamic
		}

		subagentName, ok := args["agent_type"].(string)
		if !ok || strings.TrimSpace(subagentName) == "" {
			return tool.EffectDynamic
		}

		if typ, ok := types[strings.ToLower(strings.TrimSpace(subagentName))]; ok && typ.ReadOnly {
			return tool.EffectReadOnly
		}

		return tool.EffectMutates
	}
}

func toolsForType(tools []tool.Tool, typ subagentType) []tool.Tool {
	filtered := make([]tool.Tool, 0, len(tools))

	for _, t := range tools {
		if !typ.AllowTool(t) {
			continue
		}

		if typ.WrapDynamicReadOnly && t.Effect != nil && t.Effect(nil) == tool.EffectDynamic {
			t = readOnlyDynamicTool(t)
		}

		filtered = append(filtered, t)
	}

	return filtered
}

func readOnlyDynamicTool(t tool.Tool) tool.Tool {
	originalExecute := t.Execute
	originalEffect := t.Effect

	t.Execute = func(ctx context.Context, args map[string]any) (tool.Result, error) {
		if originalEffect(args) != tool.EffectReadOnly {
			return tool.Result{}, fmt.Errorf("read-only subagent only allows read-only %s calls", t.Name)
		}
		if originalExecute == nil {
			return tool.Result{}, fmt.Errorf("tool %s has no executor", t.Name)
		}
		return originalExecute(ctx, args)
	}

	return t
}

// Scheduling belongs to the session: a delegated task must not wake it later.
func allowNonAgentTool(t tool.Tool) bool {
	switch t.Name {
	case "agent", "agent_output", "agent_stop", "agent_send", "agent_wait", "agent_message", ApplyToolName, "task_output", "task_stop", "task_send", "schedule":
		return false
	}
	return !t.Hidden
}

func allowReadOnlyTool(t tool.Tool) bool {
	if t.Name == "elicit" || t.Name == "ask" {
		return false
	}

	if !allowNonAgentTool(t) || t.Effect == nil {
		return false
	}

	switch t.Effect(nil) {
	case tool.EffectReadOnly:
		return true
	case tool.EffectDynamic:
		return true
	default:
		return false
	}
}

func allowVerificationTool(t tool.Tool) bool {
	if !allowNonAgentTool(t) {
		return false
	}

	switch t.Name {
	case "write", "edit", "delete", "ask", "elicit":
		return false
	case "exec", "shell", "exec_command", "exec_session":
		return true
	default:
		return t.Effect != nil && t.Effect(nil) == tool.EffectReadOnly
	}
}

// The inline child has its own ledger, but its edits and checks belong in the
// calling turn's review. Background tasks retain independent attribution.
func (r *subagentRunner) reviewResult(out string) tool.Result {
	result := tool.Text(out)
	reviews := r.sub.TurnReviews()
	if r.spec.Isolated {
		reviews = []harness.TurnReview{} // It changed and checked files elsewhere.
	}
	result.Metadata = map[string]any{harness.ChildReviewsMetadata: reviews}
	return result
}

func (r *subagentRunner) inlineResult(ctx context.Context, tk *task.Task, out string, err error) (tool.Result, error) {
	// Registry execution already formats failures while preserving partial
	// output. Untracked synchronous runs need the same treatment here.
	if err != nil && tk == nil {
		if out != "" {
			out = fmt.Sprintf("error: %v\n\nOutput below is incomplete:\n%s", err, out)
		} else {
			return r.reviewResult(out), err
		}
	}
	if tk != nil {
		out += fmt.Sprintf("\n(id %s — agent_send continues this agent with its context intact)", tk.ID)
	}
	result := r.reviewResult(out)
	result.IsError = err != nil
	if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return result, err
	}
	// Returning a Go error causes the harness to replace the content. Use a
	// failed tool result so the caller retains both findings and follow-up id.
	return result, nil
}
