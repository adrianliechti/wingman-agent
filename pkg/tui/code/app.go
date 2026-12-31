package code

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/go-cli/ansi"
	"github.com/adrianliechti/go-cli/clipboard"
	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/settings"
	"github.com/adrianliechti/wingman-agent/pkg/text"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

var _ code.UI = (*App)(nil)

type App struct {
	ctx   context.Context
	agent code.Agent
	term  *tui.Terminal

	queue    chan func()
	quit     chan struct{}
	quitOnce sync.Once

	sessionMu    sync.Mutex
	sessionID    string
	sessionEpoch uint64

	phase                atomic.Int32
	pendingPhase         atomic.Pointer[phaseUpdate]
	phaseStart           time.Time
	metadataPending      atomic.Bool
	skillRefreshPending  bool // Owned by the UI loop, including completion updates.
	skillRefreshAt       time.Time
	scheduleCountPending bool
	scheduleCountAt      time.Time
	scheduleCountSession string
	scheduleCount        int
	queueDirty           atomic.Bool

	spinnerFrame int
	quitDeadline time.Time
	termFocused  bool
	wasStreaming bool
	motion       tuiMotion

	// footerHint is a transient warning shown in the footer instead of the
	// key hints; it clears on the next input action or when it expires.
	footerHint string
	toast      *toast

	branch   string
	branchAt time.Time

	agents    *AgentSource
	devices   *DeviceSource
	following bool // a turn of another device

	showWelcome bool

	editor  *Editor
	popup   *Popup
	overlay Overlay

	diffPanel        diffPanel
	diffPanelShowing bool
	mouse            mouseLayout

	// cmdTokenStart is the rune index of the slash token driving the command
	// popup; cmdPopupInline tracks which command set the popup was built for.
	cmdTokenStart  int
	cmdPopupInline bool

	selecting bool
	selAnchor selPos
	selHead   selPos
	selActive bool

	chat          []string
	chatScroll    int
	follow        bool
	lastChatRows  int
	lastMaxScroll int
	lastTopPad    int

	printed            int
	flow               cellFlow
	annotations        []chatAnnotation
	historyRevision    uint64
	historyRevisionSet bool

	// turnBase is the message count already covered by earlier separators;
	// turn work is derived from the history beyond it, so replaying the chat
	// (resume, rebuild) cannot skew the numbers.
	turnBase  int
	turnStart time.Time

	pendingEchoMu sync.Mutex
	pendingEcho   []pendingEchoItem

	elicitOnce    sync.Once
	elicitGate    chan struct{}
	dismissPrompt func()
	promptActive  bool
	askActive     bool
	askQuiet      bool // see lineQuestion
	askMessage    string
	askHeader     []string
	askResponse   chan string

	inputTokens       int64
	outputTokens      int64
	lastInputTokens   int64
	contextWindow     int64
	usageVisibleUntil time.Time

	pendingFiles []string
	pendingChats []code.ChatRef

	// Clipboard functions are injectable so UI behavior can be tested without
	// reading from or writing to the host clipboard.
	clipboardRead  func() (clipboard.Content, error)
	clipboardWrite func(string) (confirmed bool, err error)
	copies         sync.WaitGroup
	copying        sync.Mutex
	copyID         atomic.Int64

	voice        voiceState
	conversation *tuiConversation

	turns           *code.TurnManager
	queuePaused     bool
	queueCount      int
	editingQueueID  string
	beforeQueueEdit *composerState
	drafts          *draftStore
	draftChangedAt  time.Time
	draftPending    bool
	operation       operationKind
	operationCancel context.CancelFunc

	taskPumpStop chan struct{}

	renderRequests chan struct{}
	dirty          bool

	streamStateMu   sync.Mutex
	streamCurrent   streamSnapshot
	streamHistory   []streamSnapshot
	streamCellCache []streamCellCache
}

// streamSnapshot is one ordered piece of an in-flight turn. ACP commits the
// complete transcript only when the turn ends, so displaced snapshots remain
// visible until committed history replaces them.
type streamSnapshot struct {
	userText      string
	toolID        string
	toolName      string
	toolArgs      string
	toolHint      string
	toolPartial   bool
	toolProgress  string
	toolResult    *harness.ToolResult
	text          string
	textID        string
	reasoning     string
	reasoningID   string
	reasoningPart int
	// reasoningPartStart locates the current summary part within reasoning so
	// a heading split across deltas can be extracted without a second buffer.
	reasoningPartStart  int
	reasoningHeadings   string
	reasoningHeadingSet bool
	retryAttempt        bool
}

type toast struct {
	message   string
	color     ansi.Color
	expiresAt time.Time
}

type pendingEchoItem struct {
	ID    string
	Text  string
	State code.TurnInputState
}

// chatAnnotation is a chat cell that is not derived from the message history
// (recap, resume banner); rebuilds re-render it at its recorded position
// instead of silently dropping it.
type chatAnnotation struct {
	afterMessages int
	render        func(width int) []string
}

// New borrows the agent and workspace. The host closes them after Run returns.
func New(ctx context.Context, coderAgent code.Agent, sessionID string) *App {
	saveExecutablePath()

	hasMessages := sessionID != "" && len(coderAgent.Messages(sessionID)) > 0

	a := &App{
		ctx:   ctx,
		agent: coderAgent,
		term:  tui.NewTerminal(),

		queue:          make(chan func(), 64),
		quit:           make(chan struct{}),
		renderRequests: make(chan struct{}, 1),

		sessionID:    sessionID,
		sessionEpoch: 1,
		turnBase:     len(coderAgent.Messages(sessionID)),
		showWelcome:  !hasMessages && os.Getenv("WINGMAN_CALLER") != "vscode",

		editor:      NewEditor(),
		follow:      true,
		termFocused: true,
		motion:      newTUIMotion(),
	}

	a.turns = code.NewTurnManager(tool.WithProgressSink(ctx, a.onToolProgress), coderAgent, a.handleTurnEvent)
	a.drafts = newDraftStore(coderAgent.Workspace(), coderAgent.Name())
	a.restoreDraft(a.drafts.Get(sessionID))
	if coderAgent.Workspace().MemoryPath != "" {
		if preferences, err := settings.Load(); err == nil {
			a.diffPanel.hidden = preferences.TUIDiffPanelHidden
		}
	}
	a.syncQueuedInputs()
	setAgentUI(coderAgent, a)
	if source, ok := coderAgent.(code.SessionUpdateSource); ok {
		source.SetSessionUpdateHandler(a.onSessionUpdate)
	}

	return a
}

// onToolProgress receives live status text for active current or archived
// tool calls. Archived calls occur when ACP runs tools in parallel.
func (a *App) onToolProgress(ctx context.Context, callID, text string) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if id := code.SessionIDFromContext(ctx); id != "" && id != a.sessionID {
		return
	}
	a.streamStateMu.Lock()
	updated := false
	if callID == a.streamCurrent.toolID && a.streamCurrent.toolResult == nil {
		a.streamCurrent.toolProgress = text
		updated = true
	} else {
		for i := len(a.streamHistory) - 1; i >= 0; i-- {
			if callID == a.streamHistory[i].toolID && a.streamHistory[i].toolResult == nil {
				a.streamHistory[i].toolProgress = text
				updated = true
				break
			}
		}
	}
	a.streamStateMu.Unlock()
	if updated {
		a.requestRender()
	}
}

// WithTerminal replaces the terminal, used by tests.
func (a *App) WithTerminal(t *tui.Terminal) {
	a.term = t
}

// activateSession changes the session and resets all state that belongs to
// the previous turn. The epoch prevents already-queued UI callbacks from an
// older activation of the same session from rendering later.
func (a *App) activateSession(id string) {
	a.resolveVoicePending()
	a.endVoice()
	a.endConversation()
	if a.dismissPrompt != nil {
		a.dismissPrompt()
	}
	a.saveCurrentDraft()
	a.editingQueueID = ""
	a.beforeQueueEdit = nil
	a.sessionMu.Lock()
	a.sessionID = id
	a.sessionEpoch++
	a.pendingPhase.Store(nil)
	a.metadataPending.Store(false)
	a.clearStreamingState()
	a.setPhase(PhaseIdle)
	a.sessionMu.Unlock()

	a.printed = 0
	a.flow = cellFlow{}
	a.annotations = nil
	a.historyRevision = 0
	a.historyRevisionSet = false
	a.resetTurnStats()
	a.usageVisibleUntil = time.Time{}
	a.pendingEchoMu.Lock()
	a.pendingEcho = nil
	a.pendingEchoMu.Unlock()
	a.clearPendingContent()
	if a.editor != nil {
		a.editor.SetText("")
	}
	if a.drafts != nil {
		a.restoreDraft(a.drafts.Get(id))
	}
	a.syncQueuedInputs()
	a.motion = tuiMotion{enabled: a.motion.enabled}
	a.refreshUsage()
	a.following = false
	a.followTurn()
	if agent, ok := a.remote(); ok {
		agent.Show(id)
	}

	a.startTaskPump()
}

func (a *App) onSessionUpdate(id string) {
	a.withCurrentSession(id, func() {
		// Updates may also arrive synchronously from a settings command on the
		// UI thread. Schedule one refresh without waiting for space in its queue.
		a.metadataPending.Store(true)
		a.requestRender()
	})
}

func (a *App) refreshMetadata() {
	if a.queueDirty.Swap(false) {
		a.syncQueuedInputs()
	}
	if !a.metadataPending.Swap(false) {
		return
	}
	a.refreshUsage()
	a.followTurn()
	a.refreshPicker()
	if a.popup != nil && a.popup.kind == popupCommands && a.editor != nil {
		a.popup = nil
		a.syncCommandPopup()
	}
}

// startTaskPump forwards background-agent completions of the current session
// into the turn queue. Only run on the UI loop. The previous pump stops;
// undelivered events stay buffered in the registry for a later pump.
func (a *App) startTaskPump() {
	if a.taskPumpStop != nil {
		close(a.taskPumpStop)
		a.taskPumpStop = nil
	}

	if a.agent == nil {
		return
	}

	sessionID := a.sessionID
	provider, ok := a.agent.(taskProvider)
	if !ok {
		return
	}
	reg := provider.Tasks(sessionID)
	if reg == nil {
		return
	}

	stop := make(chan struct{})
	a.taskPumpStop = stop

	go func() {
		for {
			select {
			case <-stop:
				return
			case <-a.quit:
				return
			case ev := <-reg.Events():
				// Completions that piled up (parallel agents, or while the
				// pump was detached) deliver as one turn, not one turn each.
				batch := []task.Event{ev}
				for {
					select {
					case more := <-reg.Events():
						batch = append(batch, more)
						continue
					default:
					}
					break
				}
				a.deliverTaskResults(sessionID, batch)
			}
		}
	}()
}

func taskResultColor(status task.Status) ansi.Color {
	switch status {
	case task.StatusFailed:
		return theme.Default.Red
	case task.StatusStopped:
		return theme.Default.Yellow
	default:
		return theme.Default.Green
	}
}

// deliverTaskResults surfaces finished background agents: a status notice per
// agent for the user, and one hidden steer/follow-up turn so the model
// receives the results — injected mid-turn when one is active, as a new turn
// otherwise.
func (a *App) deliverTaskResults(sessionID string, batch []task.Event) {
	a.post(func() {
		if a.sessionID != sessionID {
			return
		}
		a.flushToolGap()
		for _, ev := range batch {
			a.appendChat(cellNotice(ev.Notice(), taskResultColor(ev.Status), a.width()))
		}
		a.invalidate()
	})

	var blocks []string
	for _, ev := range batch {
		blocks = append(blocks, ev.Notification())
	}

	first := batch[0]
	id := "task-" + first.Key()

	_, err := a.turns.Submit(a.ctx, sessionID, code.TurnInput{
		ID:     id,
		Intent: code.TurnInputSteer,
		Content: []harness.Content{{
			Text:   strings.Join(blocks, "\n\n"),
			Hidden: true,
		}},
	})
	if err != nil {
		a.post(func() {
			if a.sessionID != sessionID {
				return
			}
			a.appendChat(cellNotice(fmt.Sprintf("Could not deliver background agent results: %v (use agent_output to retrieve them)", err), theme.Default.Red, a.width()))
		})
	}
}

func (a *App) withCurrentSession(id string, fn func()) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if a.sessionID == id {
		fn()
	}
}

func saveExecutablePath() {
	path := os.Getenv("WINGMAN_PATH")

	if path == "" {
		exe, err := os.Executable()
		if err != nil {
			return
		}

		path = exe
	}

	if path == "" {
		return
	}

	dir, err := layout.WingmanPath()
	if err != nil {
		return
	}

	os.MkdirAll(dir, 0755)

	os.WriteFile(filepath.Join(dir, "path"), []byte(path), 0644)
}

// post schedules fn on the UI loop from any goroutine.
func (a *App) post(fn func()) {
	var contextDone <-chan struct{}
	if a.ctx != nil {
		contextDone = a.ctx.Done()
	}
	select {
	case a.queue <- fn:
	case <-a.quit:
	case <-contextDone:
	}
}

func (a *App) invalidate() {
	a.dirty = true
}

func (a *App) stop() {
	a.quitOnce.Do(func() {
		close(a.quit)
	})
}

func (a *App) setFooterHint(hint string) {
	a.footerHint = hint
	a.invalidate()
}

const (
	toastDuration = 2500 * time.Millisecond
)

func (a *App) showToast(message string, color ansi.Color) {
	a.toast = &toast{message: commandLine(message), color: color, expiresAt: time.Now().Add(toastDuration)}
	a.invalidate()
}

// Warn shows a non-fatal agent warning, such as truncated project
// instructions, as a transcript notice that survives chat rebuilds.
func (a *App) Warn(sessionID, message string) {
	a.Notice(sessionID, code.Notice{Severity: "warning", Message: message})
}

func (a *App) Notice(sessionID string, notice code.Notice) {
	a.post(func() {
		if a.sessionID != sessionID {
			return
		}
		a.appendAnnotation(func(width int) []string {
			color := theme.Default.Foreground
			switch notice.Severity {
			case "warning":
				color = theme.Default.Yellow
			case "error":
				color = theme.Default.Red
			}
			return cellNotice(notice.String(), color, width)
		})
	})
}

func (a *App) expireToast(now time.Time) {
	if a.toast == nil || now.Before(a.toast.expiresAt) {
		return
	}
	a.toast = nil
	a.invalidate()
}

const usagePeekDuration = 4 * time.Second

func (a *App) revealUsage(now time.Time) {
	if a.inputTokens == 0 && a.outputTokens == 0 {
		return
	}
	a.usageVisibleUntil = now.Add(usagePeekDuration)
}

func (a *App) expireUsage(now time.Time) {
	if a.usageVisibleUntil.IsZero() || now.Before(a.usageVisibleUntil) {
		return
	}
	a.usageVisibleUntil = time.Time{}
	a.invalidate()
}

func (a *App) runningTaskCount() int {
	if provider, ok := a.agent.(taskProvider); ok {
		return provider.RunningTaskCount()
	}
	return 0
}

func backgroundQuitHint(running int, retry string) string {
	if running == 1 {
		return "1 background agent is still running — " + retry + " to exit and stop it"
	}
	return fmt.Sprintf("%d background agents are still running — %s to exit and stop them", running, retry)
}

func (a *App) ctrlCQuitHint() string {
	if running := a.runningTaskCount(); running > 0 {
		return backgroundQuitHint(running, "press ctrl+c again")
	}
	return "Press ctrl+c again to exit"
}

const quitConfirmWindow = 3 * time.Second

// gateQuit arms the quit confirmation on the first attempt and admits the
// next attempt within the confirmation window.
func (a *App) gateQuit(warning string) bool {
	now := time.Now()
	if now.Before(a.quitDeadline) {
		a.disarmQuitGate()
		return true
	}

	a.quitDeadline = now.Add(quitConfirmWindow)
	a.setFooterHint(warning)
	return false
}

// disarmQuitGate retires the confirmation window and its footer hint as one
// state, so the hint on screen is always truthful about what the next quit
// attempt does.
func (a *App) disarmQuitGate() {
	if a.quitDeadline.IsZero() && a.footerHint == "" {
		return
	}
	a.quitDeadline = time.Time{}
	a.setFooterHint("")
}

func (a *App) expireQuitGate(now time.Time) {
	if a.quitDeadline.IsZero() || now.Before(a.quitDeadline) {
		return
	}
	a.disarmQuitGate()
}

// confirmQuit returns whether quitting may proceed. With background agents
// still running it warns and defers to ctrl+c for confirmation — the one quit
// gesture that involves no typing, so it cannot disarm the gate on the way in.
func (a *App) confirmQuit() bool {
	running := a.runningTaskCount()
	if running == 0 {
		return true
	}
	return a.gateQuit(backgroundQuitHint(running, "press ctrl+c"))
}

func (a *App) saveSession() {
	a.saveSessionID(a.sessionID)
}

func (a *App) saveSessionID(sessionID string) {
	if saver, ok := a.agent.(sessionSaver); ok {
		_ = saver.Save(sessionID)
	}
}

func (a *App) Run() error {
	if err := a.term.Start(); err != nil {
		return err
	}

	defer a.term.Stop()
	a.term.SetTitle(a.terminalTitle())
	a.term.EnableMouse(true)

	startupCtx, cancelStartup := context.WithCancel(a.ctx)
	var startup sync.WaitGroup
	defer func() {
		cancelStartup()
		startup.Wait()
	}()
	a.setPhase(PhasePreparing)

	if fetcher, ok := a.agent.(modelFetcher); ok {
		startup.Go(func() {
			err := fetcher.FetchModels(startupCtx)
			if startupCtx.Err() == nil {
				a.post(func() {
					if err != nil {
						message := err.Error()
						if _, remote := a.remote(); !remote && providerInUse() == "" {
							message += "\n\nChoose a provider with /settings provider."
						}
						a.appendChat(cellError("Model discovery failed", message, a.width()))
					}
					a.invalidate()
				})
			}
		})
	}

	if agent, remote := a.remote(); remote {
		a.setPhase(PhaseIdle)
		a.followTurn()
		agent.Show(a.sessionID)
	} else {
		a.agent.Workspace().SetMCPChangedHandler(a.mcpChanged)
		startup.Go(func() {
			a.agent.Workspace().WarmUp()
			a.post(func() { a.pollDiffPanel(false) })

			if err := a.agent.Workspace().InitMCP(startupCtx, a); err != nil && startupCtx.Err() == nil {
				a.post(func() {
					a.appendChat(cellError("MCP initialization failed", err.Error(), a.width()))
				})
			}

			a.post(func() {
				if a.getPhase() == PhasePreparing {
					a.setPhase(PhaseIdle)
				}
				a.invalidate()
			})
		})
	}

	a.refreshUsage()
	if messages := a.agent.Messages(a.sessionID); len(messages) > 0 {
		a.syncMessages()
	}

	a.startTaskPump()
	a.refreshBranch(time.Now())

	a.invalidate()
	a.render()

	ticker := time.NewTicker(spinnerInterval)
	defer ticker.Stop()
	renderTimer := time.NewTimer(renderInterval)
	renderTimer.Stop()
	defer renderTimer.Stop()
	renderRequests := a.renderRequests
	motionTimer := time.NewTimer(time.Hour)
	motionTimer.Stop()
	defer motionTimer.Stop()
	if a.motion.nextFrame > 0 {
		motionTimer.Reset(a.motion.nextFrame)
	}

	for {
		select {
		case <-a.quit:
			cancelStartup()
			a.shutdown()
			return nil

		case <-a.ctx.Done():
			cancelStartup()
			a.shutdown()
			return nil

		case ev := <-a.term.Events():
			a.handleEvent(ev)

		case fn := <-a.queue:
			fn()

		case <-renderRequests:
			a.applyPendingPhase()
			a.refreshMetadata()
			a.invalidate()
			// Keep one request buffered during the cooldown. Producers can
			// keep updating state without waiting for the UI or a timer.
			renderRequests = nil
			renderTimer.Reset(renderInterval)

		case <-renderTimer.C:
			renderRequests = a.renderRequests

		case <-motionTimer.C:
			a.invalidate()

		case now := <-ticker.C:
			a.expireQuitGate(now)
			a.expireToast(now)
			a.expireUsage(now)
			a.refreshBranch(now)
			a.pollDiffPanel(false)
			a.flushDraftWhenIdle(now)
			if a.getPhase() != PhaseIdle {
				a.spinnerFrame++
				a.invalidate()
			} else if o, ok := a.overlay.(*taskOverlay); ok && o.task.Status() == task.StatusRunning {
				a.invalidate()
			}
		}

		// Drain whatever queued up before painting once.
		for {
			select {
			case fn := <-a.queue:
				fn()
				continue
			default:
			}
			break
		}

		if busy := a.isStreaming(); busy != a.wasStreaming {
			a.wasStreaming = busy
			a.refreshPicker()
		}

		if a.dirty {
			a.dirty = false
			a.syncMessages()
			a.render()
			if a.motion.nextFrame > 0 {
				motionTimer.Reset(a.motion.nextFrame)
			} else {
				motionTimer.Stop()
			}
		}
	}
}

func (a *App) shutdown() {
	a.stop()
	a.term.Stop()
	a.copies.Wait()
	a.endVoice()
	a.endConversation()
	if a.operationCancel != nil {
		a.operationCancel()
	}
	a.saveCurrentDraft()
	if a.drafts != nil {
		if err := a.drafts.Flush(); err != nil {
			fmt.Fprintf(os.Stderr, "Could not save draft: %v\n", err)
		}
	}
	a.saveSession()
	if source, ok := a.agent.(code.SessionUpdateSource); ok {
		source.SetSessionUpdateHandler(nil)
	}

	a.turns.SetHandler(nil)
	if agent, ok := a.remote(); ok {
		if a.isStreaming() {
			computer, _ := agent.Location()
			fmt.Fprintf(os.Stderr, "\n  This turn continues on %s.\n", computer)
		}
		agent.Detach()
	}
	a.turns.Close()
	messages := a.agent.Messages(a.sessionID)
	usage := a.agent.Usage(a.sessionID)
	name := a.agent.Name()

	if len(messages) > 0 {
		fmt.Fprintf(os.Stderr, "\n")
		if usage.CacheReadInputTokens > 0 {
			fmt.Fprintf(os.Stderr, "  Tokens: ↑%s (%s cached) ↓%s\n", text.FormatTokens(usage.InputTokens), text.FormatTokens(usage.CacheReadInputTokens), text.FormatTokens(usage.OutputTokens))
		} else {
			fmt.Fprintf(os.Stderr, "  Tokens: ↑%s ↓%s\n", text.FormatTokens(usage.InputTokens), text.FormatTokens(usage.OutputTokens))
		}
		if name != "" && name != code.BuiltinAgentName {
			fmt.Fprintf(os.Stderr, "  Resume: wingman --agent %s --resume %s\n", shellQuote(name), a.sessionID)
		} else {
			fmt.Fprintf(os.Stderr, "  Resume: wingman --resume %s\n", a.sessionID)
		}
		fmt.Fprintf(os.Stderr, "\n")
	}
}

// width is the chat column: the terminal minus the diff pane, its divider,
// and the gap before it while the pane is showing.
func (a *App) width() int {
	w, _ := a.term.Size()
	if w <= 0 {
		return 80
	}
	if panel := a.diffPanelWidth(w); panel > 0 {
		return w - panel - 2
	}
	return w
}

// appendChat adds finalized cells to the scrollable chat buffer.
func (a *App) appendChat(lines []string) {
	a.chat = append(a.chat, lines...)
	if len(lines) > 0 {
		a.showWelcome = false
	}
	a.invalidate()
}

// appendAnnotation adds a chat cell that is not derived from the message
// history and records it so rebuildChat restores it at the same position.
func (a *App) appendAnnotation(render func(width int) []string) {
	a.flushToolGap()
	a.annotations = append(a.annotations, chatAnnotation{afterMessages: a.printed, render: render})
	a.appendChat(render(a.width()))
}

// restoreChatLines renders the full message history with annotations
// interleaved at their recorded positions.
func (a *App) restoreChatLines(messages []harness.Message, width int) []string {
	var lines []string

	emit := func(ann chatAnnotation) {
		if a.flow.gap() {
			lines = append(lines, "")
		}
		lines = append(lines, ann.render(width)...)
	}

	for i, m := range messages {
		for _, ann := range a.annotations {
			if ann.afterMessages == i {
				emit(ann)
			}
		}
		lines = append(lines, a.formatMessageCells(m, width)...)
	}

	for _, ann := range a.annotations {
		if ann.afterMessages >= len(messages) {
			emit(ann)
		}
	}

	a.printed = len(messages)

	return lines
}

// rebuildChat re-renders the whole chat buffer from the message history, used
// on resize and when toggling verbose rendering.
func (a *App) rebuildChat() {
	messages, revision, versioned := a.historySnapshot()
	if versioned {
		a.historyRevision = revision
		a.historyRevisionSet = true
	}
	a.rebuildChatFrom(messages)
}

func (a *App) rebuildChatFrom(messages []harness.Message) {
	a.reconcileCurrentTurn(messages)
	a.chat = nil
	a.printed = 0
	a.flow = cellFlow{}
	a.clearSelection()

	if lines := a.restoreChatLines(messages, a.width()); len(lines) > 0 {
		a.appendChat(lines)
	}

	a.invalidate()
}

type selPos struct {
	Line int
	Col  int
}

func (p selPos) before(q selPos) bool {
	return p.Line < q.Line || (p.Line == q.Line && p.Col < q.Col)
}

// handleMouse routes wheel to chat scrolling and left-button drags to
// text selection; the two coexist without a mode switch.
func (a *App) handleMouse(ev tui.MouseEvent) {
	if a.handleMouseControls(ev) {
		return
	}
	if a.diffPanelShowing && ev.X-1 > a.width() {
		if ev.Kind == tui.MouseWheel {
			a.scrollDiffPanel(ev.WheelDelta * 3)
		}
		return
	}

	switch ev.Kind {
	case tui.MouseWheel:
		a.scrollChat(ev.WheelDelta * 3)

	case tui.MousePress:
		a.clearSelection()
		row := ev.Y - 1
		line := a.chatScroll + row - a.lastTopPad
		if row >= 0 && row < a.lastChatRows && line >= 0 && !a.showWelcome {
			a.selecting = true
			a.selAnchor = selPos{Line: line, Col: ev.X - 1}
			a.selHead = a.selAnchor
		}
		a.invalidate()

	case tui.MouseDrag:
		if !a.selecting {
			return
		}
		row := max(ev.Y-1, 0)
		if row >= a.lastChatRows {
			row = a.lastChatRows - 1
		}
		line := max(a.chatScroll+row-a.lastTopPad, 0)
		a.selHead = selPos{Line: line, Col: ev.X - 1}
		a.selActive = true
		a.invalidate()

	case tui.MouseRelease:
		if a.selecting {
			a.selecting = false
			if a.selActive {
				a.copySelection()
			}
		}
	}
}

func (a *App) clearSelection() {
	a.selecting = false
	a.selActive = false
}

func (a *App) orderedSelection() (selPos, selPos) {
	if a.selHead.before(a.selAnchor) {
		return a.selHead, a.selAnchor
	}
	return a.selAnchor, a.selHead
}

// removePendingEcho drops the in-flight input preview for id.
func (a *App) removePendingEcho(id string) {
	a.pendingEchoMu.Lock()
	defer a.pendingEchoMu.Unlock()
	for i, item := range a.pendingEcho {
		if item.ID == id {
			a.pendingEcho = append(a.pendingEcho[:i], a.pendingEcho[i+1:]...)
			return
		}
	}
}

// promotePendingEcho moves a queued input into the ordered live transcript
// when its turn becomes active.
func (a *App) promotePendingEcho(id string) {
	a.pendingEchoMu.Lock()
	text := ""
	for i, item := range a.pendingEcho {
		if item.ID == id {
			text = item.Text
			a.pendingEcho = append(a.pendingEcho[:i], a.pendingEcho[i+1:]...)
			break
		}
	}
	a.pendingEchoMu.Unlock()

	if text != "" {
		a.appendLiveUserEcho(text)
	}
}

// chatViewLines composes the scrollable chat content: committed cells, the
// live streaming tail, and previews of inputs still waiting in the queue.
func (a *App) chatViewLines(width int) []string {
	view := a.chat

	stream := a.streamCells(width)
	a.pendingEchoMu.Lock()
	pending := append([]pendingEchoItem(nil), a.pendingEcho...)
	a.pendingEchoMu.Unlock()

	if len(stream) > 0 || len(pending) > 0 {
		view = append(append([]string(nil), a.chat...), stream...)
		for _, item := range pending {
			text := termtext.Sanitize(strings.ReplaceAll(item.Text, "\n", " "))
			state := "queued"
			if item.State == code.TurnInputSteered {
				state = "steered"
			}
			view = append(view, cellIndent+dim(termtext.Truncate("› "+text, width-10, "…")+" ("+state+")"))
		}
	}

	return view
}

// copySelection extracts the selected plain text and puts it on the clipboard.
func (a *App) copySelection() {
	start, end := a.orderedSelection()
	view := a.chatViewLines(a.width())

	if start.Line >= len(view) {
		return
	}
	text := termtext.Unwrap(view[start.Line:min(end.Line+1, len(view))], start.Col, end.Col+1)
	if strings.TrimSpace(text) == "" {
		return
	}

	a.copyTextToClipboard(text)
}

// scrollChat adjusts the chat viewport; render() clamps and re-engages
// follow mode when the bottom is reached.
func (a *App) scrollChat(delta int) {
	if delta < 0 && a.follow {
		a.chatScroll = a.lastMaxScroll
	}
	a.follow = false
	a.chatScroll += delta
	if a.chatScroll < 0 {
		a.chatScroll = 0
	}
	a.invalidate()
}

func (a *App) isStreaming() bool {
	return a.getPhase() != PhaseIdle
}

func (a *App) handleEvent(ev tui.Event) {
	defer a.markDraftChanged()
	switch ev := ev.(type) {
	case tui.FocusEvent:
		a.termFocused = ev.Focused
		a.invalidate()

	case tui.ResizeEvent:
		a.diffPanel.resizing = false
		a.term.Resized(ev.Width, ev.Height)
		a.rebuildChat()

	case tui.MouseEvent:
		if a.overlay != nil {
			w, _ := a.term.Size()
			if ev.Kind == tui.MousePress && ev.Y == 1 && ev.X > w-closeButtonWidth && ev.X <= w {
				a.closeOverlay()
				return
			}
			if m, ok := a.overlay.(interface{ HandleMouse(tui.MouseEvent) }); ok {
				m.HandleMouse(ev)
				a.invalidate()
			}
			return
		}
		a.handleMouse(ev)

	case tui.PasteEvent:
		if ev.Text == "" && a.acceptsClipboardAttachments() {
			a.pasteFromClipboard(true)
		}
		a.handlePaste(ev.Text)
		a.invalidate()

	case tui.KeyEvent:
		a.handleKey(ev)
		a.invalidate()
	}
}

func (a *App) terminalTitle() string {
	project := a.projectName()
	if project == "" || project == "." || project == string(filepath.Separator) {
		return "Wingman"
	}
	return "Wingman — " + project
}

// A voice conversation announces the result itself, and its open microphone
// would hear the bell as speech and cut that announcement off.
func (a *App) bellIfUnfocused() {
	if !a.termFocused && a.conversation == nil {
		a.term.Bell()
	}
}

func (a *App) handlePaste(text string) {
	a.resolveVoicePending()
	text = normalizePastedText(text)
	if text == "" {
		return
	}

	if a.overlay != nil {
		if handler, ok := a.overlay.(interface{ HandlePaste(string) bool }); ok {
			handler.HandlePaste(text)
		}
		return
	}

	a.disarmQuitGate()
	if a.popup != nil && a.popup.standalone() {
		if query := appendPastedSearchQuery(a.popup.list.Query, text); query != a.popup.list.Query {
			a.popup.SetQuery(query)
		}
		return
	}
	if a.askActive {
		a.editor.InsertPaste(text)
		return
	}

	if !a.pasteFiles(detectFilePaths(text, a.agent.Workspace().RootPath)) {
		a.editor.InsertPaste(text)
	}
	a.syncCommandPopup()
}

func (a *App) handleKey(ev tui.KeyEvent) {
	defer a.markDraftChanged()
	if a.handleVoiceKey(ev) {
		return
	}
	if ev.Key != tui.KeyCtrl || ev.Rune != 'c' {
		a.disarmQuitGate()
	}
	if ev.Key == tui.KeyCtrl && ev.Rune == 'z' {
		if err := a.term.Suspend(); err != nil && !errors.Is(err, errors.ErrUnsupported) {
			a.showToast(err.Error(), theme.Default.Red)
		}
		a.invalidate()
		return
	}
	// Clipboard shortcuts and terminal paste must use the same focused target,
	// including picker queries and overlay search fields.
	if ev.Key == tui.KeyCtrl && ev.Rune == 'v' {
		a.pasteFromClipboard(false)
		return
	}

	if a.overlay != nil {
		if a.overlay.HandleKey(ev) {
			a.closeOverlay()
		}
		return
	}

	// A picker owns Enter while it is open. Modified Enter must not submit
	// the composer's draft or accept a selection behind that focused picker.
	if ev.Key == tui.KeyEnter && (ev.Alt || ev.Shift) && a.popup != nil && a.popup.standalone() {
		return
	}
	if ev.Key == tui.KeyEnter && ev.Alt && !ev.Shift && !a.promptActive && !a.askActive {
		a.submitInputIntent(code.TurnInputFollowUp)
		return
	}
	if ev.Key == tui.KeyEnter && ev.Shift {
		a.editor.HandleKey(ev)
		a.syncCommandPopup()
		return
	}

	if a.popup != nil {
		if a.handlePopupKey(ev) {
			return
		}
	}

	// A question of the settings, which no turn waits for.
	if a.askActive && a.askQuiet && (ev.Key == tui.KeyEsc || ev.Key == tui.KeyCtrl && ev.Rune == 'c') {
		a.editor.SetText("")
		select {
		case a.askResponse <- "":
		default:
		}
		return
	}

	switch ev.Key {
	case tui.KeyEsc:
		if a.operationCancel != nil {
			a.operationCancel()
			return
		}
		if a.editingQueueID != "" {
			a.endQueueEdit()
			return
		}
		if a.isStreaming() {
			a.cancelStream()
			return
		}
		if strings.TrimSpace(a.editor.Text()) == "!" {
			a.editor.SetText("")
			a.syncCommandPopup()
			return
		}
		a.showToast("Draft kept · /discard clears it", theme.Default.BrBlack)
		return

	case tui.KeyCtrl:
		switch ev.Rune {
		case 'c':
			// Never trap the user: during startup, or on a second press
			// while a turn refuses to die, ctrl+c always exits.
			if a.getPhase() == PhasePreparing {
				a.stop()
				return
			}
			if a.isStreaming() {
				if a.gateQuit(a.ctrlCQuitHint()) {
					a.stop()
					return
				}
				a.cancelStream()
				return
			}
			if a.editor.Text() != "" || len(a.pendingFiles) > 0 || len(a.pendingChats) > 0 {
				a.disarmQuitGate()
				a.editor.SetText("")
				a.clearPendingContent()
				a.syncCommandPopup()
				return
			}
			if a.gateQuit(a.ctrlCQuitHint()) {
				a.stop()
			}
			return
		case 'o':
			a.showTranscript()
			return
		case 'y':
			a.copyLastResponse()
			return
		case 'l':
			a.clearChat()
			return
		case 'q':
			a.showTurnQueue()
			return
		case 'p':
			a.showCommandCenter()
			return
		}

	case tui.KeyTab:
		if a.popup == nil {
			a.togglePlanMode()
			return
		}

	case tui.KeyBacktab:
		if a.popup == nil {
			a.toggleUnattendedMode()
			return
		}

	case tui.KeyEnter:
		if a.askActive {
			a.answerPrompt()
			return
		}
		a.submitInput()
		return

	case tui.KeyUp:
		if a.editor.HandleKey(ev) {
			return
		}
		a.editor.HistoryPrev()
		return

	case tui.KeyDown:
		if a.editor.HandleKey(ev) {
			return
		}
		a.editor.HistoryNext()
		return

	case tui.KeyPgUp:
		a.scrollChat(-max(1, a.lastChatRows-1))
		return

	case tui.KeyPgDn:
		a.scrollChat(max(1, a.lastChatRows-1))
		return
	}

	if _, remote := a.remote(); !remote && ev.Key == tui.KeyRune && ev.Rune == '@' && !ev.Alt && !a.askActive && a.popup == nil && !a.isStreaming() && !a.isShellInput() {
		a.showFilePicker()
		return
	}

	if a.editor.HandleKey(ev) {
		a.syncCommandPopup()
	}
}

// handlePopupKey routes keys to the active popup; returns true when consumed.
func (a *App) handlePopupKey(ev tui.KeyEvent) bool {
	popup := a.popup
	if popup.kind == popupPalette {
		if ev.Key == tui.KeyCtrl && ev.Rune == 'p' {
			// Ctrl+P toggles the whole command center, even from a nested
			// picker; Escape/empty Backspace retain breadcrumb behavior.
			popup.onCancel = nil
			a.closePopup()
			return true
		}
		if ev.Key == tui.KeyBackspace && popup.list.Query == "" {
			a.closePopup()
			return true
		}
	}

	if popup.kind == popupCommands {
		switch ev.Key {
		case tui.KeyTab:
			if item, ok := popup.Current(); ok {
				a.completeCommand(item.ID)
			}
			return true
		case tui.KeyEnter:
			// A lone leading command completes and submits in one press;
			// hinted skills complete with a trailing space so the user can enter
			// their arguments. Elsewhere Enter completes the token, and submits
			// once there is nothing left to complete.
			if a.cmdTokenStart == 0 && a.editor.cursor == len(a.editor.value) {
				if item, ok := popup.Current(); ok {
					if a.commandHint(item.ID) != "" {
						a.editor.SetText(item.ID + " ")
						a.closePopup()
						return true
					}
					if a.editor.Text() != item.ID {
						a.editor.SetText(item.ID)
					}
				}
				a.closePopup()
				a.submitInput()
				return true
			}
			if item, ok := popup.Current(); ok && !a.completeCommand(item.ID) {
				a.closePopup()
				a.submitInput()
			}
			return true
		case tui.KeyEsc:
			a.closePopup()
			return true
		case tui.KeyUp, tui.KeyDown, tui.KeyPgUp, tui.KeyPgDn:
			consumed, _ := popup.HandleKey(ev)
			return consumed
		}
		return false
	}

	consumed, closed := popup.HandleKey(ev)
	if closed && a.popup == popup {
		a.closePopup()
	}
	return consumed
}

func (a *App) closePopup() {
	popup := a.popup
	a.popup = nil

	if popup != nil && !popup.accepted && popup.onCancel != nil {
		popup.onCancel()
	}
}

func (a *App) answerPrompt() {
	if a.askActive {
		text := strings.TrimSpace(a.editor.Text())
		if text == "" {
			return
		}
		a.editor.SetText("")
		if !a.askQuiet {
			a.flushToolGap()
			a.appendChat(cellPrompt("", a.askMessage, "", a.width()))
			a.appendChat(cellUser(text, a.width()))
		}
		select {
		case a.askResponse <- text:
		default:
		}
	}
}

func (a *App) cancelStream() {
	if err := a.turns.CancelCurrent(a.sessionID); err != nil {
		a.showToast(err.Error(), theme.Default.Red)
		return
	}
	a.setPhase(PhaseStopping)
	a.syncQueuedInputs()

	if a.askActive {
		a.editor.SetText("")

		select {
		case a.askResponse <- "":
		default:
		}
	}
}

func (a *App) clearPendingContent() {
	a.pendingFiles = nil
	a.pendingChats = nil
}

func (a *App) clearChat() {
	previousID := a.sessionID
	var id string
	a.runSessionOperation("Could not create session", func(ctx context.Context, _ string) error {
		var err error
		id, err = a.agent.NewSession(ctx)
		return err
	}, func() {
		a.turns.CancelCurrent(previousID)
		a.activateSession(id)
		a.chat = nil
		a.chatScroll = 0
		a.follow = true
		a.clearSelection()
		a.invalidate()
	})
}

func (a *App) resumeSession() {
	a.showSessionPicker(false)
}

func (a *App) forkSession(title string) {
	forker, ok := a.agent.(code.SessionForker)
	if !ok {
		a.appendChat(cellNotice("Forking is unavailable for this agent", theme.Default.Yellow, a.width()))
		return
	}
	if len(a.agent.Messages(a.sessionID)) == 0 {
		a.appendChat(cellNotice("Nothing to fork yet", theme.Default.Yellow, a.width()))
		return
	}
	previousID := a.sessionID
	var id string
	a.runSessionOperation("Could not fork session", func(ctx context.Context, current string) error {
		var err error
		id, err = forker.ForkSession(ctx, current, title)
		return err
	}, func() {
		a.switchToSession(previousID, id, fmt.Sprintf("Forked session; the original is kept as %s", shortSessionID(previousID)))
	})
}

// showRecap asynchronously summarizes the session and posts the result as a
// notice-style cell; the session may keep working meanwhile.
func (a *App) showRecap() {
	provider, ok := a.agent.(recapProvider)
	if !ok {
		a.appendChat(cellNotice("Recap is unavailable for this agent", theme.Default.Yellow, a.width()))
		return
	}

	id := a.sessionID

	if len(a.agent.Messages(id)) == 0 {
		a.appendChat(cellNotice("Nothing to recap yet", theme.Default.Yellow, a.width()))
		return
	}

	a.appendChat(cellNotice("Generating recap…", theme.Default.BrBlack, a.width()))

	go func() {
		recap, err := provider.Recap(a.ctx, id)

		a.post(func() {
			if a.sessionID != id {
				return
			}

			switch {
			case err != nil:
				a.appendChat(cellNotice(fmt.Sprintf("Recap failed: %v", err), theme.Default.Yellow, a.width()))
			case recap == "":
				a.appendChat(cellNotice("Nothing to recap yet", theme.Default.Yellow, a.width()))
			default:
				a.appendAnnotation(func(width int) []string {
					return cellAssistant(recap, width, theme.Default.Cyan, a.agent.Workspace().RootPath)
				})
			}
			a.invalidate()
		})
	}()
}

// compactContext goes through the turn manager so follow-ups queue behind it.
func (a *App) compactContext(focus string) {
	if a.operation != operationNone {
		a.showToast("Wait for the current operation or press Esc to cancel", theme.Default.Yellow)
		return
	}
	if a.turns == nil {
		return
	}
	id, epoch := a.sessionID, a.sessionEpoch
	err := a.turns.StartCompact(id, focus, func(result harness.CompactResult, err error) {
		a.post(func() {
			a.operation = operationNone
			a.operationCancel = nil
			if a.sessionID != id || a.sessionEpoch != epoch {
				return
			}
			switch {
			case errors.Is(err, context.Canceled):
				a.appendChat(cellNotice("Compaction cancelled", theme.Default.BrBlack, a.width()))
			case err != nil:
				a.appendChat(cellNotice(fmt.Sprintf("Compaction failed: %v", err), theme.Default.Yellow, a.width()))
			default:
				a.refreshUsage()
				a.appendChat(cellNotice(fmt.Sprintf("Context compacted · ~%s → ~%s tokens", text.FormatTokens(result.TokensBefore), text.FormatTokens(result.TokensAfter)), theme.Default.BrBlack, a.width()))
			}
			a.invalidate()
		})
	})
	if err != nil {
		a.appendChat(cellNotice(fmt.Sprintf("Compaction failed: %v", err), theme.Default.Yellow, a.width()))
		return
	}
	a.operation = operationCompact
	a.operationCancel = func() { _ = a.turns.CancelCurrent(id) }
	a.invalidate()
}

func (a *App) copyLastResponse() {
	text := lastAssistantText(a.agent.Messages(a.sessionID))
	if text == "" {
		a.showToast("No assistant response to copy", theme.Default.Yellow)
		return
	}
	a.copyTextToClipboard(text)
}

func lastAssistantText(messages []harness.Message) string {
	for _, message := range slices.Backward(messages) {
		if message.Role != harness.RoleAssistant || message.Hidden {
			continue
		}
		var text strings.Builder
		for _, content := range message.Content {
			if !content.Hidden && content.AsText() != "" {
				text.WriteString(content.AsText())
			}
		}
		if result := text.String(); strings.TrimSpace(result) != "" {
			return result
		}
	}
	return ""
}

func (a *App) isToolHidden(name string) bool {
	provider, ok := a.agent.(toolProvider)
	if !ok {
		return false
	}
	for _, t := range provider.Tools(a.sessionID) {
		if t.Name == name {
			return t.Hidden
		}
	}

	return false
}

func (a *App) currentMode() string {
	_, current := a.agent.Modes(a.sessionID)
	return current
}

func (a *App) togglePlanMode() {
	if a.currentMode() == code.PlanModeID {
		a.setMode(code.AgentModeID)
	} else {
		a.setMode(code.PlanModeID)
	}
}

func (a *App) toggleUnattendedMode() {
	if policy, ok := a.agent.(code.UnattendedAgent); ok {
		enabled := !policy.Unattended(a.sessionID)
		a.runSessionOperation("Could not change unattended setting", func(ctx context.Context, id string) error {
			return policy.SetUnattended(ctx, id, enabled)
		}, nil)
		return
	}
	if a.unattended() {
		a.setMode(code.AgentModeID)
	} else {
		a.setMode(code.UnattendedModeID)
	}
}

func (a *App) unattended() bool {
	if policy, ok := a.agent.(code.UnattendedAgent); ok {
		return policy.Unattended(a.sessionID)
	}
	return a.currentMode() == code.UnattendedModeID
}

func (a *App) setMode(modeID string) {
	_, current := a.agent.Modes(a.sessionID)
	if current == modeID {
		return
	}
	a.runSessionOperation("Could not change mode", func(ctx context.Context, id string) error { return a.agent.SetMode(ctx, id, modeID) }, nil)
}
