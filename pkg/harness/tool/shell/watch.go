package shell

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/text"
)

const (
	defaultWatchWait = 5
	maxPatternBytes  = 1000
	maxWatchedLine   = 8 << 10 // Longer lines are matched on their start.
	maxReportedLine  = 400
	maxReportedLines = 30
)

var errNoOutputWatch = errors.New("notify_on is not available here; poll with exec_session")

var (
	// watchSettle collects the lines that follow a match closely.
	watchSettle = 500 * time.Millisecond
	// Every notification makes the agent work, so output that keeps matching
	// is reported at growing intervals until it pauses for one of them.
	watchInterval    = 10 * time.Second
	maxWatchInterval = 5 * time.Minute
)

// ExecOutput reports lines a background command printed that match the
// pattern the agent asked to be notified on.
type ExecOutput struct {
	SessionID   int
	Command     string
	Description string
	Pattern     string
	Lines       []string // The latest ones, shortened.
	Total       int      // Matching lines since the previous report.
	Elapsed     time.Duration
}

// OnOutput sets the receiver of ExecOutput. Without one the tools do not
// offer notify_on. It must be called before ExecTools.
func (m *ExecManager) OnOutput(fn func(ExecOutput)) { m.onOutput = fn }

// outputWatch finds matching lines in the output of one session. The mutex of
// the session guards it.
type outputWatch struct {
	pattern *regexp.Regexp
	partial []byte
	cut     bool // The rest of the current line is too long to keep.
	lines   []string
	total   int
	matched chan struct{} // Signals pending lines.
	stop    chan struct{}

	following bool
}

func parseWatchPattern(args map[string]any) (*regexp.Regexp, error) {
	source, _ := args["notify_on"].(string)
	if source == "" {
		return nil, nil
	}
	if len(source) > maxPatternBytes {
		return nil, fmt.Errorf("notify_on must not exceed %d bytes", maxPatternBytes)
	}
	pattern, err := regexp.Compile(source)
	if err != nil {
		return nil, fmt.Errorf("notify_on must be a regular expression in Go syntax: %w", err)
	}
	if pattern.MatchString("") {
		return nil, errors.New("notify_on matches empty lines; use a pattern that needs at least one character, such as \".\"")
	}
	return pattern, nil
}

func newOutputWatch(pattern *regexp.Regexp) *outputWatch {
	return &outputWatch{pattern: pattern, matched: make(chan struct{}, 1), stop: make(chan struct{})}
}

func (w *outputWatch) write(p []byte) {
	for len(p) > 0 {
		end := bytes.IndexByte(p, '\n')
		part := p
		if end >= 0 {
			part = p[:end]
		}
		if room := maxWatchedLine - len(w.partial); len(part) > room {
			part, w.cut = part[:max(room, 0)], true
		}
		if !w.cut || len(w.partial) < maxWatchedLine {
			w.partial = append(w.partial, part...)
		}
		if end < 0 {
			return
		}
		w.endLine()
		p = p[end+1:]
	}
}

func (w *outputWatch) endLine() {
	line := sanitizeOutput(string(w.partial))
	w.partial, w.cut = w.partial[:0], false
	if !w.pattern.MatchString(line) {
		return
	}
	w.total++
	w.lines = append(w.lines, text.TruncateHead(line, maxReportedLine))
	if len(w.lines) > maxReportedLines {
		w.lines = w.lines[1:]
	}
	w.signal()
}

func (w *outputWatch) signal() {
	select {
	case w.matched <- struct{}{}:
	default:
	}
}

func (w *outputWatch) clear() { w.lines, w.total = nil, 0 }

// matched is ready when the watch of the session found a line.
func (s *execSession) matched() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watch == nil {
		return nil
	}
	return s.watch.matched
}

// setWatch replaces the pattern of a session; nil ends the notifications.
func (m *ExecManager) setWatch(s *execSession, pattern *regexp.Regexp) {
	s.mu.Lock()
	if s.watch != nil {
		close(s.watch.stop)
		s.watch = nil
	}
	if pattern != nil {
		s.watch = newOutputWatch(pattern)
	}
	s.mu.Unlock()
}

// followOutput reports matches from the time the session is in the background.
func (m *ExecManager) followOutput(s *execSession) {
	s.mu.Lock()
	w := s.watch
	if w == nil || w.following || m.onOutput == nil {
		s.mu.Unlock()
		return
	}
	w.following = true
	s.mu.Unlock()
	settle, shortest, longest := watchSettle, watchInterval, maxWatchInterval
	go func() {
		interval := shortest
		var last time.Time
		pause := func(d time.Duration) bool {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-timer.C:
				return true
			case <-w.stop:
				return false
			case <-s.done:
				return true
			}
		}
		for {
			select {
			case <-w.matched:
			case <-w.stop:
				return
			case <-s.done:
				m.reportOutput(s, w)
				return
			}
			since := time.Since(last)
			delay := settle
			switch {
			case last.IsZero():
			case since < interval:
				delay = max(delay, interval-since)
				interval = min(2*interval, longest)
			case since >= 2*interval:
				interval = shortest
			}
			if !pause(delay) {
				return
			}
			if m.reportOutput(s, w) {
				last = time.Now()
			}
		}
	}()
}

// reportOutput hands over the pending matches. While a tool call waits for the
// session they are part of its result instead.
func (m *ExecManager) reportOutput(s *execSession, w *outputWatch) bool {
	m.mu.Lock()
	if !s.backgrounded || s.waiters > 0 || s.notified || m.sessions[s.id] != s {
		m.mu.Unlock()
		return false
	}
	s.mu.Lock()
	report := ExecOutput{
		SessionID: s.id, Command: s.command, Description: s.description, Pattern: w.pattern.String(),
		Lines: w.lines, Total: w.total, Elapsed: time.Since(s.started),
	}
	w.clear()
	s.mu.Unlock()
	m.mu.Unlock()
	if report.Total == 0 {
		return false
	}
	m.onOutput(report)
	return true
}

// resumeOutput looks again for matches that arrived while a tool call waited.
func (s *execSession) resumeOutput() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watch != nil && s.watch.total > 0 {
		s.watch.signal()
	}
}
