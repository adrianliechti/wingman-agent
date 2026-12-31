package code

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/adrianliechti/go-cli/ansi"
	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

func (p *Popup) commandList() bool {
	return p.kind == popupCommands || p.kind == popupPalette
}

func commandLine(text string) string {
	return strings.Join(strings.Fields(termtext.Sanitize(text)), " ")
}

// Prefer a command name over an incidental match in its description. Ranking
// chooses the selection without rearranging the visible catalog.
func commandMatchRank(label, query string) int {
	if after, ok := strings.CutPrefix(label, "/"); ok {
		label, _, _ = strings.Cut(after, " ")
	}
	label = strings.ToLower(label)
	query = strings.ToLower(strings.TrimPrefix(query, "/"))
	if label == query {
		return 0
	}
	if strings.HasPrefix(label, query) {
		return 1
	}
	return 2
}

// Command rows keep their height and columns through filtering and navigation.
// The selected category lives in the footer, so crossing groups doesn't insert
// headings and move the chat or composer. Other pickers retain their own layout.
func (p *Popup) renderCommands(width int) []string {
	if width <= 0 {
		return nil
	}
	t := theme.Default
	inner := max(width-len(cellIndent)-3, 0)
	var lines []string
	appendLine := func(text string) {
		lines = append(lines, popupText(cellIndent+text, width)+ansi.Reset)
	}
	for _, line := range p.header {
		appendLine(line)
	}
	if p.title != "" {
		heading := "  " + dim(commandLine(p.title))
		if p.kind == popupPalette {
			query := dim("type to search")
			if p.list.Query != "" {
				query = colored(t.Foreground, commandLine(p.list.Query))
			}
			heading = "  " + breadcrumb(p.title) + "   " + query
		}
		p.closeRow = len(lines)
		lines = append(lines, closeHeader(" "+cellIndent+heading, width))
		if p.kind == popupPalette && p.maxRows >= popupMaxRows {
			lines = append(lines, "")
		}
	}

	visible := max(1, min(p.maxRows, len(p.list.Items)))

	// Measure the complete catalog, not the current matches or scroll window.
	labelWidth, valueWidth, shortcutWidth := 0, 0, 0
	for _, item := range p.list.Items {
		labelWidth = max(labelWidth, termtext.Width(commandLine(item.Label)))
		valueWidth = max(valueWidth, termtext.Width(commandLine(item.Value)))
		shortcutWidth = max(shortcutWidth, termtext.Width(commandLine(item.Shortcut)))
	}
	if inner < 70 {
		shortcutWidth = 0
	}
	shortcutSpace := 0
	if shortcutWidth > 0 {
		shortcutSpace = min(shortcutWidth, 14) + 2
	}
	valueSpace := 0
	if valueWidth > 0 {
		valueSpace = min(valueWidth, 30, inner/2) + 2
	}
	labelWidth = min(labelWidth, min(30, inner/3))
	detailWidth := inner - 4 - labelWidth - valueSpace - 2 - shortcutSpace
	if inner < 60 || detailWidth < 16 {
		detailWidth = 0
		if valueSpace == 0 {
			labelWidth = max(inner-4-shortcutSpace, 0)
		}
	}

	for row, index := range p.list.Visible(visible) {
		item := p.list.Items[index]
		current := index == p.list.Current()
		color := t.Foreground
		if item.Disabled {
			color = t.BrBlack
		}
		line := "  "
		if current {
			line = fg(t.Cyan) + "› "
		}
		check := "  "
		if item.Checked {
			check = colored(t.Cyan, "✓ ")
		}
		line += fg(t.BrBlack) + check + fg(color) + termtext.Pad(termtext.Truncate(commandLine(item.Label), labelWidth, "…"), labelWidth)
		if valueSpace > 0 {
			line += "  " + fg(t.Cyan) + termtext.Pad(termtext.Truncate(commandLine(item.Value), valueSpace-2, "…"), valueSpace-2)
		}
		if detailWidth > 0 {
			line += "  " + fg(t.BrBlack) + termtext.Pad(termtext.Truncate(commandLine(item.Detail), detailWidth, "…"), detailWidth)
		}
		if shortcutSpace > 0 {
			shortcut := termtext.Truncate(commandLine(item.Shortcut), shortcutSpace-2, "…")
			line += "  " + fg(t.BrBlack) + strings.Repeat(" ", max(shortcutSpace-2-termtext.Width(shortcut), 0)) + shortcut
		}
		p.mouseRows[len(lines)] = p.list.Scroll.Offset + row
		lines = append(lines, popupRow(cellIndent+line, width, current, scrollMarker(row, p.list.Scroll)))
	}
	for row := p.list.Len(); row < visible; row++ {
		text := ""
		if row == 0 {
			text = cellIndent + dim("    No matching commands")
		}
		lines = append(lines, popupRow(text, width, false, " "))
	}

	metadata := ""
	if item, ok := p.Current(); ok {
		metadata = item.Group
		if detailWidth == 0 {
			metadata = item.Detail
		}
		if item.Disabled && item.DisabledReason != "" {
			metadata = item.DisabledReason
		}
	}
	position := "0 matches"
	if p.list.Len() > 0 {
		position = fmt.Sprintf("%d/%d", p.list.Row()+1, p.list.Len())
	}
	if p.kind == popupPalette {
		if len(p.list.Items) <= visible {
			position = ""
		}
		return append(lines, borderLine(commandLine(metadata), position, width))
	}
	footerWidth := width - len(cellIndent) - 2
	if p.title == "" {
		footerWidth -= closeButtonWidth
	}
	leftWidth := max(footerWidth-termtext.Width(position)-2, 0)
	left := ""
	if leftWidth > 0 {
		left = termtext.Pad(termtext.Truncate("    "+commandLine(metadata), leftWidth, "…"), leftWidth) + "  "
	}
	if p.title == "" {
		p.closeRow = len(lines)
		lines = append(lines, closeHeader(" "+cellIndent+dim(left+position), width))
	} else {
		appendLine(dim(left + position))
	}
	return lines
}

const breadcrumbSeparator = " › "

// breadcrumb sets the current level of a title apart from those above it.
func breadcrumb(title string) string {
	above, current := "", commandLine(title)
	if i := strings.LastIndex(current, breadcrumbSeparator); i >= 0 {
		i += len(breadcrumbSeparator)
		above, current = dim(current[:i]), current[i:]
	}
	return above + bold(current)
}

// levelsAbove returns how many levels a click on the breadcrumb goes back.
func (p *Popup) levelsAbove(x int) int {
	levels := strings.Split(commandLine(p.title), breadcrumbSeparator)
	end := len(" "+cellIndent) + 2
	for i, level := range levels {
		if x < end {
			break
		}
		end += termtext.Width(level)
		if x < end {
			return len(levels) - 1 - i
		}
		end += termtext.Width(breadcrumbSeparator)
	}
	return 0
}

// borderLine ends a picker like the composer, with what is worth knowing
// about the current item on the right.
func borderLine(detail, position string, width int) string {
	if detail != "" && position != "" {
		position = " · " + position
	}
	text := termtext.Truncate(detail, max(width-4-termtext.Width(position), 0), "…") + position
	if text != "" {
		text = " " + text
	}
	text = termtext.Truncate(text, width, "")
	return colored(theme.Default.Border, strings.Repeat("─", max(width-termtext.Width(text), 0))) + dim(text)
}

// hintLine shows the keys of a picker, or the message of the moment.
func (a *App) hintLine(p *Popup, width int) string {
	if a.toast != nil {
		return termtext.Truncate(colored(a.toast.color, a.toast.message), width, "…")
	}
	hints := []string{"↑↓", "select"}
	if p.onStep != nil {
		hints = append(hints, "←→", "change")
	}
	hints = append(hints, "enter", cmp.Or(p.action, "open"), "esc")
	if p.onCancel != nil {
		hints = append(hints, "back")
	} else {
		hints = append(hints, "close")
	}
	var line strings.Builder
	for i := 0; i < len(hints); i += 2 {
		if i > 0 {
			line.WriteString("  ")
		}
		line.WriteString(dim(hints[i]) + " " + colored(theme.Default.Foreground, hints[i+1]))
	}
	return termtext.Truncate(line.String(), width, "…")
}
