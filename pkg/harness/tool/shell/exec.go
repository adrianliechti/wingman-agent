package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/adrianliechti/go-cli/pty"
	"github.com/adrianliechti/go-cli/termtext"
	"go.opentelemetry.io/otel/trace"

	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

const (
	defaultExecWait    = 120
	defaultSessionWait = 5
	maxExecWait        = 300
	maxExecSessions    = 16
	maxUnreadBytes     = 1 << 20
	maxExecTimeout     = math.MaxInt64 / int64(time.Second)
)

// execIdleGrace backgrounds a command that printed output then went quiet, as a started server does.
var execIdleGrace = 15 * time.Second

var errTimedOut = errors.New("command timed out")

// IDs continue across managers from a random base, so an ID in restored history is unlikely to name a later process.
var lastSessionID = func() *atomic.Int64 {
	var id atomic.Int64
	id.Store(999 + rand.Int64N(90_000))
	return &id
}()

// ExecExit reports the exit of a backgrounded exec session that no
// tool call was waiting on, so the host can deliver it as a notification
// instead of leaving the model to poll.
type ExecExit struct {
	SessionID   int
	Command     string
	Description string
	Output      string
	Notice      string
	Failed      bool
	Elapsed     time.Duration
}

// ExecSessionInfo is a read-only snapshot of a command that exec
// returned while it continued running in the background.
type ExecSessionInfo struct {
	ID          int
	Command     string
	Description string
	Output      string
	Started     time.Time
	NotifyOn    string // Pattern of lines that wake the agent.
}

type ExecManager struct {
	onExit   func(ExecExit)
	onOutput func(ExecOutput)

	mu       sync.Mutex
	sessions map[int]*execSession // Nil after Close; no more sessions may be added.
}

func NewExecManager(onExit func(ExecExit)) *ExecManager {
	return &ExecManager{onExit: onExit, sessions: map[int]*execSession{}}
}

// BackgroundSessions returns the live command sessions that are no longer
// owned by a waiting tool call. Callers can expose these alongside other
// background work without draining output needed by exec_session.
func (m *ExecManager) BackgroundSessions() []ExecSessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]ExecSessionInfo, 0, len(m.sessions))
	for _, session := range m.sessions {
		if !session.backgrounded || session.exited() {
			continue
		}
		out = append(out, session.snapshot())
	}
	slices.SortFunc(out, func(a, b ExecSessionInfo) int { return a.ID - b.ID })
	return out
}

// BackgroundSession returns one live background command without consuming its
// buffered output.
func (m *ExecManager) BackgroundSession(id int) (ExecSessionInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[id]
	if session == nil || !session.backgrounded || session.exited() {
		return ExecSessionInfo{}, false
	}
	return session.snapshot(), true
}

// StopBackgroundSession terminates a live command returned by exec.
func (m *ExecManager) StopBackgroundSession(id int) error {
	m.mu.Lock()
	session := m.sessions[id]
	if session == nil || !session.backgrounded || session.exited() {
		m.mu.Unlock()
		return fmt.Errorf("background command session %d not found", id)
	}
	m.mu.Unlock()
	session.cancel(nil)
	return nil
}

func (m *ExecManager) Close() { m.stop() }

// CloseAndWait also waits until the commands ended, so that their directory
// can be read or removed. It gives up after a few seconds.
func (m *ExecManager) CloseAndWait() {
	deadline := time.After(5 * time.Second)
	for _, s := range m.stop() {
		select {
		case <-s.done:
		case <-deadline:
			return
		}
	}
}

func (m *ExecManager) stop() map[int]*execSession {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = nil
	m.mu.Unlock()

	for _, s := range sessions {
		s.cancel(errForceStop)
	}
	return sessions
}

func (m *ExecManager) add(s *execSession) (int, error) {
	m.mu.Lock()

	if m.sessions == nil {
		m.mu.Unlock()
		s.cancel(nil)
		return 0, fmt.Errorf("agent session is closed")
	}

	running := 0
	for _, existing := range m.sessions {
		if !existing.exited() {
			running++
		}
	}
	if running >= maxExecSessions {
		m.mu.Unlock()
		s.cancel(nil)
		return 0, fmt.Errorf("too many running sessions (max %d); kill sessions you no longer need via exec_session", maxExecSessions)
	}

	// Exited sessions linger so late polls can still read their output, but
	// only until the map grows past twice the running cap.
	if len(m.sessions) >= 2*maxExecSessions {
		var exited []int
		for id, existing := range m.sessions {
			if existing.exited() && existing.waiters == 0 {
				exited = append(exited, id)
			}
		}
		slices.Sort(exited)
		for _, id := range exited {
			if len(m.sessions) < 2*maxExecSessions {
				break
			}
			delete(m.sessions, id)
		}
	}

	s.id = int(lastSessionID.Add(1))
	m.sessions[s.id] = s
	m.mu.Unlock()

	return s.id, nil
}

func (m *ExecManager) get(id int) *execSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

func (m *ExecManager) remove(id int) {
	m.mu.Lock()
	delete(m.sessions, id)
	m.mu.Unlock()
}

func (m *ExecManager) markBackgrounded(s *execSession) {
	m.mu.Lock()
	s.backgrounded = true
	m.mu.Unlock()
	if s.exited() {
		m.notifyExit(s)
		return
	}
	s.resumeOutput()
	m.followOutput(s)
}

// acquireWait claims the session before its exit can be notified or evicted.
func (m *ExecManager) acquireWait(id int) *execSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s != nil {
		s.waiters++
	}
	return s
}

func (m *ExecManager) endWait(s *execSession) {
	m.mu.Lock()
	s.waiters--
	m.mu.Unlock()
	if s.exited() {
		m.notifyExit(s)
		return
	}
	s.resumeOutput()
}

// notifyExit delivers a backgrounded session's exit as a background event.
// A notified flag claims exactly-once delivery while retaining the result for
// late polls. A waiting tool call reports the exit inline instead
// (endWait re-runs this check for a waiter that woke on its timeout while the
// process exited).
func (m *ExecManager) notifyExit(s *execSession) {
	m.mu.Lock()
	if m.onExit == nil || !s.backgrounded || s.waiters > 0 || s.notified || m.sessions[s.id] != s {
		m.mu.Unlock()
		return
	}
	s.notified = true
	output := s.peek()
	m.mu.Unlock()

	m.onExit(ExecExit{
		SessionID:   s.id,
		Command:     s.command,
		Description: s.description,
		Output:      output,
		Notice:      s.exitNotice(),
		Failed:      s.failed(),
		Elapsed:     time.Since(s.started),
	})
}

type execSession struct {
	id          int
	sandboxed   bool
	interpreted bool // Runs in an Interpreter, not as a process.
	network     bool
	validation  bool
	command     string
	workdir     string
	description string
	started     time.Time
	tty         bool
	cancel      context.CancelCauseFunc
	interrupt   func() error
	stdin       io.WriteCloser

	// interrupted: a stop reached the live process; the fields below are set before done closes.
	interrupted atomic.Bool
	done        chan struct{}
	exitErr     error
	exitedAt    time.Time
	timedOut    bool
	leftovers   bool

	// timeout is the kill deadline in seconds; 0 means none.
	timeout int

	// backgrounded and waiters are lifecycle state guarded by the manager mutex:
	// exit notifications fire only for backgrounded sessions no tool call is
	// currently waiting on.
	backgrounded bool
	notified     bool
	waiters      int

	mu          sync.Mutex
	unread      bytes.Buffer
	dropped     int
	lastWrite   time.Time
	outputReady chan struct{}
	watch       *outputWatch

	inputOnce      sync.Once
	inputGate      chan struct{}
	pendingInput   string
	inputOverflow  bool
	inputUncertain bool
}

func (s *execSession) snapshot() ExecSessionInfo {
	return ExecSessionInfo{
		ID:          s.id,
		Command:     s.command,
		Description: s.description,
		Output:      s.peek(),
		Started:     s.started,
		NotifyOn:    s.notifyOn(),
	}
}

func (s *execSession) notifyOn() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watch == nil {
		return ""
	}
	return s.watch.pattern.String()
}

func (s *execSession) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(p)
	if s.watch != nil {
		s.watch.write(p)
	}
	// Drop before writing, so one large Write cannot allocate an unbounded
	// backing buffer even though only the last MiB is retained.
	if len(p) >= maxUnreadBytes {
		s.dropped += s.unread.Len() + len(p) - maxUnreadBytes
		s.unread.Reset()
		p = p[len(p)-maxUnreadBytes:]
	} else if over := s.unread.Len() + len(p) - maxUnreadBytes; over > 0 {
		s.unread.Next(over)
		s.dropped += over
	}
	s.unread.Write(p)
	s.lastWrite = time.Now()
	if s.outputReady != nil {
		select {
		case s.outputReady <- struct{}{}:
		default:
		}
	}
	return n, nil
}

func (s *execSession) outputAvailable() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outputReady == nil {
		s.outputReady = make(chan struct{}, 1)
	}
	if s.unread.Len() > 0 || s.dropped > 0 {
		select {
		case s.outputReady <- struct{}{}:
		default:
		}
	}
	return s.outputReady
}

// idleFor reports output seen, then quiet for d. drain() does not reset the clock.
func (s *execSession) idleFor(d time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.lastWrite.IsZero() && time.Since(s.lastWrite) >= d
}

func (s *execSession) drain() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	data := s.unread.Bytes()
	end := len(data)
	if !s.exited() {
		// A read can stop inside a UTF-8 character; retain its unfinished suffix.
		start := max(0, end-utf8.UTFMax+1)
		for start < end && !utf8.RuneStart(data[start]) {
			start++
		}
		for start < end {
			if !utf8.FullRune(data[start:]) {
				end = start
				break
			}
			_, size := utf8.DecodeRune(data[start:])
			start += size
		}
		end = completeTerminalPrefix(data[:end])
	}
	out := sanitizeOutput(string(s.unread.Next(end)))
	if s.watch != nil {
		s.watch.clear() // The reader sees the matching lines in the output.
	}
	if s.unread.Len() == 0 {
		s.unread.Reset()
	}
	select {
	case <-s.outputReady:
	default:
	}
	if s.dropped > 0 {
		out = fmt.Sprintf("[%d bytes of earlier output dropped]\n", s.dropped) + out
		s.dropped = 0
	}
	return out
}

func (s *execSession) peek() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := sanitizeOutput(s.unread.String())
	if s.dropped > 0 {
		out = fmt.Sprintf("[%d bytes of earlier output dropped]\n", s.dropped) + out
	}
	return out
}

// sanitizeOutput resolves captured terminal control flow into plain text:
// escape sequences are stripped and a carriage-return overwritten line keeps
// its final content. TUI programs on a PTY otherwise fill results with cursor
// noise that neither the model nor any UI can read.
func sanitizeOutput(s string) string {
	s = strings.ToValidUTF8(s, "�")
	if !strings.ContainsAny(s, "\x1b\r") {
		return s
	}

	s = termtext.Strip(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")

	if !strings.ContainsRune(s, '\r') {
		return s
	}

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if !strings.ContainsRune(line, '\r') {
			continue
		}
		segments := strings.Split(line, "\r")
		keep := ""
		for _, segment := range slices.Backward(segments) {
			if segment != "" {
				keep = segment
				break
			}
		}
		lines[i] = keep
	}
	return strings.Join(lines, "\n")
}

// Keep an unfinished escape sequence with the next read; stripping each read
// independently would turn a split "ESC [ 31" / "m" into visible "m" noise.
func completeTerminalPrefix(data []byte) int {
	for i := 0; i < len(data); i++ {
		if data[i] != 0x1b {
			continue
		}
		start := i
		i++
		if i == len(data) {
			return start
		}
		switch data[i] {
		case '[':
			for i++; i < len(data) && (data[i] < 0x40 || data[i] > 0x7e); i++ {
			}
			if i == len(data) {
				return start
			}
		case ']':
			for i++; i < len(data); i++ {
				if data[i] == 0x07 {
					break
				}
				if data[i] == 0x1b && i+1 < len(data) && data[i+1] == '\\' {
					i++
					break
				}
			}
			if i == len(data) {
				return start
			}
		}
	}
	return len(data)
}

func (s *execSession) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *execSession) recordExit(ctx context.Context, state *os.ProcessState, err error) {
	// Neither a stop that raced a clean exit nor a background child holding the pipes is the command's failure.
	if err != nil && state != nil && state.Success() {
		err = nil
	}
	s.exitErr = err
	s.exitedAt = time.Now()
	s.timedOut = s.interrupted.Load() && errors.Is(context.Cause(ctx), errTimedOut)
}

func (s *execSession) failed() bool { return s.exitErr != nil || s.timedOut }

func (s *execSession) exitNotice() string {
	notice := "Command completed"
	if s.timedOut {
		notice = fmt.Sprintf("Command killed after exceeding its %ds timeout", s.timeout)
	} else if s.exitErr != nil {
		if exitErr, ok := errors.AsType[exitCoder](s.exitErr); ok {
			if code := exitErr.ExitCode(); code >= 0 {
				notice = fmt.Sprintf("Command exited with code %d", code)
			} else {
				notice = fmt.Sprintf("Command terminated (%s)", exitErr.Error())
			}
		} else if s.interpreted && s.interrupted.Load() {
			notice = "Command terminated"
		} else {
			notice = fmt.Sprintf("Command failed to run: %v", s.exitErr)
		}
	}
	if s.leftovers {
		notice += "; stopped the background processes it left running"
	}
	return notice
}

func ExecTools(manager *ExecManager, workDir string, elicit *tool.Elicitation, opts *Options) []tool.Tool {
	watchable := manager.onOutput != nil && (opts == nil || !opts.NoOutputWatch)
	commandLines := []string{
		"Fresh shell. Prefer file tools for file contents. Retains latest 1 MiB of combined output.",
		fmt.Sprintf("session_id means still running after wait or %.0fs quiet after output. Verify readiness. Cancelling wait leaves it running.", execIdleGrace.Seconds()),
	}
	if in := opts.interpreter(); in != nil {
		commandLines = append(commandLines, in.Describe())
	} else if runtime.GOOS != "windows" {
		commandLines = append(commandLines, "Run servers separately. Shell exit stops & jobs.")
	}
	if manager.onExit != nil {
		commandLines = append(commandLines, "Background exits notify you. Collect validation status before sessions expire.")
	}
	commandLines = append(commandLines, safetyGuardLine(elicit))
	properties := map[string]any{
		"command":     map[string]any{"type": "string", "description": "Shell source. Expand variables here only."},
		"validation":  map[string]any{"type": "boolean", "description": "Record check exit status."},
		"tty":         map[string]any{"type": "boolean", "description": "Interactive PTY with echo."},
		"description": map[string]any{"type": "string", "description": "Short UI label."},
		"workdir":     map[string]any{"type": "string", "description": "Existing literal directory (default workspace)."},
		"wait":        map[string]any{"type": "integer", "minimum": 0, "description": fmt.Sprintf("Seconds to background (default %d, cap %d). Omit for checks.", defaultExecWait, maxExecWait)},
		"timeout":     map[string]any{"type": "integer", "minimum": 0, "maximum": maxExecTimeout, "description": "Seconds to kill. Omit for servers."},
	}
	if opts.interpreter() != nil {
		delete(properties, "tty")
	}
	if workspaceSandboxEnabled(opts) {
		if !ttyInSandbox {
			properties["tty"].(map[string]any)["description"] = "Interactive PTY with echo. Needs require_escalated."
		}
		commandLines = append(commandLines, sandboxGuideLine(opts))
		properties["sandbox_permissions"] = map[string]any{"type": "string", "enum": []string{"use_default", "require_permissions", "require_escalated"}, "description": "Keep defaults for host credentials. require_permissions grants requested network and/or writable_roots. Only if insufficient, require_escalated disables sandbox for this command and forbids both fields."}
		properties["network"] = map[string]any{"type": "boolean", "description": "IP access with require_permissions only. Excludes credentials."}
		properties["writable_roots"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Requires sandbox_permissions=require_permissions and justification. Existing directories only. No variables, ~, broad roots, home, shared temp or protected config."}
		properties["justification"] = map[string]any{"type": "string", "description": "Required reason for any permission override."}
	}
	sessionProperties := map[string]any{
		"session_id": map[string]any{"type": "integer", "minimum": 1},
		"input":      map[string]any{"type": "string", "description": "C-escaped stdin. \\n Enter, \\\\ backslash, \\e Esc, \\u0003 interrupt (TTY or Unix)."},
		"eof":        map[string]any{"type": "boolean", "description": "Close stdin after input (Ctrl-D on tty)."},
		"kill":       map[string]any{"type": "boolean"},
		"wait":       map[string]any{"type": "integer", "minimum": 0, "description": fmt.Sprintf("Seconds for output (default %d, cap %d, 0 immediate).", defaultSessionWait, maxExecWait)},
	}
	sessionDescription := "Collect exec output and status. Avoid short polling. Stdin requires separate approval. Never bypass denials or expand access via input. Cancelling a blocked write closes stdin and requests termination."
	if opts.interpreter() != nil {
		delete(sessionProperties, "input")
		delete(sessionProperties, "eof")
		sessionDescription = "Collect exec output and status or stop a running command. Avoid short polling."
	}
	if watchable {
		properties["notify_on"] = map[string]any{"type": "string", "description": fmt.Sprintf("Go regex for success or failure. First match ends wait (default %ds). Later matches wake you in batches, so end turn.", defaultWatchWait)}
		sessionProperties["notify_on"] = map[string]any{"type": "string", "description": "Replace the output regex. Empty disables notifications."}
	}
	commandDescription := strings.Join(commandLines, "\n")
	parameters := func(props map[string]any, required string) map[string]any {
		return map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             []string{required},
			"additionalProperties": false,
		}
	}

	return []tool.Tool{
		{
			Name:        "exec",
			Description: commandDescription,
			Effect:      ClassifyEffect,

			Parameters: parameters(properties, "command"),
			ReadOnlySchema: func() (string, map[string]any) {
				props := maps.Clone(properties)
				for _, key := range []string{"sandbox_permissions", "network", "writable_roots", "justification"} {
					delete(props, key)
				}
				return "Only recognized read-only commands. Prefer file tools. No permission overrides or stdin. Never bypass denials. A session_id means still running.", parameters(props, "command")
			},

			Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
				if !watchable && args["notify_on"] != nil {
					return tool.Result{}, errNoOutputWatch
				}
				return executeExecCommand(ctx, manager, workDir, elicit, opts, args)
			},
		},
		{
			Name:        "exec_session",
			Description: sessionDescription,
			Effect:      classifyExecSession,

			Parameters: parameters(sessionProperties, "session_id"),
			ReadOnlySchema: func() (string, map[string]any) {
				props := maps.Clone(sessionProperties)
				for _, key := range []string{"input", "eof", "kill"} {
					delete(props, key)
				}
				return "Collect exec output and exit status. Avoid short polling.", parameters(props, "session_id")
			},

			Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
				if !watchable && args["notify_on"] != nil {
					return tool.Result{}, errNoOutputWatch
				}
				return executeExecSession(ctx, manager, elicit, args)
			},
		},
	}
}

func executeExecCommand(ctx context.Context, m *ExecManager, workDir string, elicit *tool.Elicitation, opts *Options, args map[string]any) (tool.Result, error) {
	if err := ctx.Err(); err != nil {
		return tool.Result{}, err
	}
	if err := validateExecArgs(args, []string{"command", "description", "workdir", "sandbox_permissions", "justification", "notify_on"}, []string{"tty", "validation", "network"}); err != nil {
		return tool.Result{}, err
	}
	command, ok := args["command"].(string)

	if !ok || strings.TrimSpace(command) == "" {
		return tool.Result{}, fmt.Errorf("command is required")
	}
	watch, err := parseWatchPattern(args)
	if err != nil {
		return tool.Result{}, err
	}

	wait := defaultExecWait
	if watch != nil {
		wait = defaultWatchWait
	}
	if value, present, err := tool.NonNegIntArg(args, "wait"); present {
		if err != nil {
			return tool.Result{}, err
		}
		wait = value
	}
	if wait > maxExecWait {
		wait = maxExecWait
	}

	timeout := 0
	if value, present, err := tool.NonNegIntArg(args, "timeout"); present {
		if err != nil {
			return tool.Result{}, err
		}
		timeout = value
	}
	if int64(timeout) > maxExecTimeout {
		return tool.Result{}, fmt.Errorf("timeout must not exceed %d seconds", maxExecTimeout)
	}

	opts, permissionMode, err := executionOptions(workDir, args, opts)
	if err != nil {
		return tool.Result{}, err
	}
	escalated := permissionMode == "require_escalated"
	if err := ensurePrivateTemp(opts); err != nil {
		return tool.Result{}, err
	}
	dir, err := resolveWorkdir(workDir, args, opts)
	if err != nil {
		return tool.Result{}, err
	}

	tty, _ := args["tty"].(bool)
	if tty && opts.Interpreter != nil {
		return tool.Result{}, errors.New("there is no terminal here; run without tty")
	}
	if tty && !ttyInSandbox && !escalated && workspaceSandboxEnabled(opts) {
		return tool.Result{}, errors.New("tty does not work in the sandbox on this platform; run without tty, or with sandbox_permissions: \"require_escalated\" if the command needs a terminal")
	}

	justification, _ := args["justification"].(string)
	validation, _ := args["validation"].(bool)
	// A command that is reviewed up front and then blocked by the sandbox would
	// be reviewed again for its re-run. Validation runs are never re-run.
	scope := approveThisRun
	if permissionMode == "use_default" && !validation && opts.Interpreter == nil {
		scope = approveWithRerun
	}
	reviewed, err := confirmExecution(ctx, elicit, command, workDir, dir, permissionMode, justification, "", opts, scope)
	if err != nil {
		return tool.Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return tool.Result{}, err
	}

	description, _ := args["description"].(string)

	run := execRun{
		command:     command,
		description: strings.TrimSpace(description),
		dir:         dir,
		opts:        opts,
		escalated:   escalated,
		tty:         tty,
		validation:  validation,
		wait:        wait,
		timeout:     timeout,
		notifyOn:    watch,
		covered:     reviewed && scope == approveWithRerun,
	}
	result, denial, err := startExec(ctx, m, workDir, run)
	if err != nil || denial == "" {
		return result, err
	}
	// Test and build output often quotes denials of its own; a check is not re-run.
	if validation {
		result.Content.AppendText("\n" + sandboxDenialNotice)
		return result, nil
	}
	return retryOutsideSandbox(ctx, m, elicit, workDir, run, args, result, denial)
}

// execRun is one launch of an exec command.
type execRun struct {
	command     string
	description string
	dir         string
	opts        *Options
	escalated   bool
	tty         bool
	validation  bool
	wait        int
	timeout     int
	notifyOn    *regexp.Regexp
	// covered: the approval of this call already covers its re-run after a sandbox denial.
	covered bool
}

func (run execRun) rerunScope() approvalScope {
	if run.covered {
		return approveCoveredRerun
	}
	return approveThisRun
}

// retryOutsideSandbox re-runs a command whose sandboxed run failed with a likely
// sandbox denial, once that is approved. A run that only lacked the network
// keeps the sandbox and gains network access; everything else, and commands
// that use the user's credentials, runs outside the sandbox.
func retryOutsideSandbox(ctx context.Context, m *ExecManager, elicit *tool.Elicitation, workDir string, run execRun, args map[string]any, denied tool.Result, denial string) (tool.Result, error) {
	if isOfflineDenial(denial) && !usesHostCredentials(run.command) {
		result, again, err := retryWithNetwork(ctx, m, elicit, workDir, run, args, denied, denial)
		if err != nil || again == "" {
			return result, err
		}
		// Network access was not enough; the newer failure is the one to explain.
		denied, denial = result, again
	}
	// Permission hooks and the reviewer see the call as it now runs.
	escalatedArgs := maps.Clone(args)
	escalatedArgs["sandbox_permissions"] = "require_escalated"
	delete(escalatedArgs, "network")
	delete(escalatedArgs, "writable_roots")
	if call, ok := hook.ToolCallFromContext(ctx); ok {
		if raw, err := json.Marshal(escalatedArgs); err == nil {
			call.Args = string(raw)
			ctx = hook.WithToolCall(ctx, call)
		}
	}
	justification, _ := args["justification"].(string)
	_, err := confirmExecution(ctx, elicit, run.command, workDir, run.dir, "require_escalated", justification, denial, run.opts, run.rerunScope())
	if ctx.Err() != nil {
		denied.Content.AppendText("\n" + sandboxDenialNotice + "\n" + rerunInterrupted(ctx))
		return denied, nil
	}
	if err != nil {
		denied.Content.AppendText("\n" + sandboxDenialNotice + "\nRunning it outside the sandbox was not approved: " + err.Error())
		return denied, nil
	}
	run.escalated = true
	result, _, err := startExec(ctx, m, workDir, run)
	if err != nil {
		return tool.Result{}, err
	}
	result.Content.AppendText("\nThe sandbox blocked the first run (" + denial + "); this result is from re-running the command outside the sandbox after approval.")
	return result, nil
}

func rerunInterrupted(ctx context.Context) string {
	return "The request ended before the re-run started (" + context.Cause(ctx).Error() + "); only the first run above happened."
}

// retryWithNetwork re-runs the command inside the sandbox with network access
// once that is approved. A non-empty denial means the re-run was blocked again
// and result is its output; otherwise result is final.
func retryWithNetwork(ctx context.Context, m *ExecManager, elicit *tool.Elicitation, workDir string, run execRun, args map[string]any, denied tool.Result, denial string) (tool.Result, string, error) {
	grantArgs := maps.Clone(args)
	grantArgs["sandbox_permissions"] = "require_permissions"
	grantArgs["network"] = true
	if call, ok := hook.ToolCallFromContext(ctx); ok {
		if raw, err := json.Marshal(grantArgs); err == nil {
			call.Args = string(raw)
			ctx = hook.WithToolCall(ctx, call)
		}
	}
	opts := &Options{}
	if run.opts != nil {
		*opts = *run.opts
	}
	opts.Network = true
	justification, _ := args["justification"].(string)
	_, err := confirmExecution(ctx, elicit, run.command, workDir, run.dir, "require_permissions", justification, denial, opts, run.rerunScope())
	if ctx.Err() != nil {
		denied.Content.AppendText("\n" + sandboxDenialNotice + "\n" + rerunInterrupted(ctx))
		return denied, "", nil
	}
	if err != nil {
		denied.Content.AppendText("\n" + sandboxDenialNotice + "\nRunning it with network access was not approved: " + err.Error())
		return denied, "", nil
	}
	run.opts = opts
	result, again, err := startExec(ctx, m, workDir, run)
	if err != nil {
		return tool.Result{}, "", err
	}
	if again == "" {
		result.Content.AppendText("\nThe sandbox blocked the first run (" + denial + "); this result is from re-running the command with network access after approval.")
	}
	return result, again, nil
}

var ttySize = pty.Winsize{Rows: 24, Cols: 120}

// startExec launches run and waits until it exits or moves to the background.
// denial quotes the output of a sandboxed run that exited with a likely sandbox
// denial; the result does not explain it yet.
func startExec(ctx context.Context, m *ExecManager, workDir string, run execRun) (tool.Result, string, error) {
	opts, escalated := run.opts, run.escalated
	// The process can outlive the call, whose span still is its parent.
	sctx, cancel := context.WithCancelCause(trace.ContextWithSpan(context.Background(), trace.SpanFromContext(ctx)))

	in := opts.interpreter()
	var cmd *exec.Cmd
	if in == nil {
		var err error
		cmd, err = buildToolCommand(sctx, run.command, workDir, run.dir, opts, escalated)
		if err != nil {
			cancel(nil)
			return tool.Result{}, "", err
		}
		cmd.Env = setEnvironment(cmd.Env, "NO_COLOR", "1")
		for _, key := range []string{"PAGER", "GIT_PAGER", "GH_PAGER"} {
			cmd.Env = setEnvironment(cmd.Env, key, "cat")
		}
	}

	s := &execSession{
		sandboxed:   confined(opts) && !escalated,
		interpreted: in != nil,
		network:     opts != nil && opts.Network,
		validation:  run.validation,
		command:     run.command,
		workdir:     run.dir,
		description: run.description,
		started:     time.Now(),
		tty:         run.tty,
		timeout:     run.timeout,
		cancel:      cancel,
		done:        make(chan struct{}),
	}
	if run.notifyOn != nil {
		s.watch = newOutputWatch(run.notifyOn)
	}
	if in != nil {
		s.interrupt = func() error { cancel(nil); return nil }
	} else {
		s.interrupt = func() error { return interruptProcessGroup(cmd) }
		stop := cmd.Cancel
		cmd.Cancel = func() error {
			err := stop()
			if err == nil {
				s.interrupted.Store(true)
			}
			return err
		}
	}
	// Reserve capacity before starting the process. Rejected calls must never
	// execute a command, and Close must be able to cancel a concurrent launch.
	id, err := m.add(s)
	if err != nil {
		return tool.Result{}, "", err
	}
	started := false
	defer func() {
		if !started {
			cancel(nil)
			m.remove(id)
		}
	}()

	if in != nil {
		go func() {
			defer cancel(nil)
			err := opts.runInterpreted(sctx, run.command, run.dir, s)
			if err != nil && sctx.Err() != nil {
				s.interrupted.Store(true)
			}
			s.recordExit(sctx, nil, err)
			_ = ensurePrivateTemp(opts)
			close(s.done)
			m.notifyExit(s)
		}()
	} else if run.tty {
		cmd.Env = setEnvironment(cmd.Env, "TERM", "dumb")
		master, wait, err := startTTY(sctx, cmd)
		if err != nil {
			return tool.Result{}, "", fmt.Errorf("failed to start command: %w", err)
		}
		s.stdin = master

		copyDone := make(chan struct{})
		go func() {
			io.Copy(s, master)
			close(copyDone)
		}()
		go func() {
			defer cancel(nil)
			waitErr := wait()
			s.recordExit(sctx, cmd.ProcessState, waitErr)
			s.leftovers = stopLeftovers(cmd)
			_ = ensurePrivateTemp(opts)
			select {
			case <-copyDone:
			case <-time.After(2 * time.Second):
			}
			master.Close()
			close(s.done)
			m.notifyExit(s)
		}()
	} else {
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return tool.Result{}, "", err
		}
		s.stdin = stdin
		cmd.Stdout = s
		cmd.Stderr = s

		if err := cmd.Start(); err != nil {
			return tool.Result{}, "", fmt.Errorf("failed to start command: %w", err)
		}

		go func() {
			defer cancel(nil)
			waitErr := cmd.Wait()
			s.recordExit(sctx, cmd.ProcessState, waitErr)
			s.leftovers = stopLeftovers(cmd)
			_ = ensurePrivateTemp(opts)
			close(s.done)
			m.notifyExit(s)
		}()
	}
	started = true

	if run.timeout > 0 {
		timer := time.AfterFunc(time.Duration(run.timeout)*time.Second, func() { cancel(errTimedOut) })
		context.AfterFunc(sctx, func() { timer.Stop() })
	}

	timer := time.NewTimer(time.Duration(run.wait) * time.Second)
	defer timer.Stop()

	grace := execIdleGrace

	var idleTick <-chan time.Time
	if grace > 0 {
		idle := time.NewTicker(min(time.Second, grace))
		defer idle.Stop()
		idleTick = idle.C
	}

	idled, matched := false, false

waiting:
	for {
		select {
		case <-s.done:
			m.remove(id)
			result, denial := completedRun(s)
			return result, denial, nil
		case <-timer.C:
			break waiting
		case <-ctx.Done():
			break waiting
		case <-s.matched():
			// Let a command report that ends right after its last line.
			settle := time.NewTimer(watchSettle)
			select {
			case <-s.done:
			case <-ctx.Done():
			case <-settle.C:
			}
			settle.Stop()
			matched = true
			break waiting
		case <-idleTick:
			if s.idleFor(grace) {
				idled = true
				break waiting
			}
		}
	}

	if s.exited() {
		m.remove(id)
		result, denial := completedRun(s)
		return result, denial, nil
	}

	output := s.drain()
	m.markBackgrounded(s)

	notice := fmt.Sprintf("Still running with session_id %d — use exec_session to poll output, send input, or kill it", id)
	if matched {
		notice = fmt.Sprintf("Printed a line that matches notify_on; still running with session_id %d — later matches notify you", id)
	} else if idled {
		notice = fmt.Sprintf("Started and idle (no new output for %s), running with session_id %d — use exec_session to poll output, send input, or kill it", grace, id)
	}
	if run.notifyOn != nil && !matched {
		notice += "; output that matches notify_on will notify you"
	}
	return s.result(sessionResult(output, notice)), "", nil
}

func executeExecSession(ctx context.Context, m *ExecManager, elicit *tool.Elicitation, args map[string]any) (tool.Result, error) {
	if err := ctx.Err(); err != nil {
		return tool.Result{}, err
	}
	if err := validateExecArgs(args, []string{"input", "notify_on"}, []string{"eof", "kill"}); err != nil {
		return tool.Result{}, err
	}
	watch, err := parseWatchPattern(args)
	if err != nil {
		return tool.Result{}, err
	}
	_, setWatch := args["notify_on"].(string)
	id, present, err := tool.PositiveIntArg(args, "session_id")
	if err != nil {
		return tool.Result{}, err
	}
	if !present {
		return tool.Result{}, fmt.Errorf("session_id is required")
	}

	wait := defaultSessionWait
	if value, present, err := tool.NonNegIntArg(args, "wait"); present {
		if err != nil {
			return tool.Result{}, err
		}
		wait = value
	}
	if wait > maxExecWait {
		wait = maxExecWait
	}
	s := m.acquireWait(id)
	if s == nil {
		return tool.Result{}, fmt.Errorf("no session with id %d (it may have exited and been cleaned up)", id)
	}
	defer m.endWait(s)

	if kill, _ := args["kill"].(bool); kill {
		s.cancel(nil)
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
		}

		if s.exited() {
			m.remove(id)
			result := completedSessionResult(s)
			if s.interrupted.Load() {
				result.Content.AppendText(fmt.Sprintf("\nSession %d killed", id))
			}
			return result, nil
		}
		m.markBackgrounded(s)
		notice := fmt.Sprintf("Session %d kill signalled; the process has not exited yet", id)
		return s.result(sessionResult(s.drain(), notice)), nil
	}

	input, _ := args["input"].(string)
	input = decodeInput(input)
	if s.exited() {
		m.remove(id)
		result := completedSessionResult(s)
		if input != "" {
			result.Content.AppendText(" (input was not delivered)")
		}
		return result, nil
	}

	notice := ""
	if setWatch {
		m.setWatch(s, watch)
		notice = "; it no longer notifies you of output"
		if watch != nil {
			m.followOutput(s)
			notice = "; output that matches notify_on will notify you"
		}
	}

	eof, _ := args["eof"].(bool)
	if s.interpreted && (input != "" || eof) {
		return tool.Result{}, errors.New("commands take no input here; pass it in the command, such as with a here-document")
	}
	if result, err := applySessionInput(ctx, m, s, elicit, input, eof); err != nil || result != nil {
		if result != nil {
			return *result, err
		}
		return tool.Result{}, err
	}

	timer := time.NewTimer(time.Duration(wait) * time.Second)
	defer timer.Stop()

	select {
	case <-s.done:
		m.remove(id)
		return completedSessionResult(s), nil
	case <-timer.C:
	case <-ctx.Done():
	case <-s.outputAvailable():
		// Coalesce a short burst and let the process reaper report a command
		// that printed its final line immediately before exiting.
		if wait > 0 {
			settle := time.NewTimer(20 * time.Millisecond)
			select {
			case <-s.done:
			case <-timer.C:
			case <-ctx.Done():
			case <-settle.C:
			}
			settle.Stop()
		}
	}

	if s.exited() {
		m.remove(id)
		return completedSessionResult(s), nil
	}

	output := s.drain()
	if output == "" {
		return s.result(fmt.Sprintf("(no new output; session %d still running%s)", id, notice)), nil
	}
	return s.result(sessionResult(output, fmt.Sprintf("Session %d still running%s", id, notice))), nil
}

func writeSessionInput(ctx context.Context, m *ExecManager, id int, s *execSession, elicit *tool.Elicitation, input string) (*tool.Result, error) {
	if err := s.lockInput(ctx); err != nil {
		return nil, err
	}
	defer s.unlockInput()
	return writeSessionInputLocked(ctx, m, id, s, elicit, input)
}

func writeSessionInputLocked(ctx context.Context, m *ExecManager, id int, s *execSession, elicit *tool.Elicitation, input string) (*tool.Result, error) {
	// Serialize input writes and retain the current logical line. Without this,
	// an agent can submit "r" and "m -rf ...\n" in separate calls while each
	// individual call looks harmless to the classifier.
	combined := s.pendingInput + input
	if s.tty {
		combined = applyInputEditing(s.pendingInput, input)
	}
	submitted, remainder := splitSubmittedInput(combined)
	// A sandboxed process stays confined whatever its line editor holds, so keys
	// this code cannot model are no reason to review its input. Such a key can
	// still submit the line, which is then read as typed so far.
	control := hasImmediateTerminalControl(input)
	immediateControl := control && !s.sandboxed
	uncertain := s.inputUncertain && !s.sandboxed
	dangerous := immediateControl || uncertain || control && s.inputNeedsApproval(combined)
	approvalText := strings.TrimRight(submitted, "\r\n")
	if dangerous && approvalText == "" {
		approvalText = s.pendingInput + input
	}
	if immediateControl {
		approvalText += "  [input contains an active terminal control]"
	}
	if uncertain {
		approvalText += "  [terminal input state is unknown]"
	}
	if submitted != "" {
		// The sandboxed check reads text of any length, but not a pending line
		// that was cut when it outgrew the limit.
		overflowed := s.inputOverflow || !s.sandboxed && len(submitted) > maxClassifiableBytes
		dangerous = dangerous || overflowed || s.inputNeedsApproval(submitted)
		if overflowed {
			approvalText += "  [input line exceeded classifier limit]"
		}
	}
	// An interactive process can change cwd, aliases, or interpreter between
	// writes. An earlier approval for identical input is not reusable.
	if err := confirmIfDangerous(ctx, elicit, "terminal_input", approvalText, dangerous); err != nil {
		return nil, err
	}

	if err := s.writeInput(ctx, input); err != nil {
		s.inputUncertain = true
		if ctx.Err() != nil {
			return nil, err
		}
		if s.exited() {
			m.remove(id)
			result := completedSessionResult(s)
			result.Content.AppendText(" (input was not delivered)")
			return &result, nil
		}
		return nil, fmt.Errorf("failed to write to stdin: %w", err)
	}

	s.inputOverflow = (s.inputOverflow && submitted == "") || len(remainder) > maxClassifiableBytes
	if len(remainder) > maxClassifiableBytes {
		remainder = remainder[:maxClassifiableBytes]
		for len(remainder) > 0 && !utf8.ValidString(remainder) {
			remainder = remainder[:len(remainder)-1]
		}
	}
	s.pendingInput = remainder
	s.inputUncertain = terminalInputUncertainAfter(s.inputUncertain, input)
	return nil, nil
}

func confirmPendingSessionInputLocked(ctx context.Context, s *execSession, elicit *tool.Elicitation) error {
	uncertain := !s.sandboxed && s.inputUncertain
	if s.pendingInput == "" && !s.inputOverflow && !uncertain {
		return nil
	}
	text := s.pendingInput
	if s.inputOverflow {
		text += "  [input line exceeded classifier limit]"
	}
	if uncertain {
		text += "  [terminal input state is unknown]"
	}
	return confirmIfDangerous(ctx, elicit, "terminal_input", text, s.inputOverflow || uncertain || s.inputNeedsApproval(s.pendingInput))
}

// inputNeedsApproval judges text typed into the session. Without a sandbox the
// full classifier reads it as written, control characters included. Inside
// one, only destructive commands count and uninterpreted keys are dropped.
func (s *execSession) inputNeedsApproval(text string) bool {
	if !s.sandboxed {
		return IsDangerousCommand(text)
	}
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case isUnmodelledTerminalControl(r):
			return -1
		}
		return r
	}, text)
	return IsDestructiveCommand(text, s.workdir)
}

func hasImmediateTerminalControl(input string) bool {
	for _, r := range input {
		if isUnmodelledTerminalControl(r) {
			return true
		}
	}
	return false
}

func isUnmodelledTerminalControl(r rune) bool {
	switch r {
	case '\n', '\r', '\b', '\x7f', '\x15':
		return false
	}
	return r < ' '
}

// A newline after an unmodelled key submits the unknown readline buffer and
// restores a known empty line. A later control key makes it uncertain again.
func terminalInputUncertainAfter(uncertain bool, input string) bool {
	for _, r := range input {
		switch {
		case r == '\n' || r == '\r':
			uncertain = false
		case isUnmodelledTerminalControl(r):
			uncertain = true
		}
	}
	return uncertain
}

func applyInputEditing(pending, input string) string {
	line := []rune(pending)
	for _, r := range input {
		switch r {
		case '\b', '\x7f':
			if len(line) > 0 && line[len(line)-1] != '\n' && line[len(line)-1] != '\r' {
				line = line[:len(line)-1]
			}
		case '\x15': // Ctrl-U: erase back to the current line boundary.
			for len(line) > 0 && line[len(line)-1] != '\n' && line[len(line)-1] != '\r' {
				line = line[:len(line)-1]
			}
		default:
			line = append(line, r)
		}
	}
	return string(line)
}

func splitSubmittedInput(input string) (submitted, remainder string) {
	last := strings.LastIndexAny(input, "\r\n")
	if last < 0 {
		return "", input
	}
	return input[:last+1], input[last+1:]
}

func (s *execSession) result(content string) tool.Result {
	return tool.Result{
		Content: tool.TextContent(content),
		Metadata: map[string]any{
			"session_id": s.id,
			"validation": s.validation,
			"command":    s.command,
			"workdir":    s.workdir,
		},
	}
}

const sandboxDenialNotice = "Possible sandbox denial; this output alone does not establish the cause. If the command needs network access or a write outside the writable roots, retry it with sandbox_permissions: \"require_permissions\" plus network: true or writable_roots for that specific access. Commands that need host credentials keep default permissions. For an unwritable disposable cache or temp path, redirect only that path to private temp as described in exec. Do not bypass approval denials."

func completedSessionResult(s *execSession) tool.Result {
	result, denial := completedRun(s)
	if denial != "" {
		result.Content.AppendText("\n" + sandboxDenialNotice)
	}
	return result
}

// completedRun reports an exited session and the output line suggesting the sandbox blocked it, if any.
func completedRun(s *execSession) (tool.Result, string) {
	duration := s.exitedAt.Sub(s.started)
	if s.exitedAt.IsZero() {
		duration = time.Since(s.started)
	}
	output := s.drain()
	denial := ""
	if s.sandboxed && !s.interpreted {
		denial = sandboxDenial(output, s.exitErr, s.network)
	}
	result := s.result(sessionResult(output, s.exitNotice()))
	result.IsError = s.failed()
	result.Metadata["duration_ms"] = duration.Milliseconds()
	if exitErr, ok := errors.AsType[exitCoder](s.exitErr); ok {
		result.Metadata["exit_code"] = exitErr.ExitCode()
	} else if s.exitErr == nil {
		result.Metadata["exit_code"] = 0
	}
	return result, denial
}

func classifyExecSession(args map[string]any) tool.Effect {
	if args == nil {
		return tool.EffectDynamic
	}
	if input, _ := args["input"].(string); input != "" {
		decoded := decodeInput(input)
		if decoded != "\x03" && (IsDangerousCommand(decoded) || hasImmediateTerminalControl(decoded)) {
			return tool.EffectDangerous
		}
	}
	if kill, _ := args["kill"].(bool); kill {
		return tool.EffectMutates
	}
	if eof, _ := args["eof"].(bool); eof {
		return tool.EffectMutates
	}
	if input, _ := args["input"].(string); input != "" {
		return tool.EffectMutates
	}
	return tool.EffectReadOnly
}

func sessionResult(output, notice string) string {
	if output == "" {
		return notice
	}
	return output + "\n\n" + notice
}

// decodeInput turns C-style escape sequences in interactive input into their
// real bytes, so models that emit escape TEXT like \u001b or \n instead of the
// actual control bytes still drive interactive programs. strconv.UnquoteChar
// handles the standard escapes; \e (Esc) is the only common alias it lacks.
// Unrecognized escapes keep their backslash so regexes and paths survive.
func decodeInput(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			i++
			continue
		}

		if i+1 < len(s) && s[i+1] == 'e' {
			b.WriteByte(0x1b)
			i += 2
			continue
		}

		r, multibyte, tail, err := strconv.UnquoteChar(s[i:], 0)
		if err != nil {
			b.WriteByte(s[i])
			i++
			continue
		}

		if multibyte {
			b.WriteRune(r)
		} else {
			b.WriteByte(byte(r))
		}
		i = len(s) - len(tail)
	}

	return b.String()
}
