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

// Wrap reopens styles and links on each row. Our renderers write the final
// SGR reset themselves, after any padding or other inline content.
func Wrap(text string, width int) []string {
	lines := termtext.Wrap(text, width)
	if width > 0 {
		for i, line := range lines {
			lines[i] = strings.TrimSuffix(line, Reset)
		}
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
