package code

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/adrianliechti/go-cli/clipboard"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// copyTextToClipboard works in the background: the program that owns the
// clipboard may never answer.
func (a *App) copyTextToClipboard(text string) {
	id := a.copyID.Add(1)
	a.copies.Go(func() {
		a.copying.Lock()
		defer a.copying.Unlock()
		if a.copyID.Load() != id {
			return // a later copy would lose to this one
		}
		confirmed, err := a.writeClipboard(text)
		a.post(func() {
			switch {
			case err != nil:
				a.showToast(fmt.Sprintf("Clipboard copy failed: %v", err), theme.Default.Red)
			case confirmed:
				a.showToast("Copied to clipboard", theme.Default.BrBlack)
			default:
				a.showToast("Asked the terminal to copy", theme.Default.BrBlack)
			}
		})
	})
}

func (a *App) writeClipboard(text string) (confirmed bool, err error) {
	if a.clipboardWrite != nil {
		return a.clipboardWrite(text)
	}
	return clipboard.Write(text, a.term)
}

func (a *App) readClipboard() (clipboard.Content, error) {
	if a.clipboardRead != nil {
		return a.clipboardRead()
	}
	return clipboard.Read()
}

// pasteFromClipboard pastes what is on the clipboard of the system. Terminals
// can only paste text: with an image they send an empty paste, which sets
// quiet, as there may just as well be nothing.
func (a *App) pasteFromClipboard(quiet bool) {
	sessionID, popup, overlay, askResponse := a.sessionID, a.popup, a.overlay, a.askResponse
	go func() {
		content, err := a.readClipboard()
		var image string
		if len(content.Image) > 0 {
			var imageErr error
			if image, imageErr = clipboardImage(content.Image); content.Text == "" {
				err = errors.Join(err, imageErr)
			}
		}
		a.post(func() {
			// OS clipboard access can be slow. Never deliver it to a session or
			// prompt the user opened after pressing paste.
			if a.sessionID != sessionID || a.popup != popup || a.overlay != overlay || a.askResponse != askResponse {
				return
			}
			if quiet && (err != nil || image == "" && len(content.Files) == 0) {
				return
			}
			a.applyClipboard(content, image, err)
		})
	}()
}

func (a *App) applyClipboard(content clipboard.Content, image string, err error) {
	if errors.Is(err, clipboard.ErrRemote) {
		a.showToast("This clipboard is on another machine; paste with your terminal instead", theme.Default.Yellow)
		return
	}
	if err != nil {
		a.showToast(fmt.Sprintf("Clipboard paste failed: %v", err), theme.Default.Red)
		return
	}
	text := content.Text
	if len(content.Files) > 0 {
		text = strings.Join(content.Files, "\n")
	}
	if text == "" && image == "" {
		a.showToast("Clipboard is empty", theme.Default.Yellow)
		return
	}

	if image != "" && a.acceptsClipboardAttachments() {
		a.editor.InsertImage(&harness.File{Data: image})
	}
	if text != "" {
		a.handlePaste(text)
	}
	a.invalidate()
}

func (a *App) acceptsClipboardAttachments() bool {
	if a.overlay != nil || a.askActive {
		return false
	}
	return a.popup == nil || a.popup.kind == popupCommands
}

// clipboardImage returns a data URL, with large screenshots made smaller.
func clipboardImage(data []byte) (string, error) {
	result, err := tool.ReadImage(context.Background(), bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if urls := result.Content.ImageURLs(); len(urls) > 0 {
		return urls[0], nil
	}
	return "", errors.New("image cannot be read")
}
