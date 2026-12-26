package code

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

func (a *App) showSessionPicker(back bool) {
	title := "resume session"
	if back {
		title = "commands › sessions"
	}
	a.pickSession(title, "No other sessions to resume", back, a.loadSessionInfo)
}

// showChatPicker adds a chat to the context of the next message.
func (a *App) showChatPicker() {
	a.pickSession("add chat as context", "No other chats to add", false, func(info code.SessionInfo) {
		chat := code.ChatRef{ID: info.ID, Title: sessionLabel(info)}
		if !slices.ContainsFunc(a.pendingChats, func(other code.ChatRef) bool { return other.ID == chat.ID }) {
			a.pendingChats = append(a.pendingChats, chat)
			a.saveCurrentDraft()
		}
		a.showToast("Added chat: "+chat.Title, theme.Default.Cyan)
	})
}

func chatContextID(chat code.ChatRef) string { return "chat:" + chat.ID }

// chatContext renders the attached chats as they are when the message is sent.
func (a *App) chatContext() ([]string, error) {
	if len(a.pendingChats) == 0 {
		return nil, nil
	}
	reader, ok := a.agent.(code.ChatReader)
	if !ok {
		return nil, fmt.Errorf("%s does not keep its chats here", a.agent.Name())
	}
	var texts []string
	for _, chat := range a.pendingChats {
		turns, err := reader.ChatTurns(a.ctx, chat.ID)
		if err != nil {
			return nil, err
		}
		texts = append(texts, code.AttachedChat(chat.Title, chat.ID, turns))
	}
	return texts, nil
}

func sessionLabel(info code.SessionInfo) string {
	if info.Title == "" {
		return "Untitled session"
	}
	return info.Title
}

// pickSession lets the user choose one of the other sessions, latest first.
func (a *App) pickSession(title, none string, back bool, choose func(code.SessionInfo)) {
	currentID := a.sessionID
	go func() {
		sessions, err := a.agent.ListSessions(a.ctx)
		a.post(func() {
			if a.popup != nil || a.sessionID != currentID {
				return
			}
			if err != nil {
				a.showToast("Could not list sessions: "+err.Error(), theme.Default.Red)
				if back {
					a.showCommandCenter()
				}
				return
			}

			sessions = slices.DeleteFunc(slices.Clone(sessions), func(session code.SessionInfo) bool { return session.ID == currentID })
			slices.SortFunc(sessions, func(a, b code.SessionInfo) int {
				return cmp.Compare(b.UpdatedAt.UnixNano(), a.UpdatedAt.UnixNano())
			})

			if len(sessions) == 0 {
				a.showToast(none, theme.Default.Yellow)
				if back {
					a.showCommandCenter()
				}
				return
			}

			items := make([]PopupItem, 0, len(sessions))
			byID := make(map[string]code.SessionInfo, len(sessions))
			for _, session := range sessions {
				items = append(items, PopupItem{
					ID: session.ID, Label: sessionLabel(session),
					Detail: session.UpdatedAt.Format("Jan 2 15:04") + " · " + shortSessionID(session.ID),
				})
				byID[session.ID] = session
			}

			kind := popupList
			if back {
				kind = popupPalette
			}
			popup := newPopup(kind, title, items, func(ids []string) {
				choose(byID[ids[0]])
			})
			if back {
				popup.onCancel = a.showCommandCenter
			}
			a.popup = popup
			a.invalidate()
		})
	}()
}

func shortSessionID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func (a *App) loadSessionInfo(info code.SessionInfo) {
	previousID := a.sessionID
	a.runSessionOperation("Failed to load session", func(ctx context.Context, _ string) error { return a.agent.LoadSession(ctx, info.ID) }, func() {
		a.switchToSession(previousID, info.ID, fmt.Sprintf("Resumed session from %s", info.UpdatedAt.Format("Jan 2 15:04")))
	})
}

func (a *App) switchToSession(previousID, id, banner string) {
	a.turns.CancelCurrent(previousID)
	a.activateSession(id)
	a.showWelcome = false
	a.chat = nil
	a.chatScroll = 0
	a.follow = true
	a.clearSelection()
	a.syncMessages()
	a.appendAnnotation(func(width int) []string { return cellNotice(banner, theme.Default.Green, width) })
	a.invalidate()
}
