package server

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/adrianliechti/terminal/pane"
	"github.com/adrianliechti/terminal/render"
	"github.com/adrianliechti/terminal/vt"
	"github.com/adrianliechti/wingman-agent/server/ahp"
)

// TerminalWindow has what a window of the desktop app adds to its terminals.
// Without it, they show on a canvas and use the clipboard of the browser.
type TerminalWindow struct {
	Surface func(window string) (pane.Surface, error)
	Copy    func(text string) error
	Paste   func() (string, error)
}

// TerminalViews shows terminals in pages. A view is a WebSocket with a
// terminal emulator behind it, next to the page: the page writes the output
// of an AHP terminal channel to it and dispatches the input that it gets. The
// view knows nothing of the host, and the host nothing of the view. The path
// with /pane.js at its end is the module that pages connect with.
func TerminalViews(window TerminalWindow) http.Handler {
	assets := http.FileServerFS(pane.Assets())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) == "pane.js" {
			w.Header().Set("Cache-Control", "no-cache")
			r = r.Clone(r.Context())
			r.URL.Path = "/pane.js"
			assets.ServeHTTP(w, r)
			return
		}
		if !ahp.OriginAllowed(r) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		view, err := pane.New(pane.Options{
			Config: terminalConfig("dark"), Named: terminalConfig, Remote: true,
			Cols: 80, Rows: 24,
			Surface: window.Surface, Copy: window.Copy, Paste: window.Paste,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer view.Close()
		view.ServeHTTP(w, r)
	})
}

// The page can change a live pane's presentation without restarting its
// process. Keep bare scheme names working for earlier windows.
func terminalConfig(name string) pane.Config {
	scheme, options, _ := strings.Cut(name, "?")
	values, _ := url.ParseQuery(options)
	cursor := vt.CursorBar
	switch values.Get("cursor") {
	case "block":
		cursor = vt.CursorBlock
	case "underline":
		cursor = vt.CursorUnderline
	}
	scrollback := 10_000
	switch values.Get("lines") {
	case "1000":
		scrollback = 1_000
	case "5000":
		scrollback = 5_000
	}
	theme := terminalDark
	if scheme == "light" {
		theme = terminalLight
	}
	return pane.Config{
		Font: render.FontOptions{
			Family: "Cascadia Mono", Size: 13, Weight: 400, BoldWeight: 700, LineHeight: 1.1, CellWidth: 1,
		},
		Theme: theme, Padding: 10, Cursor: cursor, Blink: values.Get("blink") != "0", Scrollbar: true,
		Scrollback: scrollback, CopyOnSelect: values.Get("copy") == "1", SnapOnInput: true, TrimBlock: true, Scroll: 1,
		WordDelimiters: " ()\"'`,;<>[]{}|│┃", RightClick: "menu", ClipboardWrite: true,
	}
}

func rgb(hex uint32) vt.RGB {
	return vt.RGB{R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex)}
}

var terminalDark = vt.Theme{
	Background: rgb(0x191919), Foreground: rgb(0xeeeeec),
	Cursor: rgb(0xeeeeec), CursorText: rgb(0x191919), Selection: rgb(0x3c3c3c),
	Palette: [16]vt.RGB{
		rgb(0x1c1c1c), rgb(0xf87171), rgb(0x34d399), rgb(0xfbbf24),
		rgb(0x60a5fa), rgb(0xa78bfa), rgb(0x22d3ee), rgb(0xd4d4d4),
		rgb(0x525252), rgb(0xfca5a5), rgb(0x6ee7b7), rgb(0xfcd34d),
		rgb(0x93c5fd), rgb(0xc4b5fd), rgb(0x67e8f9), rgb(0xfafafa),
	},
}

var terminalLight = vt.Theme{
	Background: rgb(0xffffff), Foreground: rgb(0x171717),
	Cursor: rgb(0x171717), CursorText: rgb(0xffffff), Selection: rgb(0xd9d9d9),
	Palette: [16]vt.RGB{
		rgb(0x171717), rgb(0xdc2626), rgb(0x059669), rgb(0xb45309),
		rgb(0x2563eb), rgb(0x7c3aed), rgb(0x0891b2), rgb(0x525252),
		rgb(0x737373), rgb(0xef4444), rgb(0x10b981), rgb(0xd97706),
		rgb(0x3b82f6), rgb(0x8b5cf6), rgb(0x06b6d4), rgb(0x171717),
	},
}
