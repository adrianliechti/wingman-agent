package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type eventDispatcher struct {
	onAsyncQuestions func(string, []asyncQuestion)
	messageID        string
	cwd              string
	citations        map[string]*citationStream
	ctx              context.Context
	conn             acp.ClientConnection
	sessionID        acp.SessionId
	done             chan turnCompleted

	toolOut         map[string]*toolOutput
	openCommands    map[string]bool // started and not completed
	seenReasoning   map[string]bool
	seenAgentText   map[string]bool
	guardianStarted map[string]bool
	startedTools    map[string]bool
	agentPhases     map[string]string
	lastGoal        string

	commandNamesMu sync.Mutex
	commandNames   map[string]string

	// The prompt event loop owns the remaining state.
	failure       error
	lastError     *turnError
	usage         *acp.Usage
	usageModel    string
	completedPlan *completedPlan

	// tokens accumulates usage across every backend turn of one prompt.
	tokens *promptTokenUsage
}

type completedPlan struct {
	itemID string
	text   string
}

func newEventDispatcher(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId) *eventDispatcher {
	return &eventDispatcher{
		ctx:             ctx,
		conn:            conn,
		sessionID:       sid,
		done:            make(chan turnCompleted, 1),
		toolOut:         map[string]*toolOutput{},
		openCommands:    map[string]bool{},
		citations:       map[string]*citationStream{},
		seenReasoning:   map[string]bool{},
		seenAgentText:   map[string]bool{},
		guardianStarted: map[string]bool{},
		startedTools:    map[string]bool{},
		agentPhases:     map[string]string{},
		commandNames:    map[string]string{},
	}
}

// commandName is read by approval handlers, which run outside the event loop.
func (d *eventDispatcher) commandName(itemID string) string {
	d.commandNamesMu.Lock()
	defer d.commandNamesMu.Unlock()
	return d.commandNames[itemID]
}

func (d *eventDispatcher) setCommandName(itemID, name string) {
	d.commandNamesMu.Lock()
	defer d.commandNamesMu.Unlock()
	if name == "" {
		delete(d.commandNames, itemID)
	} else {
		d.commandNames[itemID] = name
	}
}

func (d *eventDispatcher) setFailure(err error) {
	if d.failure == nil {
		d.failure = err
	}
}

func (d *eventDispatcher) setUsage(u *acp.Usage) {
	d.usage = u
}

func (d *eventDispatcher) getUsage() *acp.Usage {
	if d.tokens != nil {
		if u := d.tokens.usage(); u != nil {
			return u
		}
	}
	return d.usage
}

// nonModelOutputItems are thread items Codex records without a model request.
var nonModelOutputItems = map[string]bool{
	"userMessage":       true,
	"hookPrompt":        true,
	"enteredReviewMode": true,
	"subAgentActivity":  true,
}

func (d *eventDispatcher) getFailure() error {
	return d.failure
}

func (d *eventDispatcher) takeCompletedPlan() *completedPlan {
	plan := d.completedPlan
	d.completedPlan = nil
	return plan
}

func (d *eventDispatcher) setCompletedPlan(itemID, text string) {
	d.completedPlan = &completedPlan{itemID: itemID, text: text}
}

// isFatalTurnError reports whether an `error` notification without willRetry ends the turn.
func isFatalTurnError(info json.RawMessage) bool {
	if len(info) == 0 {
		return false
	}
	var s string
	if json.Unmarshal(info, &s) == nil {
		return s == "unauthorized" || s == "usageLimitExceeded" || s == "rateLimitExceeded"
	}
	var obj map[string]struct {
		HTTPStatusCode int `json:"httpStatusCode"`
	}
	if json.Unmarshal(info, &obj) != nil {
		return false
	}
	for _, key := range []string{
		"httpConnectionFailed",
		"responseStreamConnectionFailed",
		"responseStreamDisconnected",
		"responseTooManyFailedAttempts",
	} {
		if v, ok := obj[key]; ok && v.HTTPStatusCode == 401 {
			return true
		}
	}
	return false
}

func isAuthenticationError(info json.RawMessage) bool {
	var s string
	if json.Unmarshal(info, &s) == nil {
		return s == "unauthorized"
	}
	var obj map[string]struct {
		HTTPStatusCode int `json:"httpStatusCode"`
	}
	if json.Unmarshal(info, &obj) != nil || len(obj) != 1 {
		return false
	}
	for _, v := range obj {
		return v.HTTPStatusCode == 401
	}
	return false
}

func (d *eventDispatcher) update(u acp.SessionUpdate) {
	d.updateWithContext(d.ctx, u)
}

func (d *eventDispatcher) updateWithContext(ctx context.Context, u acp.SessionUpdate) {
	if ctx.Err() != nil || d.getFailure() != nil {
		return
	}
	if err := notifyClient(ctx, d.conn, d.sessionID, u); err != nil && d.ctx.Err() == nil {
		d.setFailure(fmt.Errorf("send ACP update: %w", err))
	}
}

func (d *eventDispatcher) appendToolOut(itemID, text string) {
	b := d.toolOut[itemID]
	if b == nil {
		b = &toolOutput{}
		d.toolOut[itemID] = b
	}
	// ACP content replaces the previous content. Re-sending every growing
	// snapshot causes quadratic traffic; emit the bounded output at completion.
	b.append(text)
}

func (d *eventDispatcher) handle(method string, params json.RawMessage) {
	switch method {
	case "item/agentMessage/delta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) == nil && p.Delta != "" {
			d.seenAgentText[p.ItemID] = true
			stream := d.citations[p.ItemID]
			if stream == nil {
				stream = &citationStream{cwd: d.cwd}
				d.citations[p.ItemID] = stream
			}
			if text := stream.push(p.Delta); text != "" {
				d.update(agentMessageUpdate(text, p.ItemID, d.agentPhases[p.ItemID]))
			}
		}

	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) == nil && p.ItemID != "" {
			d.seenReasoning[p.ItemID] = true
			if p.Delta != "" {
				d.update(agentThoughtUpdate(p.Delta, p.ItemID))
			}
		}

	case "item/reasoning/summaryPartAdded":
		var p struct {
			ItemID string `json:"itemId"`
		}
		if json.Unmarshal(params, &p) == nil && p.ItemID != "" {
			d.seenReasoning[p.ItemID] = true
			d.update(agentThoughtUpdate("\n\n", p.ItemID))
		}

	case "item/started":
		d.acceptUserMessage(params)
		d.handleItemStarted(params)

	case "item/completed":
		d.acceptUserMessage(params)
		d.handleItemCompleted(params)

	case "item/autoApprovalReview/started":
		var g guardianNotif
		if json.Unmarshal(params, &g) == nil && g.ReviewID != "" {
			if d.guardianStarted[g.ReviewID] {
				d.update(guardianUpdateToolCall(g))
			} else {
				d.guardianStarted[g.ReviewID] = true
				d.update(guardianStartToolCall(g))
			}
		}

	case "item/autoApprovalReview/completed":
		var g guardianNotif
		if json.Unmarshal(params, &g) == nil && g.ReviewID != "" {
			if d.guardianStarted[g.ReviewID] {
				delete(d.guardianStarted, g.ReviewID)
				d.update(guardianUpdateToolCall(g))
			} else {
				d.update(guardianStartToolCall(g))
			}
		}

	case "thread/goal/updated":
		d.handleGoalUpdated(params)

	case "thread/goal/cleared":
		if d.lastGoal != "" {
			d.lastGoal = ""
			d.update(acp.UpdateAgentMessageText("\n\nGoal cleared.\n\n"))
		}

	case "error":
		var p struct {
			Error     turnError `json:"error"`
			WillRetry *bool     `json:"willRetry"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		d.lastError = &p.Error
		// ACP auth_required starts the client's login flow; repeating the refusal as text adds noise.
		if isAuthenticationError(p.Error.CodexErrorInfo) {
			if p.WillRetry == nil || !*p.WillRetry {
				d.setFailure(acp.NewAuthRequired(nil))
				select {
				case d.done <- turnCompleted{}:
				default:
				}
			}
			return
		}
		if p.Error.Message != "" {
			d.update(acp.UpdateAgentMessageText(readableServiceErrorMessage(p.Error.Message) + "\n\n"))
		}
		if (p.WillRetry != nil && !*p.WillRetry) || (p.WillRetry == nil && isFatalTurnError(p.Error.CodexErrorInfo)) {
			d.setFailure(&p.Error)

			select {
			case d.done <- turnCompleted{}:
			default:
			}
		}

	case "warning":
		var p struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(params, &p) == nil && p.Message != "" {
			d.update(acp.UpdateAgentMessageText("Warning: " + p.Message + "\n\n"))
		}

	case "hook/completed":
		d.hookCompleted(params)

	case "item/commandExecution/outputDelta":

		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) == nil && p.Delta != "" && p.ItemID != "" {
			d.appendToolOut(p.ItemID, p.Delta)
		}

	case "thread/tokenUsage/updated":
		d.handleTokenUsage(params)

	case "configWarning":
		var p struct {
			Summary string `json:"summary"`
			Details string `json:"details"`
		}
		if json.Unmarshal(params, &p) == nil && p.Summary != "" {
			text := "Config warning: " + p.Summary
			if p.Details != "" {
				text += "\n\n" + p.Details
			}
			d.update(acp.UpdateAgentMessageText(text + "\n\n"))
		}

	case "model/rerouted":
		var p struct {
			FromModel string `json:"fromModel"`
			ToModel   string `json:"toModel"`
			Reason    string `json:"reason"`
		}
		if json.Unmarshal(params, &p) == nil && p.ToModel != "" {
			d.usageModel = p.ToModel
			d.update(acp.UpdateAgentThoughtText(fmt.Sprintf("Model rerouted from %s to %s (%s).\n\n", p.FromModel, p.ToModel, p.Reason)))
		}

	case "turn/completed":
		for id, stream := range d.citations {
			if text := stream.flush(); text != "" {
				d.update(agentMessageUpdate(text, id, d.agentPhases[id]))
			}
			delete(d.citations, id)
		}
		var tc turnCompleted
		if err := json.Unmarshal(params, &tc); err != nil {
			d.setFailure(fmt.Errorf("decode turn/completed: %w", err))
		} else {
			if tc.Turn.Status == "completed" {
				d.leaveCommandsRunning()
			}
			if tc.Turn.Status == "failed" {
				if tc.Turn.Error == nil {
					tc.Turn.Error = d.lastError
				}
				if tc.Turn.Error == nil {
					tc.Turn.Error = &turnError{}
				}
				if isAuthenticationError(tc.Turn.Error.CodexErrorInfo) {
					d.setFailure(acp.NewAuthRequired(nil))
				} else {
					d.setFailure(tc.Turn.Error)
				}
			}
			select {
			case d.done <- tc:
			default:
			}
		}
	}
}

// leaveCommandsRunning ends the calls of commands that outlive the turn, such as
// a development server. Codex reports their end at some later time, or never.
func (d *eventDispatcher) leaveCommandsRunning() {
	for _, id := range slices.Sorted(maps.Keys(d.openCommands)) {
		text := "[Still running in the background]"
		if output := d.toolOut[id]; output != nil {
			text = strings.TrimRight(output.String(), "\n") + "\n" + text
		}
		d.update(acp.UpdateToolCall(acp.ToolCallId(id),
			acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
			acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(text))})))
		delete(d.toolOut, id)
		d.setCommandName(id, "")
	}
	clear(d.openCommands)
}

func (d *eventDispatcher) hookCompleted(params json.RawMessage) {
	var p struct {
		Run struct {
			EventName, Status string
			Entries           []struct{ Kind, Text string }
		}
	}
	if json.Unmarshal(params, &p) != nil || p.Run.EventName == "" {
		return
	}
	event := p.Run.EventName
	title := strings.ToUpper(event[:1]) + event[1:] + " hook "
	switch p.Run.Status {
	case "stopped":
		title += "stopped the turn"
	case "blocked":
		target := map[string]string{
			"userPromptSubmit": "the prompt", "preToolUse": "the tool call", "permissionRequest": "the tool call",
			"postToolUse": "the tool result", "preModelRequest": "the model request", "preCompact": "the compaction",
			"subagentStart": "the subagent",
		}[event]
		if target == "" {
			target = "the request"
		}
		title += "blocked " + target
	default:
		return
	}
	var reasons []string
	for _, entry := range p.Run.Entries {
		if text := strings.TrimSpace(entry.Text); entry.Kind != "context" && text != "" {
			reasons = append(reasons, text)
		}
	}
	notice := &acp.Notice{Severity: acp.NoticeSeverityWarning, Title: title}
	if detail := strings.Join(reasons, "\n"); detail != "" {
		notice.Description = &detail
	}
	d.update(acp.SessionUpdate{Notice: notice})
}

func (d *eventDispatcher) handleGoalUpdated(params json.RawMessage) {
	var p struct {
		Goal struct {
			Objective string `json:"objective"`
			Status    string `json:"status"`
		} `json:"goal"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	objective := strings.TrimSpace(p.Goal.Objective)
	snapshot := p.Goal.Status + "\x00" + objective
	if snapshot == d.lastGoal {
		return
	}
	d.lastGoal = snapshot

	status := goalStatusLabel(p.Goal.Status)
	var text string
	if strings.Contains(objective, "\n") {
		text = fmt.Sprintf("Goal updated (%s):\n%s", status, objective)
	} else {
		text = fmt.Sprintf("Goal updated (%s): %s", status, objective)
	}
	d.update(acp.UpdateAgentMessageText("\n\n" + text + "\n\n"))
}

func (d *eventDispatcher) acceptUserMessage(params json.RawMessage) {
	var event struct {
		Item struct {
			Type     string `json:"type"`
			ClientID string `json:"clientId"`
		} `json:"item"`
	}
	if json.Unmarshal(params, &event) == nil && event.Item.Type == "userMessage" && d.messageID != "" && event.Item.ClientID == d.messageID {
		acp.PromptAccepted(d.ctx, d.messageID)
	}
}

func (d *eventDispatcher) handleItemStarted(params json.RawMessage) {
	var env struct {
		Item json.RawMessage `json:"item"`
	}
	if err := json.Unmarshal(params, &env); err != nil {
		return
	}
	id, kind, ok := peekItem(env.Item)
	if !ok {
		return
	}
	if d.tokens != nil && !nonModelOutputItems[kind] {
		// Compaction also makes model requests, but emits no ordinary model
		// output. Restored thread totals supply its historical baseline.
		d.tokens.observeModelWork()
	}

	switch kind {
	case "agentMessage":
		var it struct {
			Phase string `json:"phase"`
		}
		_ = json.Unmarshal(env.Item, &it)
		d.agentPhases[id] = it.Phase

	case "fileChange":
		opts := []acp.ToolCallStartOpt{
			acp.WithStartKind(acp.ToolKindEdit),
			acp.WithStartStatus(acp.ToolCallStatusInProgress),
		}
		if content := fileChangeContent(env.Item); len(content) > 0 {
			opts = append(opts, acp.WithStartContent(content))
		}
		opts = append(opts, acp.WithStartLocations(fileChangeLocations(env.Item)))
		d.update(acp.StartToolCall(acp.ToolCallId(id), "Edit files", opts...))

	case "commandExecution", "mcpToolCall", "dynamicToolCall":
		if u, ok := itemToolCallStart(env.Item, id, kind, acp.ToolCallStatusInProgress); ok {
			if kind == "commandExecution" {
				d.openCommands[id] = true
				if u.ToolCall.Name != nil {
					d.setCommandName(id, *u.ToolCall.Name)
				}
			}
			d.update(u)
		}

	case "webSearch":
		d.update(webSearchStartToolCall(env.Item, acp.ToolCallStatusInProgress))

	case "imageView":
		if u, ok := imageViewToolCall(env.Item); ok {
			d.startedTools[id] = true
			d.update(u)
		}

	case "imageGeneration":
		d.update(imageGenStartToolCall(id))

	case "collabAgentToolCall":
		if u, ok := collabStartToolCall(env.Item); ok {
			d.update(u)
		}

	case "subAgentActivity":
		if u, ok := subAgentStartToolCall(env.Item, acp.ToolCallStatusInProgress); ok {
			d.startedTools[id] = true
			d.update(u)
		}

	case "contextCompaction":
		d.update(compactionStartToolCall(id))
	}
}

func (d *eventDispatcher) handleItemCompleted(params json.RawMessage) {
	var env struct {
		Item json.RawMessage `json:"item"`
	}
	if err := json.Unmarshal(params, &env); err != nil {
		return
	}
	id, kind, ok := peekItem(env.Item)
	if !ok {
		return
	}

	switch kind {
	case "agentMessage":
		var it struct {
			Phase     string          `json:"phase"`
			Text      string          `json:"text"`
			Delivery  string          `json:"delivery"`
			Questions []asyncQuestion `json:"questions"`
		}
		_ = json.Unmarshal(env.Item, &it)
		d.agentPhases[id] = it.Phase
		if !d.seenAgentText[id] && it.Text != "" {
			d.update(agentMessageUpdate(renderCitations(it.Text, d.cwd), id, it.Phase))
		}
		if stream := d.citations[id]; stream != nil {
			if text := stream.flush(); text != "" {
				d.update(agentMessageUpdate(text, id, it.Phase))
			}
			delete(d.citations, id)
		}
		if it.Delivery == "async" && d.onAsyncQuestions != nil {
			d.onAsyncQuestions(id, it.Questions)
		}
		delete(d.seenAgentText, id)
		delete(d.agentPhases, id)

	case "commandExecution":
		var it struct {
			Status           string  `json:"status"`
			Source           string  `json:"source"`
			AggregatedOutput *string `json:"aggregatedOutput"`
		}
		_ = json.Unmarshal(env.Item, &it)
		d.setCommandName(id, "")
		delete(d.openCommands, id)
		opts := []acp.ToolCallUpdateOpt{acp.WithUpdateStatus(toolStatusFor(it.Status))}

		output := ""
		buffered := d.toolOut[id]
		if buffered != nil {
			output = buffered.String()
		}
		// What a command writes before Codex starts to stream is only in the
		// complete output, which in turn Codex may have cut.
		if it.AggregatedOutput != nil && (buffered == nil || !buffered.truncated && len(*it.AggregatedOutput) > buffered.data.Len()) {
			output = boundedToolOutput(*it.AggregatedOutput)
		}
		if output != "" {
			opts = append(opts, acp.WithUpdateContent([]acp.ToolCallContent{
				acp.ToolContent(acp.TextBlock(output)),
			}))
		}
		delete(d.toolOut, id)
		u := acp.UpdateToolCall(acp.ToolCallId(id), opts...)
		if name := commandToolName(it.Source); name != "" {
			u.ToolCallUpdate.Name = acp.PatchSet(name)
		}
		d.update(u)

	case "fileChange":
		var it struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(env.Item, &it)
		opts := []acp.ToolCallUpdateOpt{acp.WithUpdateStatus(toolStatusFor(it.Status))}
		if content := fileChangeContent(env.Item); len(content) > 0 {
			opts = append(opts, acp.WithUpdateContent(content))
		}
		d.update(acp.UpdateToolCall(acp.ToolCallId(id), opts...))

	case "dynamicToolCall":
		var it struct {
			Status    string `json:"status"`
			Namespace string `json:"namespace"`
			Tool      string `json:"tool"`
		}
		_ = json.Unmarshal(env.Item, &it)
		u := acp.UpdateToolCall(acp.ToolCallId(id), acp.WithUpdateStatus(toolStatusFor(it.Status)))
		if name := functionToolName(it.Tool, it.Namespace); name != "" {
			u.ToolCallUpdate.Name = acp.PatchSet(name)
		}
		d.update(u)

	case "mcpToolCall":
		var it struct {
			Server string          `json:"server"`
			Tool   string          `json:"tool"`
			Args   json.RawMessage `json:"arguments"`
			Status string          `json:"status"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal(env.Item, &it)
		var args any
		_ = json.Unmarshal(it.Args, &args)
		opts := []acp.ToolCallUpdateOpt{
			acp.WithUpdateStatus(toolStatusFor(it.Status)),
			acp.WithUpdateRawInput(args),
		}
		if out := mcpRawOutput(it.Result, it.Error); out != nil {
			opts = append(opts, acp.WithUpdateRawOutput(out))
		}
		delete(d.toolOut, id)
		d.update(acp.UpdateToolCall(acp.ToolCallId(id), opts...))

	case "webSearch":
		d.update(webSearchCompleteToolCall(env.Item))

	case "imageView":
		if !d.startedTools[id] {
			if u, ok := imageViewToolCall(env.Item); ok {
				d.update(u)
			}
		}
		delete(d.startedTools, id)

	case "imageGeneration":
		if u, ok := imageGenCompleteToolCall(env.Item); ok {
			d.update(u)
		}

	case "collabAgentToolCall":
		if u, ok := collabCompleteToolCall(env.Item); ok {
			d.update(u)
		}

	case "subAgentActivity":
		if d.startedTools[id] {
			delete(d.startedTools, id)
			if u, ok := subAgentCompleteToolCall(env.Item); ok {
				d.update(u)
			}
		} else if u, ok := subAgentStartToolCall(env.Item, acp.ToolCallStatusCompleted); ok {
			d.update(u)
		}

	case "contextCompaction":
		d.update(compactionCompleteToolCall(id))

	case "plan":
		var it struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(env.Item, &it)
		if it.Text != "" {
			d.update(acp.UpdateAgentMessageText("Plan:\n" + it.Text))
			d.setCompletedPlan(id, it.Text)
		}

	case "exitedReviewMode":
		var it struct {
			Review string `json:"review"`
		}
		_ = json.Unmarshal(env.Item, &it)
		if text := strings.TrimSpace(it.Review); text != "" {
			d.update(acp.UpdateAgentMessageText(text + "\n\n"))
		}

	case "reasoning":
		if d.seenReasoning[id] {
			delete(d.seenReasoning, id)
			return
		}
		var it struct {
			Summary []string `json:"summary"`
			Content []string `json:"content"`
		}
		_ = json.Unmarshal(env.Item, &it)
		if text := joinReasoning(it.Summary, it.Content); text != "" {
			d.update(acp.UpdateAgentThoughtText(text))
		}
	}
}

// rateLimitNote speaks only when constrained; the notification is a per-turn heartbeat.
func rateLimitNote(params json.RawMessage) string {
	var p struct {
		RateLimits struct {
			LimitName            string  `json:"limitName"`
			SpendControlReached  *bool   `json:"spendControlReached"`
			RateLimitReachedType *string `json:"rateLimitReachedType"`
			Primary              *struct {
				UsedPercent int    `json:"usedPercent"`
				ResetsAt    *int64 `json:"resetsAt"`
			} `json:"primary"`
		} `json:"rateLimits"`
	}
	if json.Unmarshal(params, &p) != nil {
		return ""
	}

	limits := p.RateLimits
	reached := limits.RateLimitReachedType != nil && *limits.RateLimitReachedType != ""
	spend := limits.SpendControlReached != nil && *limits.SpendControlReached
	if !reached && !spend {
		return ""
	}

	note := "Rate limit reached"
	if spend && !reached {
		note = "Spend limit reached"
	}
	if limits.LimitName != "" {
		note += " (" + limits.LimitName + ")"
	}
	if limits.Primary != nil && limits.Primary.ResetsAt != nil {
		note += ", resets " + time.Unix(*limits.Primary.ResetsAt, 0).Format(time.RFC3339)
	}
	return "*" + note + ".*\n\n"
}

func mcpRawOutput(result, mcpErr json.RawMessage) map[string]any {
	hasResult := len(result) > 0 && string(result) != "null"
	hasErr := len(mcpErr) > 0 && string(mcpErr) != "null"
	if !hasResult && !hasErr {
		return nil
	}
	var res, e any
	_ = json.Unmarshal(result, &res)
	_ = json.Unmarshal(mcpErr, &e)
	return map[string]any{"result": res, "error": e}
}

func joinReasoning(summary, content []string) string {
	parts := summary
	if len(parts) == 0 {
		parts = content
	}
	var nonEmpty []string
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	return strings.Join(nonEmpty, "\n\n")
}

func (d *eventDispatcher) handleTokenUsage(params json.RawMessage) {
	var p tokenUsageUpdate
	if json.Unmarshal(params, &p) != nil {
		return
	}
	last := p.TokenUsage.Last
	if d.tokens != nil && p.TokenUsage.Total != nil {
		delta := d.tokens.observe(*p.TokenUsage.Total, last)
		if delta != nil && d.conn != nil && delta.TotalTokens > 0 {
			event := &acp.TokenUsage{Usage: delta.TokenCounts()}
			if d.usageModel != "" && d.usageModel != "default" {
				event.Model = new(d.usageModel)
			}
			d.update(acp.SessionUpdate{TokenUsage: event})
		}
	} else {
		d.setUsage(last.acpUsage())
	}
	if size := p.TokenUsage.ModelContextWindow; size > 0 {
		d.update(acp.SessionUpdate{UsageUpdate: &acp.UsageUpdate{
			Used: acp.PatchSet(int64(last.TotalTokens)),
			Size: acp.PatchSet(int64(size)),
		}})
	}
}

func peekItem(item json.RawMessage) (id, kind string, ok bool) {
	var probe struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(item, &probe); err != nil {
		return "", "", false
	}
	return probe.ID, probe.Type, probe.ID != "" && probe.Type != ""
}

func toolStatusFor(s string) acp.ToolCallStatus {
	switch s {
	case "inProgress":
		return acp.ToolCallStatusInProgress
	case "failed", "declined", "interrupted":
		return acp.ToolCallStatusFailed
	default:
		return acp.ToolCallStatusCompleted
	}
}

type commandAction struct {
	Type  string `json:"type"`
	Path  string `json:"path"`
	Query string `json:"query"`
}

func commandRawInput(command, cwd string) map[string]any {
	input := map[string]any{"command": command}
	if cwd != "" {
		input["cwd"] = cwd
	}
	return input
}

func commandActionToolCall(actions []commandAction) (title string, kind acp.ToolKind, rawInput any, locations []acp.ToolCallLocation, ok bool) {
	if len(actions) != 1 {
		return "", "", nil, nil, false
	}
	a := actions[0]
	switch a.Type {
	case "read":
		if a.Path == "" {
			return "", "", nil, nil, false
		}
		return "Read file", acp.ToolKindRead, nil, []acp.ToolCallLocation{{Path: a.Path}}, true
	case "search":
		var locations []acp.ToolCallLocation
		if a.Path != "" {
			locations = []acp.ToolCallLocation{{Path: a.Path}}
		}
		var input any
		if a.Query != "" {
			input = map[string]any{"query": a.Query}
		}
		return "Search files", acp.ToolKindSearch, input, locations, true
	case "listFiles":
		var locations []acp.ToolCallLocation
		if a.Path != "" {
			locations = []acp.ToolCallLocation{{Path: a.Path}}
		}
		return "List files", acp.ToolKindRead, nil, locations, true
	}
	return "", "", nil, nil, false
}

type fileChange struct {
	Path string `json:"path"`
	Kind struct {
		Type     string `json:"type"`
		MovePath string `json:"move_path"`
	} `json:"kind"`
	Diff string `json:"diff"`
}

// moved returns the change under the new path of a renamed file. Codex also
// appends that path to the diff, for clients that only show text.
func (c fileChange) moved() fileChange {
	if c.Kind.MovePath == "" {
		return c
	}
	if i := strings.LastIndex(c.Diff, "\n\nMoved to: "); i >= 0 {
		c.Diff = c.Diff[:i]
	}
	c.Path = c.Kind.MovePath
	return c
}

func fileChangeContent(raw json.RawMessage) []acp.ToolCallContent {
	var it struct {
		Changes []fileChange `json:"changes"`
	}
	if err := json.Unmarshal(raw, &it); err != nil {
		return nil
	}
	var content []acp.ToolCallContent
	for _, ch := range it.Changes {
		ch = ch.moved()
		if ch.Path == "" {
			continue
		}
		var oldText *string
		var newText string
		switch {
		case ch.Kind.Type == "add" && !isUnifiedDiff(ch.Diff):
			newText = ch.Diff
		case ch.Kind.Type == "delete" && !isUnifiedDiff(ch.Diff):
			oldText = &ch.Diff
		default:
			old, nw := splitUnifiedDiff(ch.Diff)
			newText = nw
			if ch.Kind.Type != "add" {
				oldText = &old
			}
		}
		content = append(content, acp.ToolCallContent{
			Replacement: &acp.FileReplacement{
				Path:    ch.Path,
				OldText: oldText,
				NewText: newText,
				Delete:  ch.Kind.Type == "delete",
			},
		})
	}
	return content
}

func fileChangeLocations(raw json.RawMessage) []acp.ToolCallLocation {
	var it struct {
		Changes []fileChange `json:"changes"`
	}
	if json.Unmarshal(raw, &it) != nil {
		return nil
	}
	seen := make(map[string]bool)
	locations := make([]acp.ToolCallLocation, 0, len(it.Changes))
	for _, change := range it.Changes {
		change = change.moved()
		if change.Path == "" || seen[change.Path] {
			continue
		}
		seen[change.Path] = true
		locations = append(locations, acp.ToolCallLocation{Path: change.Path})
	}
	return locations
}

func isUnifiedDiff(s string) bool {
	return strings.HasPrefix(s, "--- ") || strings.Contains(s, "\n--- ")
}

func splitUnifiedDiff(diff string) (oldText, newText string) {
	var oldLines, newLines []string
	inHunk := false
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case !inHunk:

		case strings.HasPrefix(line, "\\"):

		case strings.HasPrefix(line, "-"):
			oldLines = append(oldLines, line[1:])
		case strings.HasPrefix(line, "+"):
			newLines = append(newLines, line[1:])
		default:

			text := line
			if strings.HasPrefix(line, " ") {
				text = line[1:]
			}
			oldLines = append(oldLines, text)
			newLines = append(newLines, text)
		}
	}
	return strings.Join(oldLines, "\n"), strings.Join(newLines, "\n")
}

var shellPrefixRe = regexp.MustCompile(`^(?:/bin/)?(?:bash|zsh|sh)\s+(?:-[lc]+\s+)?`)

func stripShellPrefix(cmd string) string {
	c := strings.TrimSpace(cmd)
	c = trimOuterCommandQuotes(c)
	c = shellPrefixRe.ReplaceAllString(c, "")
	return trimOuterCommandQuotes(strings.TrimSpace(c))
}

func trimOuterCommandQuotes(command string) string {
	if len(command) < 2 {
		return command
	}
	first, last := command[0], command[len(command)-1]
	if (first == '\'' || first == '"') && last == first {
		return command[1 : len(command)-1]
	}
	return command
}
