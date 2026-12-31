package code

import (
	"fmt"
	"strings"
	"time"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// Overlay is a full-screen view replacing the chat frame. HandleKey returns
// true when the overlay should close.
type Overlay interface {
	HandleKey(ev tui.KeyEvent) bool
	Render(width, height int) []string
}

func (a *App) openOverlay(o Overlay) {
	a.overlay = o
	a.invalidate()
}

func (a *App) closeOverlay() {
	if closer, ok := a.overlay.(interface{ Close() }); ok {
		closer.Close()
	}
	a.overlay = nil
	a.invalidate()
}

// pager is a scrollable line view with a title header and hint footer.
type pager struct {
	title string
	lines []string
	hints string

	scroll tui.Scroll
}

func (p *pager) resize(height int) { p.scroll.Resize(height-3, len(p.lines)) }

// pagingKey maps the movement keys of vi and less to the usual ones.
func pagingKey(ev tui.KeyEvent) tui.KeyEvent {
	if ev.Key == tui.KeyRune {
		switch ev.Rune {
		case 'j':
			return tui.KeyEvent{Key: tui.KeyDown}
		case 'k':
			return tui.KeyEvent{Key: tui.KeyUp}
		case 'g':
			return tui.KeyEvent{Key: tui.KeyHome}
		case 'G':
			return tui.KeyEvent{Key: tui.KeyEnd}
		}
	}
	return ev
}

func (p *pager) HandleKey(ev tui.KeyEvent, height int) bool {
	if ev.Key == tui.KeyEsc || ev.Key == tui.KeyCtrl && ev.Rune == 'c' || ev.Key == tui.KeyRune && ev.Rune == 'q' {
		return true
	}
	p.resize(height)
	p.scroll.HandleKey(pagingKey(ev))
	return false
}

func (p *pager) HandleMouse(ev tui.MouseEvent, height int) {
	p.resize(height)
	p.scroll.HandleMouse(ev)
}

func (p *pager) Render(width, height int) []string {
	t := theme.Default
	p.resize(height)
	rows := p.scroll.Rows

	percent := 100
	if !p.scroll.AtEnd() {
		percent = (p.scroll.Offset + rows) * 100 / len(p.lines)
	}

	head := closeHeader(cellIndent+bold(p.title), width)
	ruleWidth := max(width-2*len(cellIndent), 10)
	pct := fmt.Sprintf(" %d%% ", percent)
	rule := colored(t.Border, strings.Repeat("─", ruleWidth-termtext.Width(pct)-2)) + dim(pct) + colored(t.Border, "──")

	lines := []string{head, cellIndent + rule}

	// Lines were wrapped at open time; a narrower terminal since then must
	// not leak over-wide lines into the renderer.
	for row := range rows {
		line := ""
		if index := p.scroll.Offset + row; index < len(p.lines) {
			line = p.lines[index]
		}
		lines = append(lines, scrollbarLine(line, width, scrollMarker(row, p.scroll)))
	}

	lines = append(lines, cellIndent+p.hints)

	return lines
}

// infoOverlay pages through lines it rebuilds on every render, so it follows what it shows.
type infoOverlay struct {
	build  func(width int) (title string, lines []string)
	pager  pager
	height int
}

func (a *App) showInfo(build func(width int) (title string, lines []string)) {
	o := &infoOverlay{build: build}
	o.pager.hints = dim("↑↓/jk/wheel scroll · g/G top/bottom · esc back to chat")
	a.openOverlay(o)
}

func (o *infoOverlay) Render(width, height int) []string {
	o.height = height
	o.pager.title, o.pager.lines = o.build(width)
	return o.pager.Render(width, height)
}

func (o *infoOverlay) HandleKey(ev tui.KeyEvent) bool {
	return o.pager.HandleKey(ev, o.height)
}

func (o *infoOverlay) HandleMouse(ev tui.MouseEvent) {
	o.pager.HandleMouse(ev, o.height)
}

// transcriptLines renders committed messages with nothing truncated. A nil
// isToolHidden shows every tool result.
func transcriptLines(messages []harness.Message, width int, isToolHidden func(string) bool) []string {
	var lines []string

	for _, msg := range messages {
		if msg.Hidden {
			continue
		}
		for _, c := range msg.Content {
			if c.Hidden {
				continue
			}
			switch {
			case c.ToolResult != nil:
				if isToolHidden != nil && isToolHidden(c.ToolResult.Name) {
					continue
				}
				lines = append(lines, cellTool(c.ToolResult, width, true)...)
			case c.Reasoning != nil && c.Reasoning.Summary != "":
				lines = append(lines, cellReasoning(c.Reasoning.Summary, width, true)...)
				lines = append(lines, "")
			case c.AsText() != "":
				switch msg.Role {
				case harness.RoleUser:
					if cmd, output, exitCode, ok := code.ParseUserShellCommand(c.AsText()); ok {
						lines = append(lines, cellUserShell(cmd, output, exitCode, width, true)...)
					} else if isCommandEcho(c.AsText()) {
						lines = append(lines, cellCommand(c.AsText(), width)...)
					} else {
						lines = append(lines, cellUser(c.AsText(), width)...)
					}
				case harness.RoleAssistant:
					lines = append(lines, cellAssistant(c.AsText(), width, theme.Default.Green, "")...)
				}
			}
		}
	}

	return lines
}

// taskOverlay is a live window onto a synchronous or background agent's transcript: while
// the task runs it re-snapshots the messages (throttled) and follows the
// bottom until the user scrolls away.
type taskOverlay struct {
	task   *task.Task
	pager  pager
	height int
	follow bool

	builtAt     time.Time
	builtWidth  int
	builtStatus task.Status
}

func (a *App) showTaskPeek(t *task.Task) {
	o := &taskOverlay{
		task:   t,
		follow: true,
	}
	o.pager.hints = dim("↑↓/jk/wheel scroll · g/G top/bottom · esc back to chat")
	a.openOverlay(o)
}

func (o *taskOverlay) rebuild(width int, status task.Status) {
	title := fmt.Sprintf("agent %s · %s · %s · %s", o.task.ID, o.task.AgentType, status, o.task.Elapsed().Round(time.Second))
	if status == task.StatusRunning {
		if activity := o.task.Activity(); activity != "" {
			title += " · " + activity
		}
	}
	o.pager.title = title

	lines := transcriptLines(o.task.PeekMessages(), width, nil)
	if len(lines) == 0 {
		lines = []string{cellIndent + dim("No output yet…")}
	}
	o.pager.lines = lines
	if o.follow {
		o.pager.scroll.Offset = len(lines)
	}
}

const taskPeekRefresh = 500 * time.Millisecond

func (o *taskOverlay) Render(width, height int) []string {
	o.height = height

	status := o.task.Status()
	if o.pager.lines == nil || width != o.builtWidth || status != o.builtStatus ||
		(status == task.StatusRunning && time.Since(o.builtAt) > taskPeekRefresh) {
		o.rebuild(width, status)
		o.builtAt = time.Now()
		o.builtWidth = width
		o.builtStatus = status
	}

	return o.pager.Render(width, height)
}

func (o *taskOverlay) HandleKey(ev tui.KeyEvent) bool {
	switch {
	case ev.Key == tui.KeyEnd, ev.Key == tui.KeyRune && ev.Rune == 'G':
		o.follow = true
	case ev.Key == tui.KeyUp, ev.Key == tui.KeyPgUp, ev.Key == tui.KeyHome,
		ev.Key == tui.KeyRune && (ev.Rune == 'k' || ev.Rune == 'g'):
		o.follow = false
	}
	return o.pager.HandleKey(ev, o.height)
}

func (o *taskOverlay) HandleMouse(ev tui.MouseEvent) {
	if ev.Kind == tui.MouseWheel && ev.WheelDelta < 0 {
		o.follow = false
	}
	o.pager.HandleMouse(ev, o.height)
}
