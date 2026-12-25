package ansi

import (
	"strings"

	"github.com/adrianliechti/go-cli/termtext"
)

type segment struct {
	text  string
	width int
	state string
	link  string
}

// parse splits styled text into grapheme segments, tracking the accumulated
// SGR and hyperlink state active before each one. Other escapes are dropped.
type parser struct {
	state    string
	link     string
	segments []segment
}

func isReset(seq string) bool {
	return seq == "\x1b[m" || seq == "\x1b[0m"
}

func (p *parser) feed(text string) {
	for len(text) > 0 {
		if text[0] == 0x1b {
			seq, rest := readEscape(text)
			if strings.HasSuffix(seq, "m") && strings.HasPrefix(seq, "\x1b[") {
				if isReset(seq) {
					p.state = ""
				} else {
					p.state += seq
				}
			} else if link, ok := parseHyperlink(seq); ok {
				p.link = link
			}
			text = rest
			continue
		}

		n, cells := termtext.Next(text)
		p.segments = append(p.segments, segment{
			text:  text[:n],
			width: cells,
			state: p.state,
			link:  p.link,
		})
		text = text[n:]
	}
}

func readEscape(text string) (string, string) {
	if len(text) < 2 {
		return text, ""
	}

	switch text[1] {
	case '[':
		for i := 2; i < len(text); i++ {
			b := text[i]
			if b >= 0x40 && b <= 0x7e {
				return text[:i+1], text[i+1:]
			}
		}
		return text, ""
	case ']':
		for i := 2; i < len(text); i++ {
			if text[i] == 0x07 {
				return text[:i+1], text[i+1:]
			}
			if text[i] == 0x1b && i+1 < len(text) && text[i+1] == '\\' {
				return text[:i+2], text[i+2:]
			}
		}
		return text, ""
	default:
		return text[:2], text[2:]
	}
}

func Strip(text string) string { return termtext.Strip(text) }
func Width(text string) int    { return termtext.Width(text) }

// Wrap word-wraps styled text to width. Each returned line is self-contained:
// it restores the SGR state active at its start and ends reset-free (callers
// append Reset when writing lines).
func Wrap(text string, width int) []string {
	if width <= 0 {
		return []string{text}
	}

	var lines []string
	p := &parser{}
	for raw := range strings.SplitSeq(text, "\n") {
		p.segments = nil
		p.feed(raw)
		lines = append(lines, wrapSegments(p.segments, width)...)
	}

	return lines
}

func wrapSegments(segments []segment, width int) []string {
	if len(segments) == 0 {
		return []string{""}
	}

	var lines []string
	start := 0
	curWidth := 0
	lastBreak := -1

	emit := func(from, to int) {
		var sb strings.Builder
		if from < len(segments) {
			if segments[from].state != "" {
				sb.WriteString(segments[from].state)
			}
		}
		prevState := ""
		prevLink := ""
		if from < len(segments) {
			prevState = segments[from].state
		}
		for i := from; i < to; i++ {
			changeHyperlink(&sb, &prevLink, segments[i].link)
			if segments[i].state != prevState {
				if segments[i].state == "" {
					sb.WriteString(Reset)
				} else {
					sb.WriteString(Reset)
					sb.WriteString(segments[i].state)
				}
				prevState = segments[i].state
			}
			sb.WriteString(segments[i].text)
		}
		changeHyperlink(&sb, &prevLink, "")
		lines = append(lines, strings.TrimRight(sb.String(), " "))
	}

	for i := 0; i < len(segments); i++ {
		seg := segments[i]

		if seg.text == " " {
			lastBreak = i
		}

		if curWidth+seg.width > width && curWidth > 0 {
			if lastBreak >= start {
				emit(start, lastBreak)
				// Consume the whole space run at the break so a continuation
				// line neither starts with one nor wraps into a blank line.
				start = lastBreak + 1
				for start < len(segments) && segments[start].text == " " {
					start++
				}
			} else {
				emit(start, i)
				start = i
			}
			curWidth = 0
			for j := start; j <= i; j++ {
				curWidth += segments[j].width
			}
			lastBreak = -1
			if start > i {
				i = start - 1
			}
			continue
		}

		curWidth += seg.width
	}

	if start < len(segments) {
		emit(start, len(segments))
	}

	if len(lines) == 0 {
		lines = append(lines, "")
	}

	return lines
}

// Truncate cuts styled text to at most width columns, appending tail (plain)
// if anything was cut.
func Truncate(text string, width int, tail string) string {
	return termtext.Truncate(text, width, tail)
}

// Pad extends styled text with spaces to exactly width columns (truncating if
// longer).
func Pad(text string, width int) string {
	w := Width(text)
	if w > width {
		return Truncate(text, width, "…")
	}
	return text + strings.Repeat(" ", width-w)
}

// Highlight applies style (an SGR prefix, e.g. Reverse) to the display
// columns [from, to) of styled text, preserving the text's own styling.
func Highlight(text string, from, to int, style string) string {
	if to <= from {
		return text
	}

	p := &parser{}
	p.feed(text)

	var sb strings.Builder
	col := 0
	prevState := ""
	prevLink := ""
	inRegion := false

	setState := func(state string, region bool) {
		sb.WriteString(Reset)
		if state != "" {
			sb.WriteString(state)
		}
		if region {
			sb.WriteString(style)
		}
	}

	for _, seg := range p.segments {
		changeHyperlink(&sb, &prevLink, seg.link)
		region := col >= from && col < to

		if region != inRegion || seg.state != prevState {
			setState(seg.state, region)
			inRegion = region
			prevState = seg.state
		}

		sb.WriteString(seg.text)
		col += seg.width
	}
	changeHyperlink(&sb, &prevLink, "")

	// Extend the highlight over trailing padding when the selection reaches
	// past the end of the line.
	if col < to && from <= col {
		if !inRegion {
			setState(prevState, true)
			inRegion = true
		}
		pad := to - col
		if pad > 0 {
			sb.WriteString(strings.Repeat(" ", pad))
		}
	}

	if inRegion {
		sb.WriteString(Reset)
	}

	return sb.String()
}

// CutPlain returns the plain-text content of styled text between display
// columns [from, to).
func CutPlain(text string, from, to int) string {
	var sb strings.Builder
	col := 0

	// Read only as far as the requested columns. Parsing the whole string
	// first can allocate gigabytes when clipping a minified diff line.
	for len(text) > 0 && col < to {
		if text[0] == 0x1b {
			_, text = readEscape(text)
			continue
		}
		n, cells := termtext.Next(text)
		if col >= from {
			sb.WriteString(text[:n])
		}
		col += cells
		text = text[n:]
	}

	return sb.String()
}
