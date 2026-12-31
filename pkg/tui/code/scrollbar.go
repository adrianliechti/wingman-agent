package code

import (
	"github.com/adrianliechti/go-cli/ansi"
	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

const closeButtonWidth = 2

// Reserve the final cell for the button, even when the title is truncated.
func closeHeader(title string, width int) string {
	if width <= 0 {
		return ""
	}
	if width == 1 {
		return colored(theme.Default.Foreground, "×")
	}
	return termtext.Pad(termtext.Truncate(title, width-closeButtonWidth, "…"), width-closeButtonWidth) + " " + colored(theme.Default.Foreground, "×")
}

// scrollMarker draws one row of a scrollbar, or nothing if everything fits.
func scrollMarker(row int, scroll tui.Scroll) string {
	switch from, to := scroll.Thumb(); {
	case from == to:
		return " "
	case row >= from && row < to:
		return colored(theme.Default.Foreground, "┃")
	}
	return colored(theme.Default.Border, "│")
}

// Content never consumes the scrollbar's cell or carries its style into it.
func scrollbarLine(text string, width int, marker string) string {
	if width <= 0 {
		return ""
	}
	return termtext.Pad(termtext.Truncate(text, width-1, "…"), width-1) + ansi.Reset + marker
}
