package code

import (
	"fmt"
	"strings"
	"time"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/task"
	"github.com/adrianliechti/wingman-agent/pkg/text"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const spinnerInterval = 100 * time.Millisecond

func formatElapsed(d time.Duration) string {
	secs := int(d.Seconds())
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	if secs < 3600 {
		return fmt.Sprintf("%dm %02ds", secs/60, secs%60)
	}
	return fmt.Sprintf("%dh %02dm", secs/3600, (secs%3600)/60)
}

// activityStatus renders transient model/tool state for the existing footer
// row, keeping the composer rails stable while a turn runs.
func (a *App) activityStatus(width int) string {
	t := theme.Default
	phase := a.getPhase()

	// While a question is pending the agent is waiting on the user; a
	// spinner would be misleading.
	if a.promptActive || a.askActive {
		return colored(t.Yellow, "Waiting for your response")
	}
	if a.queuePaused && phase == PhaseIdle {
		return colored(t.Yellow, "Queue paused · ctrl+q to resume")
	}
	if phase == PhaseIdle {
		return ""
	}

	frame := spinnerFrames[a.spinnerFrame%len(spinnerFrames)]
	if !a.motion.enabled || !a.termFocused {
		frame = "•"
	}

	var label string
	var color = t.Cyan

	switch phase {
	case PhasePreparing:
		label, color = "Preparing", t.BrBlack
	case PhaseThinking, PhaseStreaming:
		label, color = "Thinking", t.Cyan
		if summary := a.reasoningStatus(); summary != "" {
			label = summary
		}
	case PhaseToolRunning:
		label, color = "Running", t.Yellow
	case PhaseRetrying:
		label, color = "Retrying", t.Yellow
	case PhaseStopping:
		label, color = "Stopping", t.Yellow
	}

	suffix := ""
	if phase != PhasePreparing && !a.phaseStart.IsZero() {
		suffix = " " + formatElapsed(time.Since(a.phaseStart)) + " · esc stop"
		if phase != PhaseStopping {
			suffix += " · enter steer · alt+enter queue"
		}
	}
	label = termtext.Truncate(label, max(width-termtext.Width(suffix)-2, 1), "…")
	styled := colored(color, label)
	if a.motion.enabled && a.termFocused && !a.selecting && !a.selActive {
		styled = shimmerStatus(label, time.Since(a.phaseStart), color)
		a.motion.schedule(50 * time.Millisecond)
	}
	return colored(color, frame+" ") + styled + dim(suffix)
}

func (a *App) contextLeftPercent() (int, bool) {
	if a.lastInputTokens <= 0 {
		return 0, false
	}

	window := a.contextWindow
	if window <= 0 {
		_, currentModel := a.agent.Models(a.sessionID)
		window = int64(harness.ContextWindowFor(currentModel))
	}
	if window <= 0 {
		return 0, false
	}

	left := max(0, (window-a.lastInputTokens)*100/window)
	return int(left), true
}

const branchInterval = 2 * time.Second

// refreshBranch follows checkouts by the agent, the user and other programs.
func (a *App) refreshBranch(now time.Time) {
	if now.Sub(a.branchAt) < branchInterval {
		return
	}
	workspace := a.agent.Workspace()
	if _, remote := a.remote(); remote || workspace == nil {
		return
	}
	a.branchAt = now
	branch := ""
	if state, err := changes.ReadState(workspace.System(), workspace.RootPath); err == nil {
		switch {
		case state.Rebasing != "":
			branch = state.Rebasing
		case state.Branch != "":
			branch = state.Branch
		case state.Head != "":
			branch = state.Head[:7]
		}
		if state.Operation != "" {
			branch += " (" + state.Operation + ")"
		}
	}
	if branch != a.branch {
		a.branch = branch
		a.invalidate()
	}
}

// footerLine renders key hints left and session facts right, dropping hints
// from the right of the hint list until everything fits.
func (a *App) footerLine(width int) string {
	a.mouse.footer = nil
	t := theme.Default

	var right []string
	if a.queueCount > 0 {
		right = append(right, dim(fmt.Sprintf("%d queued", a.queueCount)))
	}
	var reg *task.Registry
	if provider, ok := a.agent.(taskProvider); ok {
		reg = provider.Tasks(a.sessionID)
	}
	if reg != nil {
		if running, _ := reg.Counts(); running == 1 {
			right = append(right, colored(t.Cyan, "1 agent"))
		} else if running > 1 {
			right = append(right, colored(t.Cyan, fmt.Sprintf("%d agents", running)))
		}
	}

	if scheduled := a.activeScheduleCount(); scheduled == 1 {
		right = append(right, colored(t.Cyan, "1 scheduled"))
	} else if scheduled > 1 {
		right = append(right, colored(t.Cyan, fmt.Sprintf("%d scheduled", scheduled)))
	}

	showFreshUsage := a.getPhase() == PhaseIdle && time.Now().Before(a.usageVisibleUntil)
	if showFreshUsage && (a.inputTokens > 0 || a.outputTokens > 0) {
		tokens := fmt.Sprintf("↑%s ↓%s", text.FormatTokens(a.inputTokens), text.FormatTokens(a.outputTokens))
		right = append(right, dim(tokens))
	}

	if left, ok := a.contextLeftPercent(); a.getPhase() == PhaseIdle && ok && (showFreshUsage || left <= 30) {
		color := t.BrBlack
		switch {
		case left <= 10:
			color = t.Red
		case left <= 30:
			color = t.Yellow
		}
		context := fmt.Sprintf("%d%%", left)
		right = append(right, colored(color, context))
	}

	rightText := strings.Join(right, dim(" · "))
	withRight := func(left string) string {
		gap := width - 2*len(cellIndent) - termtext.Width(left) - termtext.Width(rightText)
		if gap >= 2 {
			return cellIndent + left + strings.Repeat(" ", gap) + rightText
		}
		return cellIndent + termtext.Truncate(left, width-len(cellIndent), "…")
	}

	if status := a.voiceStatus(); status != "" {
		return withRight(status)
	}

	if a.footerHint != "" {
		return withRight(colored(t.Yellow, a.footerHint))
	}

	if a.toast != nil {
		return withRight(colored(a.toast.color, a.toast.message))
	}

	if a.operation != operationNone {
		label, color := "Updating session", t.Cyan
		switch a.operation {
		case operationShell:
			label, color = "Running shell command", t.Magenta
		case operationCompact:
			label = "Compacting context"
		}
		return withRight(colored(color, label+" · Esc cancels"))
	}
	if activity := a.activityStatus(width - 2*len(cellIndent) - termtext.Width(rightText)); activity != "" {
		return withRight(activity)
	}

	if a.isShellInput() {
		return withRight(dim("enter") + " " + colored(t.Foreground, "run command") + dim("  esc") + " " + colored(t.Foreground, "exit shell"))
	}

	type footerCommand struct {
		text string
		key  tui.KeyEvent
	}
	hint := func(key, label string, event tui.KeyEvent) footerCommand {
		return footerCommand{text: dim(key) + " " + colored(t.Foreground, label), key: event}
	}
	hints := []footerCommand{hint("ctrl+p", "commands", tui.KeyEvent{Key: tui.KeyCtrl, Rune: 'p'})}
	if _, remote := a.remote(); !remote {
		hints = append(hints, hint("@", "files", tui.KeyEvent{Key: tui.KeyRune, Rune: '@'}))
	}
	other := "plan"
	if _, current := a.agent.Modes(a.sessionID); current == code.PlanModeID {
		other = "agent"
	}
	hints = append(hints,
		hint("tab", other, tui.KeyEvent{Key: tui.KeyTab}),
		hint("ctrl+o", "transcript", tui.KeyEvent{Key: tui.KeyCtrl, Rune: 'o'}),
	)
	if a.editor != nil && a.editor.hasLongPaste() {
		hints = append([]footerCommand{hint("alt+e", "expand paste", tui.KeyEvent{Key: tui.KeyRune, Rune: 'e', Alt: true})}, hints...)
	}

	sep := dim("  ")
	rightWidth := termtext.Width(rightText)

	// The branch, or the agent of another computer, is worth showing only beside every hint.
	place := ""
	if _, remote := a.remote(); remote {
		place = a.agent.Name()
	} else if a.branch != "" {
		place = "⎇ " + a.branch
	}
	if place != "" {
		text := dim(termtext.Truncate(place, 34, "…"))
		if rightText != "" {
			text = rightText + dim(" · ") + text
		}
		full := 0
		for _, hint := range hints {
			full += termtext.Width(hint.text) + termtext.Width(sep)
		}
		if width-2*len(cellIndent)-full-termtext.Width(text) >= 2 {
			rightText, rightWidth = text, termtext.Width(text)
		}
	}

	for n := len(hints); n >= 0; n-- {
		parts := make([]string, n)
		for i := range n {
			parts[i] = hints[i].text
		}
		leftText := strings.Join(parts, sep)
		gap := width - 2*len(cellIndent) - termtext.Width(leftText) - rightWidth

		if gap >= 2 {
			x := termtext.Width(cellIndent)
			for _, hint := range hints[:n] {
				w := termtext.Width(hint.text)
				a.mouse.footer = append(a.mouse.footer, mouseAction{bounds: mouseRect{x: x, width: w, height: 1}, key: hint.key})
				x += w + termtext.Width(sep)
			}
			return cellIndent + leftText + strings.Repeat(" ", gap) + rightText
		}
	}

	return cellIndent + termtext.Truncate(rightText, width-len(cellIndent), "…")
}
