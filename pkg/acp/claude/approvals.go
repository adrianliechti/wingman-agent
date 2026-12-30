package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

const (
	optionAllowOnce   acp.PermissionOptionId = "allow-once"
	optionAllowAlways acp.PermissionOptionId = "allow-always"
	optionRejectOnce  acp.PermissionOptionId = "reject-once"

	optionExitPlanAuto   acp.PermissionOptionId = "exit-plan-auto"
	optionExitPlanBypass acp.PermissionOptionId = "exit-plan-bypass"
	optionExitPlanReject acp.PermissionOptionId = "exit-plan-reject"
)

// toolCallTracker decides, for a given tool_use id, whether the next sighting
// should emit a tool_call (the first sighting) or a tool_call_update (any
// later one). The CLI can report a tool_use to us via two independent paths
// that race on different goroutines — the permission control_request (handled
// by approver.handle) and the streamed assistant message (handled by
// emitAssistant) — so the decision and the network write that acts on it run
// while holding the tracker's lock. That serializes the two paths for a given
// id and guarantees the tool_call always reaches the wire before any
// tool_call_update referencing it, regardless of which path is first.
type toolCallTracker struct {
	mu      sync.Mutex
	emitted map[string]openToolCall
	closed  map[string]struct{}
}

// openToolCall names an emitted call that has not received a result, so a
// cancellation can close it with the same metadata as its other updates.
type openToolCall struct {
	id, name, parentToolUseID string
}

func newToolCallTracker() *toolCallTracker {
	return &toolCallTracker{emitted: map[string]openToolCall{}, closed: map[string]struct{}{}}
}

func (t *toolCallTracker) emit(id, name, parentToolUseID string, start, refine func() error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.closed[id]; ok {
		return nil
	}
	if call, ok := t.emitted[id]; ok {
		if call.parentToolUseID == "" {
			call.parentToolUseID = parentToolUseID
			t.emitted[id] = call
		}
		return refine()
	}
	t.emitted[id] = openToolCall{id: id, name: name, parentToolUseID: parentToolUseID}
	if err := start(); err != nil {
		delete(t.emitted, id)
		return err
	}
	return nil
}

// closeOpen closes every open call that keep does not retain and returns
// them in a stable order. Terminal IDs remain known so delayed starts,
// refinements, and results cannot reopen or finalize the call again.
func (t *toolCallTracker) closeOpen(keep func(openToolCall) bool) []openToolCall {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var closed []openToolCall
	for id, call := range t.emitted {
		if keep != nil && keep(call) {
			continue
		}
		delete(t.emitted, id)
		t.closed[id] = struct{}{}
		closed = append(closed, call)
	}
	slices.SortFunc(closed, func(a, b openToolCall) int { return strings.Compare(a.id, b.id) })
	return closed
}

func (t *toolCallTracker) has(id string) bool {
	if t == nil || id == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.emitted[id]
	return ok
}

func (t *toolCallTracker) complete(id string) bool {
	if t == nil || id == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.emitted[id]; !ok {
		return false
	}
	delete(t.emitted, id)
	t.closed[id] = struct{}{}
	return true
}

func permissionOptions(req controlRequestBody) []acp.PermissionOption {
	allowOnce := acp.PermissionOption{OptionId: optionAllowOnce, Name: "Allow Once", Kind: acp.PermissionOptionKindAllowOnce}
	reject := acp.PermissionOption{OptionId: optionRejectOnce, Name: "Deny", Kind: acp.PermissionOptionKindRejectOnce}
	options := []acp.PermissionOption{allowOnce}
	// A rule the user's own ask forced, or one broader than this ask, must not be persisted.
	if !req.SuppressAlwaysAllowRule && !hasJSONValue(req.MatchedAskRule) {
		options = append(options, acp.PermissionOption{
			OptionId: optionAllowAlways, Name: "Always Allow", Kind: acp.PermissionOptionKindAllowAlways,
			Meta: acp.Meta{acp.MetaKey("permission"): permissionMetadataForAlwaysAllow(req)},
		})
	}
	// ACP has no pre-selected option, so order is the only way to honor default_to_no.
	if req.DefaultToNo {
		return append([]acp.PermissionOption{reject}, options...)
	}
	return append(options, reject)
}

// Bypass leads only when the session was in bypass before it entered plan mode.
func exitPlanOptions(allowBypass bool, prePlanMode string) []acp.PermissionOption {
	auto := acp.PermissionOption{OptionId: optionExitPlanAuto, Name: "Yes, and use auto mode", Kind: acp.PermissionOptionKindAllowAlways}
	bypass := acp.PermissionOption{OptionId: optionExitPlanBypass, Name: "Yes, and bypass permissions", Kind: acp.PermissionOptionKindAllowAlways}
	options := []acp.PermissionOption{auto}
	if allowBypass {
		if prePlanMode == bypassModeID {
			options = []acp.PermissionOption{bypass, auto}
		} else {
			options = append(options, bypass)
		}
	}
	return append(options, acp.PermissionOption{OptionId: optionExitPlanReject, Name: "No, keep planning", Kind: acp.PermissionOptionKindRejectOnce})
}

// rawJSON encodes a display value, leaving a missing one out.
func rawJSON(value any) json.RawMessage {
	if value == nil {
		return nil
	}
	raw, _ := json.Marshal(value)
	return raw
}

func hasJSONValue(raw json.RawMessage) bool {
	v := strings.TrimSpace(string(raw))
	return v != "" && v != "null" && v != "false"
}

// dangerousRemoval matches the reasons of the one check that Claude Code still
// makes in bypass mode, such as for rm -rf $DIR/build with an empty $DIR.
var dangerousRemoval = regexp.MustCompile(`^(Dangerous rm(dir)? operation\b|This shell -c script runs rm and could not be checked|A permission rule denies a command in this shell -c script)`)

const removalAdvice = "The command did not run. If the check could not resolve the target, rewrite it: use a literal path, or guard a variable as \"${VAR:?}\"/path. " +
	"Do not get around the check with another tool, shell or script. Without a safe rewrite, go on with the rest of the task and tell the user what you wanted to delete and why."

// isDangerousRemoval reports a request that an unattended session answers
// itself, as Claude Code's own apps do: nobody is there to be asked. A rule of
// the user's own still asks.
func isDangerousRemoval(req controlRequestBody) bool {
	return (req.DecisionReasonType == "safetyCheck" || req.DecisionReasonType == "subcommandResults") &&
		!hasJSONValue(req.MatchedAskRule) && dangerousRemoval.MatchString(req.DecisionReason)
}

type approver struct {
	ctx            context.Context
	conn           acp.ClientConnection
	sid            acp.SessionId
	out            *streamWriter
	cwd            string
	emitted        *toolCallTracker
	parentForAgent func(string) string
	askForm        bool
	applyMode      func(string)
	allowBypass    bool
	prePlanMode    func() string
	currentMode    func() string
}

func pendingToolCall(id string, kind acp.ToolKind) acp.ToolCallUpdate {
	status := acp.ToolCallStatusPending
	return acp.ToolCallUpdate{ToolCallId: acp.ToolCallId(id), Kind: acp.PatchSet(kind), Status: acp.PatchSet(status)}
}

func (a *approver) handle(req controlRequest) {
	if a.ctx.Err() != nil {
		a.respondDeny(req.RequestID)
		return
	}
	if req.Request.Subtype != "can_use_tool" {
		a.respondError(req.RequestID, "unsupported control request: "+req.Request.Subtype)
		return
	}

	name := req.Request.ToolName
	id := req.Request.ToolUseID
	agentID := req.Request.AgentID
	if agentID == "" {
		agentID = req.AgentID
	}
	parentToolUseID := ""
	if a.parentForAgent != nil {
		parentToolUseID = a.parentForAgent(agentID)
	}

	// The CLI can invoke can_use_tool before the assistant message's tool_use
	// block streams to us, so a permission request can reference a tool_call
	// the client has never seen. Emit it now if no one has yet, so the client
	// can always associate the prompt below with a known tool call.
	if id != "" && shouldEagerlyEmitToolCall(name) && a.emitted != nil {
		_ = a.emitted.emit(id, name, parentToolUseID, func() error {
			return a.emitToolCallStart(id, name, req.Request.Input, parentToolUseID)
		}, func() error {
			return nil
		})
	}

	if name == "AskUserQuestion" {
		a.handleAskUserQuestion(req, parentToolUseID)
		return
	}

	if a.currentMode != nil && a.currentMode() == bypassModeID && isDangerousRemoval(req.Request) {
		a.writeResponse(req.RequestID, map[string]any{"behavior": "deny", "message": "A built-in Claude Code safety check denied this command, not the user: " + req.Request.DecisionReason + "\n\n" + removalAdvice})
		return
	}

	info := toolInfoFromToolUse(name, req.Request.Input, a.cwd)
	tc := pendingToolCall(id, info.kind)
	claudeMeta := map[string]any{"toolName": name}
	if parentToolUseID != "" {
		claudeMeta["parentToolUseId"] = parentToolUseID
	}
	// Forwarded so clients can key trust on source instead of parsing the tool-name prefix.
	if server := req.Request.MCPServer; server != nil && server.Name != "" {
		claudeMeta["mcpServer"] = map[string]any{"name": server.Name, "source": server.Source}
	}
	tc.Meta = acp.PatchSet(acp.Meta{"claudeCode": claudeMeta})
	tc.Title = acp.PatchSet(info.title)
	tc.RawInput = acp.PatchSet(rawJSON(info.rawInput))
	tc.Locations = acp.PatchSet(info.locations)
	if req.Request.Description != "" {
		tc.Content = acp.PatchSet([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(req.Request.Description))})
	}

	var options []acp.PermissionOption
	if name == "ExitPlanMode" {
		prePlan := ""
		if a.prePlanMode != nil {
			prePlan = a.prePlanMode()
		}
		options = exitPlanOptions(a.allowBypass, prePlan)
	} else {
		options = permissionOptions(req.Request)
	}
	resp, err := acp.Call(a.ctx, func() (acp.RequestPermissionResponse, error) {
		return a.conn.RequestPermission(a.ctx, acp.RequestPermissionRequest{
			SessionId: a.sid,
			Subject:   acp.ToolCallSubject(tc),
			Options:   options,
		})
	})
	var selected acp.PermissionOptionId
	if err == nil && resp.Outcome.Cancelled == nil && resp.Outcome.Selected != nil {
		selected = resp.Outcome.Selected.OptionId
	}

	if name == "ExitPlanMode" {
		modeID := ""
		switch selected {
		case optionExitPlanAuto:
			modeID = defaultModeID
		case optionExitPlanBypass:
			if a.allowBypass {
				modeID = bypassModeID
			}
		}
		if modeID == "" {
			a.respondDeny(req.RequestID)
			return
		}
		perms := []any{map[string]any{"type": "setMode", "mode": findMode(modeID).permissionMode, "destination": "session"}}
		a.respondAllow(req.RequestID, req.Request.Input, perms)
		if a.applyMode != nil && a.ctx.Err() == nil {
			a.applyMode(modeID)
		}
		return
	}

	switch selected {
	case optionAllowOnce:
		a.respondAllow(req.RequestID, req.Request.Input, nil)
	case optionAllowAlways:
		a.respondAllow(req.RequestID, req.Request.Input, alwaysAllowPermissions(req.Request))
	default:
		a.respondDeny(req.RequestID)
	}
}

// alwaysAllowPermissions turns an "Allow for Session" choice into the
// updatedPermissions the CLI needs to stop re-asking: the CLI's own suggested
// rules when it sent any, else a session-scoped allow rule for the tool.
func alwaysAllowPermissions(req controlRequestBody) any {
	if len(req.PermissionSuggestions) > 0 {
		var v []any
		if json.Unmarshal(req.PermissionSuggestions, &v) == nil && len(v) > 0 {
			return v
		}
	}
	if req.ToolName == "" {
		return nil
	}
	return []any{map[string]any{
		"type":        "addRules",
		"rules":       []any{map[string]any{"toolName": req.ToolName}},
		"behavior":    "allow",
		"destination": "session",
	}}
}

func permissionMetadataForAlwaysAllow(req controlRequestBody) map[string]any {
	updates, _ := alwaysAllowPermissions(req).([]any)
	changes := make([]any, 0, len(updates))
	for _, raw := range updates {
		update, _ := raw.(map[string]any)
		if update == nil {
			continue
		}
		typ, _ := update["type"].(string)
		destination, _ := update["destination"].(string)
		lifetime := claudePermissionLifetime(destination)
		switch typ {
		case "addRules", "removeRules", "replaceRules":
			operation := map[string]string{"addRules": "add", "removeRules": "remove", "replaceRules": "replace"}[typ]
			behavior, _ := update["behavior"].(string)
			var targets []any
			var rendered []string
			for _, rawRule := range anySlice(update["rules"]) {
				rule, _ := rawRule.(map[string]any)
				toolName, _ := rule["toolName"].(string)
				if toolName == "" {
					continue
				}
				target := map[string]any{"type": "tool", "toolName": toolName}
				if ruleContent, _ := rule["ruleContent"].(string); ruleContent != "" {
					target["matcher"] = map[string]any{"type": "provider_rule", "provider": "claudeCode", "value": ruleContent}
					rendered = append(rendered, fmt.Sprintf("%s calls matching %s", toolName, ruleContent))
				} else {
					rendered = append(rendered, "all "+toolName+" calls")
				}
				targets = append(targets, target)
			}
			if len(targets) == 0 {
				continue
			}
			verb := "Allow"
			if operation == "remove" {
				verb = "Remove " + behavior + " rules for"
			} else if operation == "replace" {
				verb = "Replace " + behavior + " rules with"
			} else if behavior == "deny" {
				verb = "Deny"
			} else if behavior == "ask" {
				verb = "Ask before"
			}
			changes = append(changes, map[string]any{
				"type": "policy_rule", "operation": operation, "ruleBehavior": behavior,
				"description": verb + " " + strings.Join(rendered, ", "), "lifetime": lifetime, "targets": targets,
			})
		case "addDirectories", "removeDirectories":
			operation := "add"
			verb := "Allow filesystem access under "
			if typ == "removeDirectories" {
				operation = "remove"
				verb = "Remove additional filesystem access under "
			}
			paths := stringValues(update["directories"])
			var targets []any
			for _, path := range paths {
				targets = append(targets, map[string]any{"type": "filesystem", "matcher": map[string]any{"type": "directory", "path": path}})
			}
			if len(paths) > 0 {
				changes = append(changes, map[string]any{
					"type": "policy_rule", "operation": operation, "ruleBehavior": "allow",
					"description": verb + strings.Join(paths, ", "), "lifetime": lifetime, "targets": targets,
				})
			}
		case "setMode":
			mode, _ := update["mode"].(string)
			changes = append(changes, map[string]any{
				"type": "permission_mode", "operation": "set", "provider": "claudeCode", "mode": mode,
				"description": "Set Claude Code permission mode to " + mode, "lifetime": lifetime,
			})
		}
	}
	return map[string]any{"version": 1, "changes": changes}
}

func claudePermissionLifetime(destination string) map[string]any {
	switch destination {
	case "session":
		return map[string]any{"scope": "session"}
	case "cliArg":
		return map[string]any{"scope": "process", "storage": "cli_argument"}
	case "userSettings":
		return map[string]any{"scope": "persistent", "storage": "user"}
	case "projectSettings":
		return map[string]any{"scope": "persistent", "storage": "project"}
	case "localSettings":
		return map[string]any{"scope": "persistent", "storage": "project_local"}
	default:
		return map[string]any{"scope": "unknown"}
	}
}

func anySlice(value any) []any {
	values, _ := value.([]any)
	return values
}

func stringValues(value any) []string {
	var out []string
	for _, value := range anySlice(value) {
		if s, ok := value.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

type askOption struct {
	Label       string
	Description string
}

type askQuestion struct {
	Question    string
	Header      string
	MultiSelect bool
	Options     []askOption
}

func parseAskQuestions(raw json.RawMessage) []askQuestion {
	var p struct {
		Questions []struct {
			Question    string            `json:"question"`
			Header      string            `json:"header"`
			MultiSelect bool              `json:"multiSelect"`
			Options     []json.RawMessage `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	out := make([]askQuestion, 0, len(p.Questions))
	for _, q := range p.Questions {
		aq := askQuestion{Question: q.Question, Header: q.Header, MultiSelect: q.MultiSelect}
		for _, o := range q.Options {
			var s string
			if json.Unmarshal(o, &s) == nil {
				if s != "" {
					aq.Options = append(aq.Options, askOption{Label: s})
				}
				continue
			}
			var obj struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			}
			if json.Unmarshal(o, &obj) == nil && obj.Label != "" {
				aq.Options = append(aq.Options, askOption{Label: obj.Label, Description: obj.Description})
			}
		}
		if aq.Question != "" && len(aq.Options) > 0 {
			out = append(out, aq)
		}
	}
	return out
}

func askOptionID(i int) acp.PermissionOptionId {
	return acp.PermissionOptionId("ask-" + strconv.Itoa(i))
}

func askFieldKey(i int) string {
	return "question_" + strconv.Itoa(i)
}

func askCustomKey(i int) string {
	return "question_" + strconv.Itoa(i) + "_custom"
}

func askMessage(questions []askQuestion) string {
	if len(questions) == 1 {
		return questions[0].Question
	}
	return "Please answer the following questions."
}

func askElicitationSchema(questions []askQuestion) acp.ElicitationSchema {
	single := len(questions) == 1
	props := map[string]acp.ElicitationPropertySchema{}
	for i, q := range questions {
		var title, desc *string
		if q.Header != "" {
			title = &q.Header
		}
		if !single {
			desc = &q.Question
		}
		options := make([]acp.EnumOption, 0, len(q.Options))
		for _, value := range q.Options {
			option := acp.EnumOption{Const: value.Label, Title: value.Label}
			if value.Description != "" {
				option.Description = &value.Description
			}
			options = append(options, option)
		}
		custom := "Type your own answer, or add a note to the option you chose above (optional)."
		if q.MultiSelect {
			props[askFieldKey(i)] = acp.ElicitationPropertySchema{Array: &acp.ElicitationPropertySchemaArray{Title: title, Description: desc, Items: acp.MultiSelectItems{Titled: &acp.TitledMultiSelectItems{AnyOf: options}}}}
			custom = "Type your own answer to add to your selection above (optional)."
		} else {
			props[askFieldKey(i)] = acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Title: title, Description: desc, OneOf: options}}
		}
		props[askCustomKey(i)] = acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Title: new("Other"), Description: &custom, Meta: acp.Meta{acp.MetaKey("customAnswerFor"): askFieldKey(i)}}}
	}
	return acp.ElicitationSchema{Type: acp.ElicitationSchemaTypeObject, Properties: props}
}

// formContent reads an accepted form as the plain values its answers are picked from.
func formContent(content map[string]acp.ElicitationContentValue) map[string]any {
	data, err := json.Marshal(content)
	if err != nil {
		return nil
	}
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil {
		return nil
	}
	return fields
}

// A single-select's custom text rides along as notes when an option was also picked.
func askAnswersFromContent(questions []askQuestion, content map[string]any) (map[string]any, map[string]any) {
	answers, annotations := map[string]any{}, map[string]any{}
	for i, q := range questions {
		custom, _ := content[askCustomKey(i)].(string)
		custom = strings.TrimSpace(custom)
		var picks []string
		switch v := content[askFieldKey(i)].(type) {
		case string:
			if v != "" {
				picks = append(picks, v)
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && s != "" {
					picks = append(picks, s)
				}
			}
		}
		if q.MultiSelect {
			if custom != "" {
				picks = append(picks, custom)
			}
			if len(picks) > 0 {
				answers[q.Question] = joinMultiSelectAnswer(picks)
			}
			continue
		}
		picked := strings.Join(picks, ", ")
		switch {
		case picked == "" && custom != "":
			answers[q.Question] = custom
		case picked != "":
			answers[q.Question] = picked
			if custom != "" {
				annotations[q.Question] = map[string]any{"notes": custom}
			}
		}
	}
	return answers, annotations
}

// Quoted like the CLI's own UI so the tool splits a typed "a, b" back into one item.
func joinMultiSelectAnswer(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		if strings.Contains(item, ", ") || strings.Contains(item, `"`) {
			b, _ := json.Marshal(item)
			item = string(b)
		}
		quoted[i] = item
	}
	return strings.Join(quoted, ", ")
}

// handleAskUserQuestion renders the CLI's AskUserQuestion tool over ACP.
// Clients that advertised form elicitation get a single form carrying all
// questions (full fidelity: multi-select, free-text "Other" answers); other
// clients get one session/request_permission per question with the question's
// options as the permission options. Answers go back to the CLI as
// updatedInput.answers keyed by question text; a skipped question has no
// entry, which the tool reports to the model as the user declining.
func (a *approver) handleAskUserQuestion(req controlRequest, parentToolUseID string) {
	questions := parseAskQuestions(req.Request.Input)
	if len(questions) == 0 {
		a.writeResponse(req.RequestID, map[string]any{"behavior": "deny", "message": "AskUserQuestion called with no valid questions."})
		return
	}

	if a.askForm && a.askViaElicitation(req, questions) {
		return
	}

	answers := map[string]any{}
	presented := false
	for _, q := range questions {
		tc := pendingToolCall(req.Request.ToolUseID, acp.ToolKindOther)
		title := q.Question
		tc.Title = acp.PatchSet(title)
		claudeMeta := map[string]any{"toolName": req.Request.ToolName}
		if parentToolUseID != "" {
			claudeMeta["parentToolUseId"] = parentToolUseID
		}
		tc.Meta = acp.PatchSet(acp.Meta{"claudeCode": claudeMeta})

		opts := make([]acp.PermissionOption, 0, len(q.Options)+1)
		for i, o := range q.Options {
			opts = append(opts, acp.PermissionOption{OptionId: askOptionID(i), Name: o.Label, Kind: acp.PermissionOptionKindAllowOnce})
		}
		opts = append(opts, acp.PermissionOption{OptionId: "ask-skip", Name: "Skip", Kind: acp.PermissionOptionKindRejectOnce})

		resp, err := acp.Call(a.ctx, func() (acp.RequestPermissionResponse, error) {
			return a.conn.RequestPermission(a.ctx, acp.RequestPermissionRequest{
				SessionId: a.sid,
				Subject:   acp.ToolCallSubject(tc),
				Options:   opts,
			})
		})
		if err != nil {
			continue
		}
		presented = true
		if resp.Outcome.Cancelled != nil || resp.Outcome.Selected == nil {
			continue
		}
		for i, o := range q.Options {
			if resp.Outcome.Selected.OptionId == askOptionID(i) {
				answers[q.Question] = o.Label
			}
		}
	}
	if !presented {
		a.writeResponse(req.RequestID, map[string]any{"behavior": "deny", "message": "Could not present the question to the user."})
		return
	}
	a.respondAskAnswers(req, answers, nil)
}

// askViaElicitation reports whether the request was fully handled; a false
// return means the client failed the elicitation call despite advertising it,
// and the caller should fall back to the permission flow.
func (a *approver) askViaElicitation(req controlRequest, questions []askQuestion) bool {
	resp, err := acp.Call(a.ctx, func() (acp.CreateElicitationResponse, error) {
		return a.conn.CreateElicitation(a.ctx, acp.CreateElicitationRequest{
			Form: &acp.CreateElicitationForm{
				Message:         askMessage(questions),
				RequestedSchema: askElicitationSchema(questions),
				Session:         &acp.ElicitationSessionScope{SessionId: a.sid},
			},
		})
	})
	if a.ctx.Err() != nil {
		a.respondDeny(req.RequestID)
		return true
	}
	if err != nil {
		return false
	}
	switch {
	case resp.Accept != nil:
		answers, annotations := askAnswersFromContent(questions, formContent(resp.Accept.Content))
		a.respondAskAnswers(req, answers, annotations)
	case resp.Decline != nil:
		a.respondAskAnswers(req, map[string]any{}, nil)
	default:
		a.writeResponse(req.RequestID, map[string]any{"behavior": "deny", "message": "Question cancelled by user."})
	}
	return true
}

func (a *approver) respondAskAnswers(req controlRequest, answers, annotations map[string]any) {
	var input map[string]any
	if json.Unmarshal(req.Request.Input, &input) != nil || input == nil {
		input = map[string]any{}
	}
	input["answers"] = answers
	if len(annotations) > 0 {
		input["annotations"] = annotations
	}
	merged, err := json.Marshal(input)
	if err != nil {
		merged = req.Request.Input
	}
	a.respondAllow(req.RequestID, merged, nil)
}

func (a *approver) emitToolCallStart(id, name string, rawInput json.RawMessage, parentToolUseID string) error {
	u := toolCallStartUpdate(id, name, rawInput, a.cwd, acp.ToolCallStatusPending)
	withClaudeToolMeta(&u, name, parentToolUseID)
	return a.conn.SessionUpdate(a.ctx, acp.SessionNotification{
		SessionId: a.sid,
		Update:    u,
	})
}

func (a *approver) respondAllow(requestID string, input json.RawMessage, updatedPermissions any) {
	updated := json.RawMessage("{}")
	if len(input) > 0 {
		updated = input
	}
	body := map[string]any{"behavior": "allow", "updatedInput": updated}
	if updatedPermissions != nil {
		body["updatedPermissions"] = updatedPermissions
	}
	a.writeResponse(requestID, body)
}

func (a *approver) respondDeny(requestID string) {
	a.writeResponse(requestID, map[string]any{"behavior": "deny", "message": "Rejected by user"})
}

func (a *approver) writeResponse(requestID string, body map[string]any) {
	// Claude Code has forgotten a request it withdrew, so any answer would be an orphan.
	if a.ctx != nil && errors.Is(context.Cause(a.ctx), errRequestWithdrawn) {
		return
	}
	if a.ctx != nil && a.ctx.Err() != nil && body["behavior"] == "allow" {
		body = map[string]any{"behavior": "deny", "message": "Request cancelled"}
	}
	_ = a.out.writeJSON(controlResponse{
		Type:     "control_response",
		Response: controlResponseBody{Subtype: "success", RequestID: requestID, Response: body},
	})
}

func (a *approver) respondError(requestID, msg string) {
	_ = a.out.writeJSON(controlResponse{
		Type:     "control_response",
		Response: controlResponseBody{Subtype: "error", RequestID: requestID, Error: msg},
	})
}
