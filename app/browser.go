package main

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/wingman-agent/server"
	"github.com/coder/websocket"
)

// The window owns Scout and its native resources. The shared host still
// owns the chat. Neither the host token nor agent calls reach the web view.
func (a *App) handleBrowser(w http.ResponseWriter, r *http.Request) {
	host := a.host.Load()
	if host == nil {
		http.Error(w, "No workspace open", http.StatusServiceUnavailable)
		return
	}
	ui, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ui.CloseNow()

	q := r.URL.Query()
	endpoint := "ws" + strings.TrimPrefix(host.info.URL, "http") + "/__wingman/api/v2/chats/" +
		url.PathEscape(r.PathValue("chat")) + "/browser?instance=" + url.QueryEscape(q.Get("instance"))
	conn, _, err := websocket.Dial(r.Context(), endpoint, &websocket.DialOptions{
		HTTPHeader: http.Header{hostTokenHeader: {host.info.Token}},
	})
	if err != nil {
		_ = ui.Close(websocket.StatusGoingAway, "Browser unavailable. Reload the workspace.")
		return
	}
	defer conn.CloseNow()

	var window server.BrowserWindow
	window.FilePicker = pickFiles
	window.Download = saveDownload
	window.ReadClipboard = func() (browser.ClipboardItem, error) {
		item, err := shell.ReadClipboard()
		return browser.ClipboardItem(item), err
	}
	window.WriteClipboard = func(item browser.ClipboardItem) error {
		return shell.WriteClipboard(shell.ClipboardItem(item))
	}
	if renderer := a.rendererOf(q.Get("window")); renderer != nil && q.Get("surface") == "1" {
		if surface, err := renderer.NewSurface(); err == nil {
			media := newMediaHost(renderer)
			defer media.close()
			window.Video, window.Audio = mediaPlayers()
			window.MediaHost = media
			window.SetMuted = media.setMuted
			window.Surface = &nativePage{surface: surface, video: media.video}
			defer window.Surface.Close()
		}
	}
	server.ServeBrowserWindow(r.Context(), ui, conn, window)
}
