package main

import (
	"net/http"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/terminal/pane"
	"github.com/adrianliechti/terminal/pane/native"
	"github.com/adrianliechti/wingman-agent/server"
)

// terminalViews shows terminals on native surfaces of this process's windows.
// What runs in them belongs to the shared host, or to another computer.
func (a *App) terminalViews() http.Handler {
	return server.TerminalViews(server.TerminalWindow{
		Surface: func(window string) (pane.Surface, error) {
			return native.New(a.rendererOf(window))
		},
		Copy: func(text string) error {
			return shell.WriteClipboard(shell.ClipboardItem{"text/plain": []byte(text)})
		},
		Paste: func() (string, error) {
			item, err := shell.ReadClipboard()
			return string(item["text/plain"]), err
		},
	})
}
