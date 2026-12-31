package code

import "github.com/adrianliechti/go-cli/tui"

// Mouse reports are one-based; rendered hit areas use zero-based cells.
type mouseRect struct {
	x, y, width, height int
}

func (r mouseRect) contains(x, y int) bool {
	return x >= r.x && x < r.x+r.width && y >= r.y && y < r.y+r.height
}

type mouseLayout struct {
	model       mouseRect
	popup       *Popup
	popupBounds mouseRect
	popupStart  int
	footer      []mouseAction
}

type mouseAction struct {
	bounds mouseRect
	key    tui.KeyEvent
}

func (a *App) handleMouseControls(ev tui.MouseEvent) bool {
	x, y := ev.X-1, ev.Y-1
	p := &a.diffPanel
	if p.resizing {
		switch ev.Kind {
		case tui.MouseDrag, tui.MouseRelease:
			w, _ := a.term.Size()
			if a.diffPanelWidth(w) > 0 {
				width := min(max(diffPanelMinWidth, p.resizeWidth+p.resizeX-x), w-diffPanelChatMinWidth-2)
				if width != a.diffPanelWidth(w) {
					p.width = width
					a.rebuildChat()
				}
			}
			if ev.Kind == tui.MouseRelease {
				p.resizing = false
			}
		}
		return true
	}

	if a.diffPanelShowing {
		w, h := a.term.Size()
		panelWidth := a.diffPanelWidth(w)
		if panelWidth > 0 && y >= 0 && y < h {
			if ev.Kind == tui.MousePress && y == 0 && x >= w-closeButtonWidth && x < w {
				a.clearSelection()
				a.toggleDiffPanel()
				return true
			}
			chatWidth := w - panelWidth - 2
			if ev.Kind == tui.MousePress && x >= chatWidth && x < chatWidth+2 {
				a.clearSelection()
				p.resizing, p.resizeX, p.resizeWidth = true, x, panelWidth
				a.invalidate()
				return true
			}
		}
	}

	if popup := a.popup; popup != nil && popup == a.mouse.popup && a.mouse.popupBounds.contains(x, y) {
		switch ev.Kind {
		case tui.MouseWheel:
			popup.list.HandleMouse(ev)
		case tui.MousePress:
			if y-a.mouse.popupStart == popup.closeRow && x >= a.mouse.popupBounds.width-closeButtonWidth {
				a.closePopup()
				a.invalidate()
				return true
			}
			if popup.kind == popupPalette && y-a.mouse.popupStart == popup.closeRow {
				for range popup.levelsAbove(x) {
					a.closePopup()
				}
				a.invalidate()
				return true
			}
			if x == a.mouse.popupBounds.width-1 {
				// The scrollbar gutter is not an item activation target.
				return true
			}
			if index, ok := popup.mouseRows[y-a.mouse.popupStart]; ok {
				popup.list.Move(index - popup.list.Row())
				if item, ok := popup.Current(); ok && !item.Disabled {
					if popup.multi {
						popup.toggleCurrent()
					} else {
						a.handlePopupKey(tui.KeyEvent{Key: tui.KeyEnter})
					}
				}
			}
		}
		a.invalidate()
		return true
	}
	if a.popup != nil && a.popup.standalone() {
		// Standalone pickers capture mouse input just as they capture keys.
		return true
	}
	if ev.Kind == tui.MousePress && a.popup == nil {
		for _, action := range a.mouse.footer {
			if action.bounds.contains(x, y) {
				a.clearSelection()
				// File attachment is available between turns, just like @.
				if action.key.Key != tui.KeyRune || action.key.Rune != '@' || !a.isStreaming() {
					a.handleKey(action.key)
				}
				a.invalidate()
				return true
			}
		}
	}
	if ev.Kind == tui.MousePress && a.mouse.model.contains(x, y) {
		a.clearSelection()
		a.showModelPicker(pickerPath{})
		a.invalidate()
		return true
	}
	return false
}
