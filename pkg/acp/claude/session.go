package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/internal/process"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

type session struct {
	id    acp.SessionId
	cwd   string
	agent *Agent

	promptMu       acp.PromptGate
	mu             sync.Mutex
	closed         bool
	modelID        string
	modelOverride  bool
	fastMode       *bool
	effort         string
	mode           string
	prePlanMode    string
	allowBypass    bool
	mcpServers     []acp.McpServer
	additionalDirs []string
	resumeFrom     string
	resumeAt       string
	forkOnResume   bool
	started        bool
	lastTitle      string
	pendingTitle   string
	cancel         context.CancelFunc
	proc           *claudeProc
}

func (a *Agent) newSession(id acp.SessionId, cwd, model, effort string, additionalDirs []string) *session {
	s := &session{
		id:             id,
		cwd:            cwd,
		agent:          a,
		modelID:        model,
		modelOverride:  model != "" && model != "default",
		effort:         effort,
		mode:           defaultModeID,
		allowBypass:    true,
		additionalDirs: append([]string(nil), additionalDirs...),
	}
	return s
}

// setModeLocked remembers the mode the session left when it entered plan mode.
func (s *session) setModeLocked(modeID string) {
	switch {
	case modeID != planModeID:
		s.prePlanMode = ""
	case s.mode != planModeID:
		s.prePlanMode = s.mode
	}
	s.mode = modeID
}

func (s *session) configOptions(models []ModelEntry) []acp.SessionConfigOption {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.configOptionsLocked(models)
}

func (s *session) configOptionsLocked(models []ModelEntry) []acp.SessionConfigOption {
	opts := buildConfigOptions(models, s.modelID, s.effort, s.mode, s.allowBypass)
	if m := findModel(models, s.modelID); m != nil && m.SupportsFastMode && canConfigureFastMode(s.agent.args) {
		enabled := m.FastModeEnabled
		if s.fastMode != nil {
			enabled = *s.fastMode
		}
		speed := acp.SessionConfigOption{Boolean: &acp.SessionConfigOptionBoolean{
			ConfigId: "fast", Name: "Fast mode", Category: new(acp.SessionConfigOptionCategorySpeed),
			CurrentValue: enabled, Description: new("Faster responses on supported models. May increase usage."),
		}}
		opts = slices.Insert(opts, len(opts)-1, speed)
	}
	return opts
}

// Live choices may differ from the model used for the last saved message.
func (s *session) inheritConfig(from *session) {
	from.mu.Lock()
	modelID, modelOverride, effort, mode, prePlanMode := from.modelID, from.modelOverride, from.effort, from.mode, from.prePlanMode
	if from.id == s.id {
		s.lastTitle, s.pendingTitle = from.lastTitle, from.pendingTitle
	}
	fastMode := from.fastMode
	from.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modelID, s.modelOverride, s.effort, s.fastMode = modelID, modelOverride, effort, fastMode
	if mode != bypassModeID || s.allowBypass {
		s.mode, s.prePlanMode = mode, prePlanMode
	}
}

func (s *session) currentMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

func (s *session) currentPrePlanMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prePlanMode
}

func (s *session) close() {
	s.mu.Lock()
	s.closed = true
	cancel := s.cancel
	proc := s.proc
	s.proc = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if proc != nil {
		proc.shutdown()
	}
	// A closing session must let its cancelled prompt release the turn gate
	// before it is replaced or reported closed. Keep a bound for wedged clients.
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := s.promptMu.Lock(ctx); err == nil {
		s.promptMu.Unlock()
	} else {
		fmt.Fprintf(s.agent.stderr, "claude-acp: session %s prompt cleanup: %v\n", s.id, err)
	}
}

func (s *session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *session) runTurn(ctx context.Context, prompt []acp.ContentBlock) (acp.TurnResult, error) {
	p, err := s.ensureProc()
	if err != nil {
		if s.isClosed() {
			return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
		}
		return acp.TurnResult{}, err
	}

	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	}
	s.cancel = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
	}()

	p.beginTurn(turnCtx)
	input := promptMessage(prompt)
	p.turnMu.Lock()
	if id := harness.InputIDFromContext(ctx); uuid.Validate(id) == nil {
		p.turnID = id
	}
	input.UUID = p.turnID
	p.turnMu.Unlock()
	if err := p.out.writeJSON(input); err != nil {
		p.finishTurn()
		s.dropProc(p)
		return acp.TurnResult{}, fmt.Errorf("write prompt: %w", err)
	}

	acp.PromptAccepted(ctx, input.UUID)
	select {
	case <-turnCtx.Done():

		_ = p.out.writeJSON(interruptRequest())
		select {
		case r := <-p.results:
			p.closeCancelledToolCalls(ctx, s.agent.conn, s.id, true)
			return acp.TurnResult{StopReason: acp.StopReasonCancelled, Usage: r.usage}, nil
		case <-p.dead:
		case <-time.After(5 * time.Second):
			s.dropProc(p)
		}
		// No further results can arrive from a dead or dropped process.
		p.closeCancelledToolCalls(ctx, s.agent.conn, s.id, false)
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	case r := <-p.results:
		if turnCtx.Err() != nil {
			p.closeCancelledToolCalls(ctx, s.agent.conn, s.id, true)
			return acp.TurnResult{StopReason: acp.StopReasonCancelled, Usage: r.usage}, nil
		}
		if r.err != nil {
			s.dropProc(p)
			return acp.TurnResult{}, r.err
		}
		s.pushTitleUpdate(ctx)
		return r.result(), nil
	case <-p.dead:
		if turnCtx.Err() != nil {
			p.closeCancelledToolCalls(ctx, s.agent.conn, s.id, false)
			return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
		}
		// Preserve a result already read immediately before process EOF.
		select {
		case r := <-p.results:
			if r.err != nil {
				s.dropProc(p)
			}
			return r.result(), r.err
		default:
		}
		s.dropProc(p)
		return acp.TurnResult{}, fmt.Errorf("claude process exited unexpectedly")
	}
}

// pushTitleUpdate notifies the client when the CLI's auto-generated session
// title has changed since the last time we looked. The CLI has no push event
// for it — it's regenerated in the background and persisted to the session's
// JSONL file — so we read it back at turn end, the same point a new title
// would have landed, and only notify when it actually changed.
func (s *session) pushTitleUpdate(ctx context.Context) {
	s.agent.titleMu.Lock()
	defer s.agent.titleMu.Unlock()
	path := transcriptPath(s.cwd, string(s.id), s.agent.env)
	if path == "" {
		return
	}
	title, _ := scanSessionMetadata(path)
	s.mu.Lock()
	pending := s.pendingTitle
	s.mu.Unlock()
	if pending != "" {
		if title != pending {
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || storeTitle(filepath.Dir(path), string(s.id), pending, info) != nil {
				return
			}
			title = pending
		}
		s.mu.Lock()
		s.pendingTitle = ""
		s.mu.Unlock()
	}
	if title == "" {
		return
	}

	s.mu.Lock()
	changed := title != s.lastTitle
	if changed {
		s.lastTitle = title
	}
	s.mu.Unlock()
	if !changed {
		return
	}

	t := title
	updatedAt := time.Now().UTC().Format(time.RFC3339)
	_ = s.agent.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: s.id,
		Update: acp.SessionUpdate{SessionInfoUpdate: &acp.SessionInfoUpdate{
			Title:     acp.PatchSet(t),
			UpdatedAt: acp.PatchSet(updatedAt),
		}},
	})
}

func (s *session) ensureProc() (*claudeProc, error) {
	a := s.agent
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("session %s is closed", s.id)
	}

	sig := s.spawnSigLocked()
	if s.proc != nil && s.proc.sig == sig && !s.proc.isDead() {
		return s.proc, nil
	}
	if s.proc != nil {
		s.proc.shutdown()
		s.proc = nil
	}

	args := s.cliArgsLocked()
	var configPath string
	if config := mcpConfigJSON(s.mcpServers); config != "" {
		path, err := writeMCPConfig(config)
		if err != nil {
			return nil, fmt.Errorf("prepare Claude MCP config: %w", err)
		}
		configPath = path
		args = append(args, "--mcp-config", path)
		defer func() {
			if configPath != "" {
				_ = os.Remove(configPath)
			}
		}()
	}
	procCtx, kill := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, a.path, args...)
	cmd.WaitDelay = 2 * time.Second
	process.Hide(cmd)
	cmd.Dir = s.cwd
	if a.env != nil {
		cmd.Env = a.env
	}
	cmd.Stderr = a.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		kill()
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		kill()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		kill()
		return nil, fmt.Errorf("start claude: %w", err)
	}

	models, _ := a.catalog()
	p := &claudeProc{
		cmd:             cmd,
		out:             &streamWriter{w: acp.NewConnectionWriter(stdin, 0)},
		stdin:           stdin,
		sig:             sig,
		kill:            kill,
		cwd:             s.cwd,
		mcpConfigPath:   configPath,
		session:         s,
		models:          models,
		tools:           toolUseCache{},
		emitted:         newToolCallTracker(),
		streamedContent: &streamedBlockTracker{},
		subagentParents: make(map[string]string),
		results:         make(chan turnResult, 1),
		dead:            make(chan struct{}),
	}
	configPath = "" // The reader now removes the file on first output or EOF.
	go p.read(procCtx, a.conn, s.id, stdout)

	s.started = true
	s.resumeFrom = ""
	s.forkOnResume = false
	s.proc = p
	return p, nil
}

func (s *session) dropProc(p *claudeProc) {
	p.shutdown()
	s.mu.Lock()
	if s.proc == p {
		s.proc = nil
	}
	s.mu.Unlock()
}

func (s *session) spawnSigLocked() string {
	fast := ""
	if s.fastMode != nil {
		fast = fmt.Sprint(*s.fastMode)
	}
	return strings.Join(append([]string{s.modelID, s.effort, s.mode, fast}, s.additionalDirs...), "\x00")
}

type claudeProc struct {
	cmd             *exec.Cmd
	out             *streamWriter
	stdin           io.Closer
	sig             string
	kill            context.CancelFunc
	cwd             string
	mcpConfigPath   string
	session         *session
	models          []ModelEntry
	tools           toolUseCache
	emitted         *toolCallTracker
	streamedContent *streamedBlockTracker
	contextUsage    contextUsage

	turnMu              sync.Mutex
	turnActive          bool
	turnID              string
	replyUUID           string
	turnCtx             context.Context
	turnCancel          context.CancelFunc
	deliveredText       bool
	deliveredCompaction bool
	pendingResultIdles  int
	sessionState        string
	subagentMu          sync.Mutex
	subagentParents     map[string]string
	backgroundTasks     map[string]bool
	requestMu           sync.Mutex
	requests            map[string]context.CancelCauseFunc
	results             chan turnResult
	dead                chan struct{}
	shutdownOnce        sync.Once
}

func (p *claudeProc) beginTurn(ctx context.Context) {
	p.turnMu.Lock()
	if p.turnCancel != nil {
		p.turnCancel()
	}
	p.turnCtx, p.turnCancel = context.WithCancel(ctx)
	p.turnID = uuid.NewString()
	p.replyUUID = ""
	p.turnActive = true
	p.deliveredText = false
	p.deliveredCompaction = false
	p.turnMu.Unlock()
}

func (p *claudeProc) markTurnOutput(text, compaction bool) {
	p.turnMu.Lock()
	defer p.turnMu.Unlock()
	if p.turnActive {
		p.deliveredText = p.deliveredText || text
		p.deliveredCompaction = p.deliveredCompaction || compaction
	}
}

func (p *claudeProc) finishTurn() bool {
	p.turnMu.Lock()
	defer p.turnMu.Unlock()
	wasActive := p.turnActive
	p.turnActive = false
	if p.turnCancel != nil {
		p.turnCancel()
		p.turnCancel = nil
	}
	return wasActive
}

func (p *claudeProc) failTurn(err error) {
	if p.finishTurn() {
		select {
		case p.results <- turnResult{err: err}:
		default:
		}
	}
}

func (p *claudeProc) parentForAgent(agentID string) string {
	if agentID == "" {
		return ""
	}
	p.subagentMu.Lock()
	defer p.subagentMu.Unlock()
	return p.subagentParents[agentID]
}

var errRequestWithdrawn = errors.New("claude withdrew the request")

func (p *claudeProc) trackRequest(turnCtx context.Context, requestID string) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(turnCtx)
	p.requestMu.Lock()
	if p.requests == nil {
		p.requests = map[string]context.CancelCauseFunc{}
	}
	p.requests[requestID] = cancel
	p.requestMu.Unlock()
	return ctx, func() {
		p.requestMu.Lock()
		delete(p.requests, requestID)
		p.requestMu.Unlock()
		cancel(nil)
	}
}

func (p *claudeProc) withdrawRequest(requestID string) {
	p.requestMu.Lock()
	cancel := p.requests[requestID]
	p.requestMu.Unlock()
	if cancel != nil {
		cancel(errRequestWithdrawn)
	}
}

type turnResult struct {
	stop  acp.StopReason
	err   error
	usage *acp.Usage
	point string
}

func (r turnResult) result() acp.TurnResult {
	return acp.TurnResult{StopReason: r.stop, Usage: r.usage, ForkPoint: r.point}
}

func (p *claudeProc) isDead() bool {
	select {
	case <-p.dead:
		return true
	default:
		return false
	}
}

func (p *claudeProc) shutdown() {
	p.shutdownOnce.Do(func() {
		_ = p.stdin.Close()
		exited := make(chan struct{})
		go func() {
			_ = p.cmd.Wait()
			close(exited)
		}()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			p.kill()
			<-exited
		}
	})
}

func (p *claudeProc) read(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, r io.Reader) {
	defer close(p.dead)
	// Claude parses its command line before emitting protocol messages.
	// Also clean up on EOF when startup failed before the first message.
	removeConfig := func() {
		if p.mcpConfigPath != "" {
			if err := os.Remove(p.mcpConfigPath); err == nil || os.IsNotExist(err) {
				p.mcpConfigPath = ""
			}
		}
	}
	defer removeConfig()
	defer p.finishTurn()
	stderr := p.session.agent.stderr
	p.session.mu.Lock()
	p.contextUsage.setModel(p.session.modelID)
	allowBypass := p.session.allowBypass
	p.session.mu.Unlock()
	app := &approver{ctx: ctx, conn: conn, sid: sid, out: p.out, cwd: p.cwd, emitted: p.emitted, parentForAgent: p.parentForAgent,
		askForm:     p.session.agent.supportsFormElicitation(),
		applyMode:   func(modeID string) { p.applyMode(ctx, conn, sid, modeID) },
		allowBypass: allowBypass,
		prePlanMode: p.session.currentPrePlanMode,
		currentMode: p.session.currentMode}

	scanner := newCLIScanner(r)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var env cliEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			fmt.Fprintf(stderr, "claude-acp: skipping non-JSON line: %s\n", line)
			continue
		}
		removeConfig()
		switch env.Type {
		case "stream_event":
			if env.ParentToolUseID != "" || env.ParentAgentID != "" {
				continue
			}
			var event streamEvent
			if json.Unmarshal(env.Event, &event) != nil {
				continue
			}
			p.contextUsage.observeStream(event)
			if err := emitStreamEvent(ctx, conn, sid, env.Event, p.streamedContent); err != nil {
				p.failTurn(fmt.Errorf("send stream event: %w", err))
				return
			} else {
				p.markTurnOutput(event.Type == "content_block_delta" && event.Delta.Type == "text_delta" && event.Delta.Text != "",
					event.ContentBlock.Type == "compaction" || event.Delta.Type == "compaction_delta")
			}
		case "assistant":
			root := env.ParentToolUseID == "" && env.ParentAgentID == ""
			var message cliMessage
			if root && json.Unmarshal(env.Message, &message) == nil {
				// The client owns the login UI; the CLI's TUI advice must not reach the chat.
				if isSyntheticLoginMessage(message) {
					if p.finishTurn() {
						select {
						case p.results <- turnResult{err: acp.NewAuthRequired(message.Content[0].Text)}:
						default:
						}
					}
					continue
				}
				p.contextUsage.observeAssistant(message)
				// The transcript can lag behind the stream. Pin the reply we
				// actually saw, never a previous turn's last saved message.
				p.turnMu.Lock()
				if p.turnActive {
					p.replyUUID = replyForkPoint(env, message)
				}
				p.turnMu.Unlock()
			}
			if err := emitAssistant(ctx, conn, sid, env.Message, p.cwd, p.tools, p.emitted, p.streamedContent, env.ParentToolUseID); err != nil {
				p.failTurn(fmt.Errorf("send assistant: %w", err))
				return
			} else if root {
				for _, block := range message.Content {
					_, visible := stripMarkerTags(block.Text)
					p.markTurnOutput(block.Type == "text" && visible, block.Type == "compaction")
				}
			}
		case "user":
			if err := emitToolResults(ctx, conn, sid, env.Message, p.tools, p.emitted, env.ParentToolUseID); err != nil {
				p.failTurn(fmt.Errorf("send tool result: %w", err))
				return
			}
		case "tool_progress":
			if err := p.handleToolProgress(ctx, conn, sid, env); err != nil {
				p.failTurn(fmt.Errorf("send tool progress: %w", err))
				return
			}
		case "control_request":
			var req controlRequest
			if json.Unmarshal(line, &req) == nil {
				// Capture this turn before launching the dialog goroutine. A later
				// turn must never inherit an earlier request's permission answer.
				perTurn := *app
				p.turnMu.Lock()
				turnCtx := p.turnCtx
				p.turnMu.Unlock()
				if turnCtx == nil {
					app.respondDeny(req.RequestID)
					continue
				}
				var done func()
				perTurn.ctx, done = p.trackRequest(turnCtx, req.RequestID)
				go func() {
					defer done()
					perTurn.handle(req)
				}()
			}
		case "control_cancel_request":
			p.withdrawRequest(env.RequestID)
		case "result":
			if env.ParentToolUseID != "" || env.ParentAgentID != "" {
				continue
			}
			var result cliResult
			if json.Unmarshal(line, &result) != nil {
				continue
			}
			p.turnMu.Lock()
			matches := p.turnActive && result.answers(p.turnID)
			replyUUID := p.replyUUID
			// Each root result has a trailing idle, which can arrive after
			// the next prompt starts. It must not fail that new turn.
			p.pendingResultIdles++
			fallback := matches && p.turnCtx != nil && p.turnCtx.Err() == nil && !p.deliveredText && !p.deliveredCompaction
			p.turnMu.Unlock()
			calls := p.contextUsage.finishCalls(result.Usage)
			if !matches {
				continue
			}
			tr := resultToTurn(line)
			if tr.stop == acp.StopReasonEndTurn {
				tr.point = replyUUID
			}
			if !p.finishTurn() {
				continue
			}
			// Cached answers may arrive only in result, with no generated tokens.
			if fallback && result.Subtype == "success" && tr.err == nil && tr.stop == acp.StopReasonEndTurn &&
				(result.Usage == nil || result.Usage.OutputTokens == 0) {
				if text, ok := stripMarkerTags(result.Result); ok {
					if err := acp.Notify(ctx, conn, sid, acp.UpdateAgentMessageText(text)); err != nil {
						tr.err = fmt.Errorf("send result text: %w", err)
					}
				}
			}
			for _, call := range calls {
				if err := acp.Notify(ctx, conn, sid, acp.SessionUpdate{TokenUsage: &call}); err != nil && tr.err == nil {
					tr.err = fmt.Errorf("send token usage: %w", err)
				}
			}
			if usageUpd := p.contextUsage.resultUpdate(result, p.models); usageUpd != nil {
				if err := acp.Notify(ctx, conn, sid, *usageUpd); err != nil && tr.err == nil {
					tr.err = fmt.Errorf("send usage: %w", err)
				}
			}
			select {
			case p.results <- tr:
			default:
			}
		case "rate_limit_event":
			if note := rateLimitNote(env); note != "" {
				if err := acp.Notify(ctx, conn, sid, acp.UpdateNotice(acp.NoticeSeverityWarning, "Claude Code usage limit", strings.TrimSpace(note))); err != nil {
					p.failTurn(fmt.Errorf("send rate limit notice: %w", err))
					return
				}
			}
		case "system":
			p.handleSystem(ctx, conn, sid, env)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(stderr, "claude-acp: scan error: %v\n", err)
	}
}

// rateLimitNote skips the routine "allowed" heartbeat.
func rateLimitNote(env cliEnvelope) string {
	status := strings.TrimSpace(env.Status)
	if status == "" || status == "allowed" {
		return ""
	}
	note := "Rate limit " + status
	if env.RateLimitType != "" {
		note += " (" + strings.ReplaceAll(env.RateLimitType, "_", " ") + ")"
	}
	if resets := formatResetsAt(env.ResetsAt); resets != "" {
		note += ", resets " + resets
	}
	return "*" + note + ".*\n\n"
}

func formatResetsAt(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return time.Unix(int64(t), 0).Format(time.RFC3339)
	}
	return ""
}

// subagentParent falls back to tool_use_id when the task was never registered.
func (p *claudeProc) subagentParent(taskID, toolUseID string) string {
	if taskID != "" {
		p.subagentMu.Lock()
		id := p.subagentParents[taskID]
		p.subagentMu.Unlock()
		if id != "" {
			return id
		}
	}
	return toolUseID
}

func taskProgressNote(env cliEnvelope) string {
	parts := make([]string, 0, 3)
	if d := strings.TrimSpace(env.Description); d != "" {
		parts = append(parts, d)
	}
	if t := strings.TrimSpace(env.SubagentType); t != "" {
		parts = append(parts, "("+t+")")
	}
	if tool := strings.TrimSpace(env.LastToolName); tool != "" {
		parts = append(parts, "— "+tool)
	}
	return strings.Join(parts, " ")
}

// reportLoadErrors surfaces system/init's mcp_server_errors and plugin_errors.
func reportLoadErrors(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, env cliEnvelope) {
	seen := map[string]bool{}
	warn := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		_ = acp.Notify(ctx, conn, sid, acp.MCPUnavailable(name))
	}
	for _, e := range env.MCPServerErrors {
		warn(e.label())
	}
	for _, e := range env.PluginErrors {
		_ = acp.Notify(ctx, conn, sid, acp.UpdateNotice(acp.NoticeSeverityWarning, "Claude Code plugin unavailable", e.label()))
	}
	for _, server := range env.MCPServers {
		if server.Status == "failed" {
			warn(server.Name)
		}
	}
}

func (p *claudeProc) handleSystem(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, env cliEnvelope) {
	switch env.Subtype {
	case "init":
		p.contextUsage.setModel(env.Model)
		reportLoadErrors(ctx, conn, sid, env)
	case "session_state_changed":
		if env.ParentToolUseID != "" || env.ParentAgentID != "" {
			return
		}
		p.turnMu.Lock()
		// Entering running ends the idle period before it: every idle the CLI
		// owed earlier results has been sent. CLI 2.1.270+ reports one idle for
		// several results after an interrupt or while background agents run, so
		// leftover debt would otherwise absorb a later abandoned turn's idle.
		if env.State == "running" && p.sessionState != "running" {
			p.pendingResultIdles = 0
		}
		p.sessionState = env.State
		p.turnMu.Unlock()
		if env.State == "idle" {
			p.turnMu.Lock()
			skipped := p.pendingResultIdles > 0
			if skipped {
				p.pendingResultIdles--
			}
			p.turnMu.Unlock()
			if skipped {
				return
			}
		}
		if env.State == "idle" && p.finishTurn() {
			select {
			case p.results <- turnResult{err: acp.NewInternalError("claude went idle without producing a result; partial output may be incomplete")}:
			default:
			}
		}

	case "model_refusal_fallback":
		if env.OriginalModel == "" || env.FallbackModel == "" {
			return
		}
		category := ""
		if env.RefusalCategory != "" {
			category = " (" + env.RefusalCategory + ")"
		}
		outcome := "The session will continue on " + env.FallbackModel + "."
		if env.Direction == "revert" {
			outcome = "The session stays on " + env.OriginalModel + "."
		}
		message := fmt.Sprintf("**Model fallback:** %s declined this request%s; retried with %s. %s", env.OriginalModel, category, env.FallbackModel, outcome)
		if env.RefusalExplanation != "" {
			message += "\n\n" + env.RefusalExplanation
		}
		_ = acp.Notify(ctx, conn, sid, acp.UpdateAgentMessageText(message))
		if env.Direction != "revert" {
			p.applyFallbackModel(ctx, conn, sid, env.FallbackModel)
		}

	case "status":
		if env.ParentToolUseID != "" || env.ParentAgentID != "" {
			return
		}
		var text string
		switch {
		case env.Status == "compacting":
			text = "Compacting context...\n\n"
		case env.CompactResult == "success":
			text = "Context compacted.\n\n"
		case env.CompactResult == "failed":
			text = "Compacting failed.\n\n"
		}
		if text != "" {
			p.markTurnOutput(false, true)
			_ = acp.Notify(ctx, conn, sid, acp.UpdateAgentMessageText(text))
		}

	case "compact_boundary":
		if env.ParentToolUseID != "" || env.ParentAgentID != "" {
			return
		}
		p.markTurnOutput(false, true)
		var postTokens *int
		if env.CompactMetadata != nil {
			postTokens = env.CompactMetadata.PostTokens
		}
		p.contextUsage.compact(postTokens)
		if update := p.contextUsage.update(0); update != nil {
			_ = acp.Notify(ctx, conn, sid, *update)
		}

	case "informational":
		var content string
		if json.Unmarshal(env.Content, &content) != nil || strings.TrimSpace(content) == "" {
			return
		}
		text := content
		if env.Level != "" && env.Level != "info" {
			text = "**" + strings.ToUpper(env.Level[:1]) + env.Level[1:] + ":** " + content
		}
		update := acp.UpdateAgentMessageText(text)
		update.AgentMessageChunk.Meta = acp.Meta{"claudeCode": map[string]any{"kind": "informational", "level": env.Level}}
		p.markTurnOutput(true, false)
		_ = acp.Notify(ctx, conn, sid, update)

	case "local_command_output":
		var out string
		if json.Unmarshal(env.Content, &out) == nil && strings.TrimSpace(out) != "" {
			p.markTurnOutput(true, false)
			_ = acp.Notify(ctx, conn, sid, acp.UpdateAgentMessageText(out))
		}

	case "permission_denied":
		toolCallID := env.ToolUseID
		if !p.emitted.has(toolCallID) {
			toolCallID = env.ParentToolUseID
		}
		if p.emitted.complete(toolCallID) {
			msg := "Permission denied"
			var detail string
			if json.Unmarshal(env.Message, &detail) == nil && detail != "" {
				msg = "Permission denied: " + detail
			}
			_ = conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.UpdateToolCall(acp.ToolCallId(toolCallID),
				acp.WithUpdateStatus(acp.ToolCallStatusFailed),
				acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(msg))}),
			)})
		}

	case "task_started":
		if env.TaskID != "" && env.ToolUseID != "" && p.tools[env.ToolUseID] != "Monitor" && env.TaskType != "local_monitor" {
			p.subagentMu.Lock()
			p.subagentParents[env.TaskID] = env.ToolUseID
			p.setTaskBackgroundedLocked(env.TaskID, env.IsBackgrounded)
			p.subagentMu.Unlock()
		}
	case "task_progress":
		if toolCallID := p.subagentParent(env.TaskID, env.ToolUseID); p.canReportTask(toolCallID, env.TaskType) {
			if note := taskProgressNote(env); note != "" {
				_ = conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.UpdateToolCall(acp.ToolCallId(toolCallID),
					acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(note))}),
				)})
			}
		}

	case "task_notification":
		if toolCallID := p.subagentParent(env.TaskID, env.ToolUseID); p.canReportTask(toolCallID, env.TaskType) && strings.TrimSpace(env.Summary) != "" {
			_ = conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.UpdateToolCall(acp.ToolCallId(toolCallID),
				acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(strings.TrimSpace(env.Summary)))}),
			)})
		}
		p.subagentMu.Lock()
		delete(p.subagentParents, env.TaskID)
		delete(p.backgroundTasks, env.TaskID)
		p.subagentMu.Unlock()
	case "task_updated":
		p.subagentMu.Lock()
		if env.Patch.Status == "completed" || env.Patch.Status == "failed" || env.Patch.Status == "killed" {
			delete(p.subagentParents, env.TaskID)
			delete(p.backgroundTasks, env.TaskID)
		} else if env.Patch.IsBackgrounded != nil {
			p.setTaskBackgroundedLocked(env.TaskID, *env.Patch.IsBackgrounded)
		}
		p.subagentMu.Unlock()
	}
}

func (p *claudeProc) setTaskBackgroundedLocked(taskID string, backgrounded bool) {
	if !backgrounded {
		delete(p.backgroundTasks, taskID)
		return
	}
	if p.backgroundTasks == nil {
		p.backgroundTasks = map[string]bool{}
	}
	p.backgroundTasks[taskID] = true
}

// runsInBackground reports whether a live background subagent was started by
// the Agent call agentToolUseID. A cancel leaves such a subagent running.
func (p *claudeProc) runsInBackground(agentToolUseID string) bool {
	p.subagentMu.Lock()
	defer p.subagentMu.Unlock()
	for taskID, parent := range p.subagentParents {
		if parent == agentToolUseID && p.backgroundTasks[taskID] {
			return true
		}
	}
	return false
}

// closeCancelledToolCalls ends the tool calls a cancelled turn left without a
// result. The interrupt reports root tools' results in the stream, but a
// subagent's interrupted result is written only to its own transcript, and a
// dead or dropped process reports nothing. While the process lives, calls of
// a background subagent stay open because that subagent keeps running.
func (p *claudeProc) closeCancelledToolCalls(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, keepBackground bool) {
	// A result can win the select even when EOF is already ready. Session
	// close also makes the process unavailable before its reader reports EOF.
	keepBackground = keepBackground && !p.isDead() && (p.session == nil || !p.session.isClosed())
	// session/cancel also cancels the prompt request's context. These reports
	// belong to that turn and must still reach the client before its response;
	// Notify bounds each write.
	ctx = context.WithoutCancel(ctx)
	closed := p.emitted.closeOpen(func(call openToolCall) bool {
		return keepBackground && call.parentToolUseID != "" && p.runsInBackground(call.parentToolUseID)
	})
	for _, call := range closed {
		u := acp.UpdateToolCall(acp.ToolCallId(call.id),
			acp.WithUpdateStatus(acp.ToolCallStatusFailed),
			acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("The turn was cancelled before this tool call returned a result."))}),
		)
		withClaudeToolMeta(&u, call.name, call.parentToolUseID)
		_ = acp.Notify(ctx, conn, sid, u)
	}
}

func (p *claudeProc) canReportTask(toolCallID, taskType string) bool {
	return p.emitted.has(toolCallID) && p.tools[toolCallID] != "Monitor" && taskType != "local_monitor"
}

func (p *claudeProc) handleToolProgress(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, env cliEnvelope) error {
	toolCallID := env.ToolUseID
	if !p.emitted.has(toolCallID) {
		toolCallID = env.ParentToolUseID
	}
	if !p.emitted.has(toolCallID) {
		return nil
	}
	name := env.ToolName
	if name == "" {
		name = p.tools[toolCallID]
	}
	update := acp.UpdateToolCall(acp.ToolCallId(toolCallID), acp.WithUpdateStatus(acp.ToolCallStatusInProgress))
	claudeMeta := map[string]any{"toolName": name, "toolResponse": map[string]any{"elapsedTimeSeconds": env.ElapsedTimeSeconds}}
	if env.SubagentType != "" {
		claudeMeta["toolResponse"].(map[string]any)["subagentType"] = env.SubagentType
	}
	if env.SubagentRetry != nil {
		claudeMeta["toolResponse"].(map[string]any)["subagentRetry"] = env.SubagentRetry
	}
	if update.ToolCallUpdate != nil {
		update.ToolCallUpdate.Meta = acp.PatchSet(acp.Meta{"claudeCode": claudeMeta})
	}
	return acp.Notify(ctx, conn, sid, update)
}

func (p *claudeProc) applyFallbackModel(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, fallback string) {
	modelID := fallback
	if m := resolveModel(p.models, fallback); m != nil {
		modelID = m.ID
	}

	p.session.mu.Lock()
	p.session.modelID = modelID
	p.session.modelOverride = false
	if m := findModel(p.models, modelID); m != nil && !acp.IsValidEffort(m.EffortLevels, p.session.effort) {
		p.session.effort = "default"
	}
	p.sig = p.session.spawnSigLocked()
	options := p.session.configOptionsLocked(p.models)
	p.session.mu.Unlock()

	_ = acp.Notify(ctx, conn, sid, acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{ConfigOptions: options}})
}

func (p *claudeProc) applyMode(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, modeID string) {
	if findMode(modeID) == nil {
		return
	}
	p.session.mu.Lock()
	changed := p.session.mode != modeID
	p.session.setModeLocked(modeID)
	p.sig = p.session.spawnSigLocked()
	options := p.session.configOptionsLocked(p.models)
	p.session.mu.Unlock()
	if !changed {
		return
	}
	// The mode is one of the session's options, which are always reported in full.
	_ = acp.Notify(ctx, conn, sid, acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{ConfigOptions: options}})
}

// A reply to merged user messages lists each of them in user_message_uuids.
func (r cliResult) answers(turnID string) bool {
	if r.UserMessageUUIDs != nil {
		return slices.Contains(r.UserMessageUUIDs, turnID)
	}
	if r.UserMessageUUID != "" {
		return r.UserMessageUUID == turnID
	}
	return !r.autonomous()
}

func (r cliResult) autonomous() bool {
	if r.Origin != nil {
		switch r.Origin.Kind {
		case "task-notification", "peer", "coordinator", "observer", "observer-activity":
			return true
		}
	}
	return false
}

func isSyntheticLoginMessage(m cliMessage) bool {
	return m.Model == "<synthetic>" && len(m.Content) == 1 && m.Content[0].Type == "text" &&
		requiresLogin(m.Content[0].Text)
}

func resultToTurn(line []byte) turnResult {
	var r cliResult
	_ = json.Unmarshal(line, &r)

	tr := resultOutcome(r)
	tr.usage = resultUsage(r)
	return tr
}

func resultOutcome(r cliResult) turnResult {
	if r.IsError && requiresLogin(r.Result) {
		return turnResult{err: acp.NewAuthRequired(r.Result)}
	}
	switch r.Subtype {
	case "success", "error_during_execution":
		if r.StopReason == "max_tokens" {
			return turnResult{stop: acp.StopReasonMaxTokens}
		}
		if r.StopReason == "refusal" {
			return turnResult{stop: acp.StopReasonRefusal}
		}
		if r.IsError {
			return turnResult{err: acp.NewInternalError(resultErrMessage(r))}
		}
		return turnResult{stop: acp.StopReasonEndTurn}
	case "error_max_budget_usd", "error_max_turns", "error_max_structured_output_retries":
		if r.IsError {
			return turnResult{err: acp.NewInternalError(resultErrMessage(r))}
		}
		return turnResult{stop: acp.StopReasonMaxTurnRequests}
	default:
		if r.IsError {
			return turnResult{err: acp.NewInternalError(resultErrMessage(r))}
		}
		return turnResult{stop: acp.StopReasonEndTurn}
	}
}

func resultUsage(r cliResult) *acp.Usage {
	if r.Usage == nil {
		return nil
	}
	u := *r.Usage
	cacheRead, cacheWrite := u.CacheReadInputTokens, u.CacheCreationInputTokens
	output := int64(u.OutputTokens)
	var thought *int64
	if d := u.OutputDetails; d != nil && d.ThinkingTokens != nil && *d.ThinkingTokens >= 0 && *d.ThinkingTokens <= output {
		thought = d.ThinkingTokens
		output -= *thought
	}
	return &acp.Usage{
		InputTokens:       int64(u.InputTokens),
		OutputTokens:      output,
		ThoughtTokens:     thought,
		CachedReadTokens:  new(int64(cacheRead)),
		CachedWriteTokens: new(int64(cacheWrite)),
		TotalTokens:       int64(u.InputTokens + u.OutputTokens + cacheRead + cacheWrite),
	}
}

func resultErrMessage(r cliResult) string {
	if msg := strings.Join(r.Errors, ", "); msg != "" {
		return msg
	}
	if r.Result != "" {
		return r.Result
	}
	return r.Subtype
}

func interruptRequest() controlInterrupt {
	return controlInterrupt{
		Type:      "control_request",
		RequestID: uuid.NewString(),
		Request:   controlInterruptBody{Subtype: "interrupt"},
	}
}

type streamWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *streamWriter) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.w.Write(append(b, '\n'))
	return err
}

func (s *session) cliArgsLocked() []string {

	args := append(slices.Clone(s.agent.args),
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--permission-prompt-tool", "stdio",
	)
	// ExitPlanMode can switch the running process to bypass only when the
	// capability was enabled at startup. This does not select bypass mode.
	if s.allowBypass {
		args = append(args, "--allow-dangerously-skip-permissions")
	}
	switch {
	case s.started:
		args = append(args, "--resume", string(s.id))
	case s.forkOnResume:
		args = append(args,
			"--resume", s.resumeFrom,
			"--session-id", string(s.id),
			"--fork-session",
		)
		if s.resumeAt != "" {
			args = append(args, "--resume-session-at", s.resumeAt)
		}
	case s.resumeFrom != "":
		args = append(args, "--resume", s.resumeFrom)
	default:
		args = append(args, "--session-id", string(s.id))
	}
	if s.pendingTitle != "" && !s.started {
		args = append(args, "--name", s.pendingTitle)
	}
	for _, d := range s.additionalDirs {
		args = append(args, "--add-dir", d)
	}
	if s.modelID != "" && s.modelID != "default" && (s.resumeFrom == "" || s.modelOverride) {
		args = append(args, "--model", s.modelID)
	}
	if s.effort != "" && s.effort != "default" {
		args = append(args, "--effort", s.effort)
	}
	mode := findMode(s.mode)
	if mode == nil {
		mode = findMode(defaultModeID)
	}
	args = append(args, "--permission-mode", mode.permissionMode)
	if s.fastMode != nil {
		// Merge into the flag supplied by Wingman. A second --settings flag
		// could discard the existing privacy and provider settings.
		i := slices.Index(args, "--settings")
		settings := map[string]json.RawMessage{}
		if i >= 0 && (i+1 >= len(args) || json.Unmarshal([]byte(args[i+1]), &settings) != nil || settings == nil) {
			return args
		}
		settings["fastMode"], _ = json.Marshal(*s.fastMode)
		raw, _ := json.Marshal(settings)
		if i >= 0 {
			args[i+1] = string(raw)
		} else {
			args = append(args, "--settings", string(raw))
		}
	}
	return args
}

func promptMessage(blocks []acp.ContentBlock) cliInput {
	in := cliInput{Type: "user", Message: cliInputMessage{Role: "user"}}
	add := func(c cliInputContent) { in.Message.Content = append(in.Message.Content, c) }
	var contextBlocks []cliInputContent
	for _, b := range blocks {
		switch {
		case b.Text != nil:
			add(cliInputContent{Type: "text", Text: b.Text.Text})
		case b.Image != nil:
			switch {
			case b.Image.Data != "":
				add(cliInputContent{Type: "image", Source: &cliInputImageSource{
					Type:      "base64",
					MediaType: b.Image.MimeType,
					Data:      b.Image.Data,
				}})
			case b.Image.Uri != nil && (strings.HasPrefix(*b.Image.Uri, "http://") || strings.HasPrefix(*b.Image.Uri, "https://")):
				add(cliInputContent{Type: "image", Source: &cliInputImageSource{Type: "url", URL: *b.Image.Uri}})
			}
		case b.ResourceLink != nil:
			add(cliInputContent{Type: "text", Text: formatResourceLink(b.ResourceLink.Name, b.ResourceLink.Uri)})
		case b.Resource != nil:
			resource := b.Resource.Resource
			switch {
			case resource.TextResourceContents != nil:
				r := resource.TextResourceContents
				add(cliInputContent{Type: "text", Text: formatResourceLink("", r.Uri)})
				contextBlocks = append(contextBlocks, cliInputContent{Type: "text", Text: fmt.Sprintf("\n<context ref=%q>\n%s\n</context>", r.Uri, r.Text)})
			case resource.BlobResourceContents != nil:
				r := resource.BlobResourceContents
				mimeType := "application/octet-stream"
				if r.MimeType != nil && *r.MimeType != "" {
					mimeType = *r.MimeType
				}
				if strings.HasPrefix(strings.ToLower(mimeType), "image/") && r.Blob != "" {
					add(cliInputContent{Type: "image", Source: &cliInputImageSource{
						Type: "base64", MediaType: mimeType, Data: r.Blob,
					}})
					break
				}
				add(cliInputContent{Type: "text", Text: formatResourceLink("", r.Uri)})
				contextBlocks = append(contextBlocks, cliInputContent{Type: "text", Text: fmt.Sprintf(
					"\n<context ref=%q mimeType=%q encoding=%q>\n%s\n</context>", r.Uri, mimeType, "base64", r.Blob,
				)})
			}
		}
	}
	in.Message.Content = append(in.Message.Content, contextBlocks...)
	return in
}

func formatResourceLink(name, uri string) string {
	if name != "" {
		return fmt.Sprintf("[@%s](%s)", name, uri)
	}
	if path, ok := strings.CutPrefix(uri, "file://"); ok {
		return fmt.Sprintf("[@%s](%s)", filepath.Base(path), uri)
	}
	return uri
}

// requiresLogin tells a missing, expired or revoked login by the CLI's text
// for it. A 403 without a revoked token comes from a firewall or an access
// rule, and an invalid API key from the environment: a login changes neither.
func requiresLogin(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "run /login") || strings.HasPrefix(text, "failed to authenticate") &&
		(strings.Contains(text, "api error: 401") || strings.Contains(text, "log in again"))
}

// A caller can supply --settings as a filename. Do not replace that file.
func canConfigureFastMode(args []string) bool {
	i := slices.Index(args, "--settings")
	if i < 0 {
		return true
	}
	var settings map[string]json.RawMessage
	return i+1 < len(args) && json.Unmarshal([]byte(args[i+1]), &settings) == nil && settings != nil
}
