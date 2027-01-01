package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agents"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/google/uuid"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/singleflight"
)

type WorkspaceScope struct {
	WorkspaceID string `json:"workspaceId"`
	InstanceID  string `json:"instanceId"`
}

type AgentEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func supportsDelete(a code.Agent) bool {
	if d, ok := a.(interface{ SupportsDelete() bool }); ok {
		return d.SupportsDelete()
	}
	return true
}

type SessionRef struct {
	WorkspaceID string `json:"workspaceId"`
	BackendID   string `json:"backendId"`
	SessionID   string `json:"sessionId"`
}

func workspaceScope(root string) WorkspaceScope {
	return WorkspaceScope{WorkspaceID: workspaceID(root), InstanceID: uuid.NewString()}
}

// workspaceID identifies a project by its opened root, independent of legacy disk layout.
func workspaceID(root string) string {
	sum := sha256.Sum256([]byte(canonicalPath(root)))
	return hex.EncodeToString(sum[:])
}

func (s *Project) InstanceID() string { return s.scope.InstanceID }

// Each backend owns its agent, turn manager, and session controllers for its project's lifetime.
type backendRuntime struct {
	Project        *Project
	id             string
	agent          code.Agent
	turns          *code.TurnManager
	mu             sync.Mutex // protects sessions and task pumps
	sessions       map[string]*sessionController
	taskPumps      map[*task.Registry]bool
	modelDiscovery singleflight.Group
}

func (s *Project) bindBackend(id string, a code.Agent) *backendRuntime {
	b := &backendRuntime{Project: s, id: id, agent: a, sessions: map[string]*sessionController{}}
	if ui, ok := a.(interface{ SetUI(code.UI) }); ok {
		ui.SetUI(b)
	}
	if bridge, ok := a.(code.HostToolBridge); ok {
		bridge.EnableHostTools()
	}
	b.turns = code.NewTurnManager(tool.WithProgressSink(s.ctx, b.onToolProgress), a, b.handleTurnEvent)
	if source, ok := a.(code.SessionUpdateSource); ok {
		source.SetSessionUpdateHandler(func(sid string) {
			if sid == "" {
				return
			}
			b.session(sid).refreshSettings()
			b.Project.workspaceChanged(Frame{Type: EvtSkillsChanged})
		})
	}
	return b
}

// backendEntry holds either a running backend or its shared startup. Startup
// publishes runtime and err by closing done; failures are removed for retry.
type backendEntry struct {
	done    chan struct{}
	runtime *backendRuntime
	err     error
}

// backend resolves an agent provider, reporting an unknown one as AHP's
// ProviderNotFound rather than a startup failure.
func (p *Project) backend(provider string) (*backendRuntime, error) {
	b, err := p.resolveBackend(provider, func(ctx context.Context) (code.Agent, error) {
		return agents.NewExternal(ctx, p.workspace, provider)
	})
	if err == nil {
		return b, nil
	}
	known := provider == code.BuiltinAgentName
	if p.workspace != nil && !known {
		external, _ := agents.Available()
		known = slices.ContainsFunc(external, func(a agents.Registration) bool { return a.ID == provider })
	}
	if !known {
		return nil, &ahp.Error{Code: int(types.ErrorCodeProviderNotFound), Message: "unknown agent provider: " + provider}
	}
	return nil, err
}

func (s *Project) resolveBackend(id string, create func(context.Context) (code.Agent, error)) (*backendRuntime, error) {
	s.backendsMu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.backendsMu.Unlock()
		return nil, err
	}
	if id == "" {
		s.backendsMu.Unlock()
		return nil, errors.New("backend id required")
	}
	if entry := s.backends[id]; entry != nil {
		runtime := entry.runtime
		s.backendsMu.Unlock()
		if runtime != nil {
			return runtime, nil
		}
		select {
		case <-entry.done:
			return entry.runtime, entry.err
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		}
	}
	entry := &backendEntry{done: make(chan struct{})}
	s.backends[id] = entry
	// Reserve before releasing the registry lock so Close joins late startup.
	s.background.Add(1)
	s.backendsMu.Unlock()
	defer s.background.Done()
	a, err := create(s.ctx)
	s.backendsMu.Lock()
	if err == nil {
		err = s.ctx.Err()
	}
	if err == nil {
		entry.runtime = s.bindBackend(id, a)
	} else {
		delete(s.backends, id)
	}
	entry.err = err
	close(entry.done)
	s.backendsMu.Unlock()
	if err != nil && a != nil {
		_ = a.Close()
	}
	// The root lists the models and capabilities of started agents.
	if err == nil && s.host != nil {
		s.host.publishAgents()
	}
	return entry.runtime, entry.err
}

// discard forgets a controller that never loaded, such as one for an
// unknown session id, so lookups cannot grow the session map.
func (b *backendRuntime) discard(id string, c *sessionController) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	discard := c.chat == nil && (c.state.Status == sessionLoading || c.state.Status == sessionError)
	c.mu.Unlock()
	if !discard {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sessions[id] == c {
		delete(b.sessions, id)
	}
}

func (b *backendRuntime) session(id string) *sessionController {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c := b.sessions[id]; c != nil {
		return c
	}
	c := newSessionController(b, id)
	b.sessions[id] = c
	return c
}

type Command struct {
	requireIdle bool
	tui         bool                             // use the terminal's skill catalog for this message
	wait        bool                             // steering that waits for a turn instead of starting one
	parent      trace.SpanContext                // the client's span that the turn belongs to
	sync        bool                             // settings that its AHP chat wants when they run
	option      *types.ConfirmationOption        // the approval option an AHP client chose
	answers     map[string]types.ChatInputAnswer // an AHP client's answers with its drafts, as its reducer keeps them

	ID         string               `json:"id"`
	Type       string               `json:"type"`
	InputID    string               `json:"inputId,omitempty"`
	Text       string               `json:"text,omitempty"`
	Context    []string             `json:"context,omitempty"` // model-only attachment text, read before the input
	Message    json.RawMessage      `json:"message,omitempty"` // the input in its client's own form
	Files      []string             `json:"files,omitempty"`
	Images     []string             `json:"images,omitempty"`
	Intent     code.TurnInputIntent `json:"intent,omitempty"`
	Order      []string             `json:"order,omitempty"`
	PromptID   string               `json:"promptId,omitempty"`
	Action     string               `json:"action,omitempty"`
	Content    map[string]any       `json:"content,omitempty"`
	Model      *string              `json:"model,omitempty"`
	Effort     *string              `json:"effort,omitempty"`
	Mode       *string              `json:"mode,omitempty"`
	Unattended *bool                `json:"unattended,omitempty"`
	Source     string               `json:"source,omitempty"`
	Title      string               `json:"title,omitempty"`
}

type Receipt struct {
	Ref SessionRef `json:"ref"`
}

type commandReceipt struct {
	fingerprint [32]byte
	receipt     Receipt
	err         error
	done        chan struct{}
}

func commandFingerprint(command Command) [32]byte {
	data, _ := json.Marshal(command)
	return sha256.Sum256(data)
}

// createSession creates a native session, or forks one. Callers own retries:
// AHP creation is serialised per URI and recorded in the session's alias.
func (b *backendRuntime) createSession(command Command) commandReceipt {
	failure := func(message string) commandReceipt {
		return commandReceipt{err: errors.New(message)}
	}
	if !b.Project.beginOperation() {
		return commandReceipt{err: errWorkspaceClosed}
	}
	defer b.Project.operations.Done()
	if command.Type != "create" && command.Type != "fork" {
		return failure("create or fork command required")
	}
	forker, canFork := b.agent.(code.SessionForker)
	if command.Type == "fork" && (!canFork || command.Source == "") {
		return failure("fork requires a source session on an agent that supports forking")
	}
	var id string
	var err error
	if command.Type == "fork" && command.InputID != "" {
		through, ok := b.agent.(code.SessionTurnForker)
		if !ok {
			return failure("agent cannot fork through an earlier turn")
		}
		id, err = through.ForkSessionThrough(code.WithSessionID(b.Project.ctx, command.Source), command.Source, command.InputID, command.Title)
	} else if command.Type == "fork" {
		id, err = forker.ForkSession(code.WithSessionID(b.Project.ctx, command.Source), command.Source, command.Title)
	} else {
		id, err = b.agent.NewSession(b.Project.ctx)
	}
	if err != nil {
		return commandReceipt{err: err}
	}
	c := b.session(id)
	c.opMu.Lock()
	receipt := Receipt{Ref: c.ref}
	c.replaceHistory()
	c.mu.Lock()
	c.state.Status = sessionReady
	c.publishStateLocked()
	c.mu.Unlock()
	c.opMu.Unlock()
	c.refreshSettings()
	b.ensureTaskPump(id)
	return commandReceipt{receipt: receipt}
}

// All commands share one receipt ledger, including prompts. Reserve IDs before
// waiting on opMu so an in-flight operation cannot have its ID reused to answer
// its own prompt. Never hold a receipt/projection lock while doing backend I/O.
func (c *sessionController) command(ctx context.Context, command Command) commandReceipt {
	fingerprint := commandFingerprint(command)
	c.mu.Lock()
	if previous := c.receipts[command.ID]; previous != nil {
		c.mu.Unlock()
		if previous.fingerprint != fingerprint {
			return commandReceipt{err: errors.New("request id reused with different content")}
		}
		select {
		case <-previous.done:
			return *previous
		case <-ctx.Done():
			return commandReceipt{err: ctx.Err()}
		case <-c.backend.Project.ctx.Done():
			return commandReceipt{err: errWorkspaceClosed}
		}
	}
	record := &commandReceipt{fingerprint: fingerprint, done: make(chan struct{}), receipt: Receipt{Ref: c.ref}}
	c.receipts[command.ID] = record
	c.receiptOrder = append(c.receiptOrder, command.ID)
	c.pruneReceiptsLocked()
	c.mu.Unlock()
	defer close(record.done)
	var err error
	if command.Type == "prompt_response" {
		err = c.resolvePrompt(command)
	} else {
		c.opMu.Lock()
		defer c.opMu.Unlock()
		err = c.loadLocked()
		if err == nil {
			err = c.execute(command)
		}
	}
	record.err = err
	return *record
}

const receiptLimit = 1024

// pruneReceiptsLocked forgets the oldest completed receipts beyond the limit;
// in-flight ones stay so their IDs cannot be reused. Caller holds mu.
func (c *sessionController) pruneReceiptsLocked() {
	for i := 0; len(c.receipts) > receiptLimit && i < len(c.receiptOrder); {
		id := c.receiptOrder[i]
		select {
		case <-c.receipts[id].done:
			delete(c.receipts, id)
			c.receiptOrder = slices.Delete(c.receiptOrder, i, i+1)
		default:
			i++
		}
	}
}

// cuttable reports whether the agent's history holds an input, after whose turn it can be cut.
func (c *sessionController) cuttable(inputID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.compactionsLocked()[inputID] && slices.ContainsFunc(c.entries, func(e TranscriptEntry) bool { return e.Type == "user" && e.InputID == inputID })
}

// compactionsLocked are the inputs of compaction turns, which the agent's history has no input for. Caller holds c.mu.
func (c *sessionController) compactionsLocked() map[string]bool {
	compactions := map[string]bool{}
	for _, turn := range c.hostTurns {
		if turn.compact {
			compactions[turn.entries[0].InputID] = true
		}
	}
	return compactions
}

func (c *sessionController) execute(command Command) error {
	b, sid := c.backend, c.ref.SessionID
	if err := b.Project.ctx.Err(); err != nil {
		return err
	}
	switch command.Type {
	case "send", "queue_update":
		id := command.ID
		if command.Type == "queue_update" {
			id = command.InputID
		}
		input := code.TurnInput{ID: id, Intent: command.Intent, Wait: command.wait, TraceParent: command.parent, Origin: "user", Context: command.Context, Display: &code.TurnInputDisplay{Text: command.Text, Files: command.Files, Images: command.Images, Source: command.Message}}
		if _, canCompact := b.agent.(code.Compactor); canCompact && isCompactCommand(command.Text) {
			input.Compact = true
			if focus := compactFocus(command.Text); focus != "" {
				input.Content = []harness.Content{{Text: focus}}
			}
		} else {
			content, err := b.buildInput(sid, command)
			if err != nil {
				return err
			}
			input.Content = content
		}
		// A queue recovered after a restart waits for the user; sending continues
		// it, after the input when that input must start now.
		if command.Type == "send" && !command.wait && !command.requireIdle && b.turns.Snapshot(sid).Paused {
			b.turns.Resume(sid)
		}
		var err error
		switch {
		case command.Type == "queue_update":
			err = b.turns.ReplaceQueued(sid, id, input)
		case command.requireIdle:
			_, err = b.turns.Start(b.Project.ctx, sid, input)
		default:
			_, err = b.turns.Submit(b.Project.ctx, sid, input)
		}
		if err != nil {
			return err
		}
		b.ensureTaskPump(sid)
	case "queue_remove":
		if err := b.turns.RemoveQueued(sid, command.InputID); err != nil {
			return err
		}
	case "queue_reorder":
		if err := b.turns.ReorderQueued(sid, command.Order); err != nil {
			return err
		}
	case "cancel":
		// Stopping a turn also drops what was queued behind it.
		if err := b.turns.CancelTurn(sid, command.InputID, true); err != nil {
			return err
		}
	case "settings":
		if command.sync {
			if err := c.wantedSettings(&command); err != nil {
				return err
			}
		}
		ctx := code.WithSessionID(b.Project.ctx, sid)
		// Always refresh, including partial failures or provider-normalized values.
		defer c.refreshSettings()
		if command.Model != nil {
			if err := b.agent.SetModel(ctx, sid, *command.Model); err != nil {
				return err
			}
		}
		if command.Effort != nil {
			if err := b.agent.SetEffort(ctx, sid, *command.Effort); err != nil {
				return err
			}
		}
		if command.Mode != nil {
			if err := b.agent.SetMode(ctx, sid, *command.Mode); err != nil {
				return err
			}
		}
		if command.Unattended != nil {
			policy, ok := b.agent.(code.UnattendedAgent)
			if !ok {
				return errors.ErrUnsupported
			}
			if err := policy.SetUnattended(ctx, sid, *command.Unattended); err != nil {
				return err
			}
		}
	case "truncate":
		truncator, ok := b.agent.(code.SessionTruncator)
		if !ok {
			return errors.ErrUnsupported
		}
		if command.InputID != "" && !c.cuttable(command.InputID) {
			return errors.New("history can only be cut after a turn of the conversation")
		}
		// What runs or waits belongs to the history that goes.
		if err := b.turns.StopSession(b.Project.ctx, sid); err != nil {
			return err
		}
		if err := truncator.TruncateSession(b.Project.ctx, sid, command.InputID); err != nil {
			return err
		}
		kept := len(transcriptEntries(b.agent.Messages(sid)))
		c.mu.Lock()
		c.hostTurns = slices.DeleteFunc(c.hostTurns, func(turn hostTurn) bool { return turn.at >= kept })
		// The outcome of the last turn stays with it.
		if c.lastInput != command.InputID {
			c.lastOutcome, c.lastInput, c.state.Error = "", "", nil
		}
		c.mu.Unlock()
		c.refreshSettings() // the usage of the dropped turns goes with them
		c.replaceHistory()
	case "delete":
		if !supportsDelete(b.agent) {
			return errors.ErrUnsupported
		}
		// A terminal tombstone is retained for this server lifetime. Late callbacks
		// cannot recreate a deleted view or admit a new input under the old identity.
		if err := b.turns.StopSession(b.Project.ctx, sid); err != nil {
			return err
		}
		if err := b.agent.DeleteSession(b.Project.ctx, sid); err != nil {
			return err
		}
		c.mu.Lock()
		for _, prompt := range c.prompts {
			prompt.reply <- Command{Action: "cancel"}
		}
		c.prompts = map[string]pendingPrompt{}
		c.state.Status = sessionDeleted
		c.state.Phase = "idle"
		c.state.PendingInputs = []TurnQueueEntry{}
		c.state.Prompts = []PromptView{}
		c.publishStateLocked()
		c.mu.Unlock()
	default:
		return fmt.Errorf("unknown session command %q", command.Type)
	}
	b.sendTurnSnapshot(sid)
	return nil
}

func (b *backendRuntime) onToolProgress(ctx context.Context, callID, text string) {
	if sid := code.SessionIDFromContext(ctx); sid != "" {
		b.sendSession(sid, Frame{Type: EvtToolProgress, ID: callID, Text: text})
	}
}
