package code

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/adrianliechti/go-cli/ansi"
	"github.com/adrianliechti/go-cli/markdown"
	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/model"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

func (a *App) welcomeLines(width int) []string {
	center := func(text string) string {
		pad := max((width-termtext.Width(text))/2, 0)
		return strings.Repeat(" ", pad) + text
	}

	var lines []string

	if width > 66 {
		for i, l := range theme.LogoLines {
			lines = append(lines, center(colored(theme.LogoColors[i%len(theme.LogoColors)], l)))
		}
	} else {
		lines = append(lines, center(bold("wingman")))
	}

	lines = append(lines, "")

	cwd := a.location()
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(cwd, home) {
		cwd = "~" + strings.TrimPrefix(cwd, home)
	}
	lines = append(lines, center(dim(termtext.Truncate(cwd, max(10, width-4), "…"))))

	return lines
}

func (a *App) isShellInput() bool {
	return !a.promptActive && !a.askActive && a.editor != nil && strings.HasPrefix(a.editor.Text(), "!")
}

func (a *App) composerChrome(width int) EditorChrome {
	t := theme.Default
	color := t.Border
	modeLabel := ""
	currentMode := a.currentMode()
	planMode := currentMode == code.PlanModeID
	unattendedMode := a.unattended()
	shellMode := a.isShellInput()
	if planMode {
		color = t.Yellow
	}
	if unattendedMode {
		color = t.Red
	}
	if planMode {
		modeLabel = colored(color, "PLAN")
	}
	if a.promptActive || a.askActive {
		color = t.Red
		modeLabel = colored(t.Red, "ANSWER")
	}

	var identity []string
	availableModels, currentModel := a.agent.Models(a.sessionID)
	if label := modelIdentity(availableModels, currentModel); label != "" {
		identity = append(identity, label)
	}
	if effort, _ := a.agent.Effort(a.sessionID); effort != "" && effort != "auto" && effort != "default" {
		identity = append(identity, effort)
	}
	topLabel := ""
	bottomLeft := modeLabel
	if planMode && !a.promptActive && !a.askActive {
		topLabel = modeLabel
		bottomLeft = ""
	}
	if shellMode {
		color = t.Magenta
		topLabel = colored(t.Magenta, "SHELL")
	}

	identityLabel := strings.Join(identity, " · ")
	identityStyle := ""
	if identityLabel != "" {
		identityStyle = dim(identityLabel)
		if unattendedMode {
			identityStyle = colored(t.Red, identityLabel)
		} else if planMode {
			identityStyle = colored(t.Yellow, identityLabel)
		}
	}

	return EditorChrome{
		TopLabel:    topLabel,
		BottomLeft:  bottomLeft,
		BottomRight: identityStyle,
		TopColor:    color,
		Attachments: a.attachmentLines(width),
	}
}

func modelIdentity(available []model.Model, current string) string {
	if current == "" || current == "default" || current == "auto" {
		return ""
	}
	for _, candidate := range available {
		if candidate.ID != current {
			continue
		}
		if candidate.Name != "" {
			return candidate.Name
		}
	}
	return model.Name(current)
}

// Cache only visible cell inputs. Spinner ticks, cursor movement, and hidden
// reasoning deltas do not require parsing and wrapping the same Markdown again.
type streamCellKey struct {
	hidden                                                 bool
	user, text, headings, toolName, toolHint, toolProgress string
	toolResult                                             *harness.ToolResult
	directory                                              string
	width                                                  int
	theme                                                  theme.Theme
}

type streamCellCache struct {
	key                              streamCellKey
	markdown                         *markdown.Renderer // reuses finished blocks
	user, tool, assistant, reasoning []string
}

func (c *streamCellCache) update(snapshot streamSnapshot, width int, hidden bool, directory string) {
	key := streamCellKey{
		user: snapshot.userText, text: snapshot.text, headings: snapshot.reasoningHeadings,
		toolName: snapshot.toolName, toolHint: snapshot.toolHint, toolProgress: snapshot.toolProgress,
		toolResult: snapshot.toolResult, width: width, hidden: hidden, theme: theme.Default, directory: directory,
	}
	if c.key == key {
		return
	}
	renderer := c.markdown
	if renderer == nil || c.key.width != width || c.key.directory != directory || c.key.theme != key.theme {
		renderer = newMarkdown(width-2, directory)
	}
	*c = streamCellCache{key: key, markdown: renderer}
	if key.user != "" {
		if isCommandEcho(key.user) {
			c.user = cellCommand(key.user, width)
		} else {
			c.user = cellUser(key.user, width)
		}
	}
	if key.toolName != "" && !key.hidden {
		c.tool = snapshot.toolLines(width, false)
	}
	if strings.TrimSpace(key.text) != "" {
		c.assistant = assistantLines(renderer, key.text, key.theme.BrBlack)
	}
	if key.headings != "" {
		c.reasoning = cellReasoningHeadings(key.headings, width)
	}
}

// streamCells renders the in-flight turn tail shown below the committed chat.
// Displaced snapshots keep earlier reasoning headings, messages, and tools
// visible while ACP waits until turn completion to commit the complete
// transcript. Reasoning bodies remain buffered for reconciliation and the
// transcript overlay; the live chat shows only their stable structured heading.
// Visible live cells follow the same cellFlow rules as committed cells (on a
// copy of the state).
func (a *App) streamCells(width int) []string {
	snapshots := a.snapshotStreamState()
	directory := ""
	if a.agent != nil {
		directory = a.agent.Workspace().RootPath
	}
	if len(a.streamCellCache) > len(snapshots) {
		clear(a.streamCellCache[len(snapshots):])
		a.streamCellCache = a.streamCellCache[:len(snapshots)]
	}
	for len(a.streamCellCache) < len(snapshots) {
		a.streamCellCache = append(a.streamCellCache, streamCellCache{})
	}

	flow := a.flow
	var lines []string

	for i, snapshot := range snapshots {
		cached := &a.streamCellCache[i]
		hidden := snapshot.toolName != "" && a.isToolHidden(snapshot.toolName)
		cached.update(snapshot, width, hidden, directory)
		if snapshot.userText != "" {
			if flow.gap() {
				lines = append(lines, "")
			}
			lines = append(lines, cached.user...)
		}

		if snapshot.toolName != "" && !hidden {
			cell := cached.tool
			if flow.beforeTool(len(cell) > 1) {
				lines = append(lines, "")
			}
			lines = append(lines, cell...)
		}

		if strings.TrimSpace(snapshot.text) != "" {
			if flow.gap() {
				lines = append(lines, "")
			}
			lines = append(lines, cached.assistant...)
		}

		if snapshot.reasoningHeadings != "" {
			cell := cached.reasoning
			if flow.beforeThought(len(cell) > 1) {
				lines = append(lines, "")
			}
			lines = append(lines, cell...)
		}
	}

	// While the spinner or a pinned prompt is visible the tail always ends
	// blank, so tool and reasoning cells never sit tight against it.
	if (a.isStreaming() || a.promptActive || a.askActive) && (a.flow.tool || len(lines) > 0) && (len(lines) == 0 || lines[len(lines)-1] != "") {
		lines = append(lines, "")
	}

	return lines
}

// render paints the full-screen frame: scrollable chat on top, then the
// status-rich composer and popup or footer pinned at the bottom. Queued input
// previews live at the tail of the scrollable chat until their turns start.
func (a *App) render() {
	a.motion.nextFrame = 0
	a.mouse = mouseLayout{}
	termWidth, height := a.term.Size()
	if termWidth <= 0 || height <= 0 {
		return
	}

	if a.overlay != nil {
		a.term.Render(a.overlay.Render(termWidth, height), nil)
		return
	}

	// The chat rewraps whenever the diff pane appears or disappears.
	panelWidth := a.diffPanelWidth(termWidth)
	if showing := panelWidth > 0; showing != a.diffPanelShowing {
		a.diffPanelShowing = showing
		a.rebuildChat()
	}
	width := termWidth
	if panelWidth > 0 {
		width = termWidth - panelWidth - 2
	}

	// Selection mode: the popup is the only live element — the composer and
	// footer would just be noise around it.
	listPopup := a.popup != nil && a.popup.standalone()

	// Bottom section, built first so the chat viewport gets the remainder.
	var bottom []string
	editorStart := 0
	modelRow := -1
	popupStart, popupRows, popupTopClip := 0, 0, 0
	var cursor tui.Pos
	hasCursor := false

	if listPopup {
		if a.popup.kind == popupPalette {
			a.popup.maxRows = max(1, min(10, height/3))
		} else {
			a.popup.maxRows = max(5, min(14, height/2))
		}
		above, below := "", ""
		if a.popup.kind == popupPalette {
			above, below = borderLine("", "", width), a.hintLine(a.popup, width)
		}
		if height >= 5 {
			bottom = append(bottom, above)
		}
		popupStart = len(bottom)
		popupLines := a.popup.Render(width)
		popupRows = len(popupLines)
		bottom = append(bottom, popupLines...)
		if height >= 5 {
			bottom = append(bottom, below)
		}

		// A long question must not push the options off-screen: keep the
		// tail, which holds the items.
		if len(bottom) > height {
			popupStart -= len(bottom) - height
			popupTopClip = 1 // The first retained row is replaced by an ellipsis.
			bottom = append([]string{dim("…")}, bottom[len(bottom)-height+1:]...)
		}
	} else {
		if a.askActive && len(a.askHeader) > 0 {
			bottom = append(bottom, a.askHeader...)
		}

		maxEditorRows := max(height/3, 5)

		var editorLines []string
		editorLines, cursor = a.editor.Render(width, maxEditorRows, a.composerChrome(width))
		a.renderComposerSparkle(editorLines, cursor, width, time.Now())
		hasCursor = true
		editorStart = len(bottom)
		if a.editor.bottomRightWidth > 0 {
			modelRow = editorStart + len(editorLines) - 1
		}
		bottom = append(bottom, editorLines...)

		if a.popup != nil {
			a.popup.maxRows = max(1, min(popupMaxRows, height-len(bottom)-1))
			popupStart = len(bottom)
			popupLines := a.popup.Render(width)
			popupRows = len(popupLines)
			bottom = append(bottom, popupLines...)
		} else {
			bottom = append(bottom, a.footerLine(width))
		}
	}

	// A too-short window drops rows from the top of the bottom section — the
	// editor and footer at its tail must stay visible.
	if len(bottom) > height {
		drop := len(bottom) - height
		bottom = bottom[drop:]
		editorStart -= drop
		modelRow -= drop
		popupStart -= drop
	}

	chatRows := max(height-len(bottom), 0)
	a.lastChatRows = chatRows
	for i := range a.mouse.footer {
		a.mouse.footer[i].bounds.y = height - 1
	}
	if modelRow >= 0 {
		a.mouse.model = mouseRect{x: a.editor.bottomRightStart, y: chatRows + modelRow, width: a.editor.bottomRightWidth, height: 1}
	}
	if a.popup != nil {
		a.mouse.popup = a.popup
		a.mouse.popupStart = chatRows + popupStart
		top := chatRows + max(popupStart, popupTopClip)
		end := min(height, chatRows+popupStart+popupRows)
		a.mouse.popupBounds = mouseRect{y: top, width: width, height: max(0, end-top)}
	}

	view := a.chatViewLines(width)

	if a.showWelcome && len(view) == 0 {
		welcome := a.welcomeLines(width)
		pad := (chatRows - len(welcome)) / 2
		for range pad {
			view = append(view, "")
		}
		view = append(view, welcome...)
	}

	maxScroll := max(len(view)-chatRows, 0)
	a.lastMaxScroll = maxScroll

	if a.follow || a.chatScroll >= maxScroll {
		a.chatScroll = maxScroll
		a.follow = true
	}

	// Bottom-anchor short conversations so content hugs the composer.
	topPad := 0
	if !a.showWelcome && len(view) < chatRows {
		topPad = chatRows - len(view)
	}
	a.lastTopPad = topPad

	selStart, selEnd := a.orderedSelection()
	showSelection := a.selActive || a.selecting

	frame := make([]string, 0, height)

	for i := range chatRows {
		idx := a.chatScroll + i - topPad
		line := ""
		if idx >= 0 && idx < len(view) {
			line = view[idx]
		}

		if showSelection && idx >= selStart.Line && idx <= selEnd.Line {
			from, to := 0, termtext.Width(line)
			if idx == selStart.Line {
				from = selStart.Col
			}
			if idx == selEnd.Line && selEnd.Col+1 < to {
				to = selEnd.Col + 1
			}
			if to <= from {
				to = from + 1
			}
			line = termtext.Highlight(line, from, to, fg(theme.Default.Foreground)+ansi.Bg(theme.Default.Selection))
		}

		frame = append(frame, line)
	}

	frame = append(frame, bottom...)

	// Scroll indicator on the row above the composer when the newest content
	// is off-screen; full-width rows are truncated to keep it visible.
	if hidden := maxScroll - a.chatScroll; !listPopup && !a.follow && hidden > 0 {
		idx := chatRows + editorStart - 1
		if idx >= 0 && idx < len(frame) {
			indicator := dim(fmt.Sprintf("↓ %d more", hidden))
			keep := width - termtext.Width(indicator) - 1
			if keep > 0 {
				frame[idx] = termtext.Pad(termtext.Truncate(frame[idx], keep, "…"), keep) + " " + indicator
			}
		}
	}

	if panelWidth > 0 {
		padding := ansi.Reset + " " + panelLine(" ", 1)
		a.prepareDiffPanel(panelWidth)
		panel := a.diffPanel.render(panelWidth, height)
		for len(frame) < height {
			frame = append(frame, "")
		}
		for i := range height {
			frame[i] = termtext.Pad(termtext.Truncate(frame[i], width, "…"), width) + padding + panel[i]
		}
	}

	var cursorPtr *tui.Pos
	if hasCursor {
		cursor.Row += chatRows + editorStart
		if cursor.Row >= 0 && cursor.Row < height {
			cursorPtr = &cursor
		}
	}

	a.term.Render(frame, cursorPtr)
}
