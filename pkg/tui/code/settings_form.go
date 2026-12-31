package code

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

const settingsTimeout = 45 * time.Second

var errCancelled = errors.New("cancelled")

// settingsPage is part of the settings that is more than a choice.
type settingsPage struct {
	id, label, detail string
	value             string
	show              func(from pickerPath)
	idle              bool // only between turns
}

func (a *App) settingsPages() []settingsPage {
	var pages []settingsPage
	if _, remote := a.remote(); !remote && a.agent.Name() == code.BuiltinAgentName && a.agent.Workspace() != nil {
		pages = append(pages,
			settingsPage{id: "provider", label: "Provider", value: providerInUse(), detail: "Choose where the models come from", show: a.showProviderSettings, idle: true},
			settingsPage{id: "mcp", label: "MCP", detail: "Add, sign in to, turn off and remove servers", show: func(from pickerPath) { a.showMCPSettings(from, "") }},
			settingsPage{id: "plugins", label: "Plugins", detail: "Install and remove plugins", show: func(from pickerPath) { a.showPluginSettings(from, "") }, idle: true},
		)
	}
	if a.devices != nil && !feature.Disabled(feature.Relay) {
		pages = append(pages, settingsPage{id: "devices", label: "Devices", detail: "Use Wingman on your other devices", show: a.showDeviceSettings})
	}
	return pages
}

// runSettingsCommand opens a page directly.
func (a *App) runSettingsCommand(name string) {
	if name == "" {
		a.showSettings(pickerPath{}, "")
		return
	}
	var names []string
	for _, page := range a.settingsPages() {
		if strings.EqualFold(page.id, name) {
			if page.idle && a.isStreaming() {
				a.showToast(page.label+" can change when the current turn finishes", theme.Default.Yellow)
				return
			}
			page.show(pickerPath{"settings", func() { a.showSettings(pickerPath{}, page.id) }})
			return
		}
		names = append(names, page.id)
	}
	message := "No such settings here"
	if len(names) > 0 {
		message += "; use " + strings.Join(names, ", ")
	}
	a.showToast(message, theme.Default.Yellow)
}

// settingsMenu is a page of actions.
type settingsMenu struct {
	items []PopupItem
	runs  map[string]func()
}

func (m *settingsMenu) add(item PopupItem, run func()) {
	if m.runs == nil {
		m.runs = map[string]func(){}
	}
	m.items = append(m.items, item)
	m.runs[item.ID] = run
}

func (a *App) showSettingsMenu(title string, menu settingsMenu, back func()) *Popup {
	popup := newPopup(popupPalette, title, menu.items, func(ids []string) { menu.runs[ids[0]]() })
	popup.onCancel = back
	a.popup = popup
	a.invalidate()
	return popup
}

// settingsForm asks one question after the other. After the first one that
// the user cancels, the others are not asked and err is set.
type settingsForm struct {
	app     *App
	ctx     context.Context
	err     error
	warning string // goes into the chat
	release func()
}

func (f *settingsForm) line(question lineQuestion, check func(string) error) string {
	question.quiet = true
	question.placeholder += " · esc to cancel"
	prompt := question.prompt
	for f.err == nil {
		text, err := f.app.askLocked(f.ctx, question)
		if err == nil && text == "" {
			err = errCancelled
		}
		if f.err = err; err != nil {
			break
		}
		if check == nil {
			return text
		}
		problem := check(text)
		if problem == nil {
			return text
		}
		question.prompt = prompt + "\n\n" + problem.Error()
		if !question.secret {
			question.text = text
		}
	}
	return ""
}

func (f *settingsForm) choose(prompt string, items ...PopupItem) string {
	if f.err != nil {
		return ""
	}
	ids, err := f.app.askOptionsLocked(f.ctx, "", prompt, items, false, nil)
	if err == nil && len(ids) == 0 {
		err = errCancelled
	}
	if f.err = err; err != nil {
		return ""
	}
	return ids[0]
}

func (f *settingsForm) confirm(prompt, yes string) {
	if f.choose(prompt, PopupItem{ID: "no", Label: "Cancel"}, PopupItem{ID: "yes", Label: yes}) == "no" {
		f.err = errCancelled
	}
}

// busy ends the questions, so that others can ask while the work goes on.
func (f *settingsForm) busy(message string) (context.Context, context.CancelFunc) {
	f.release()
	return f.pause(message)
}

// pause works on something before the next question.
func (f *settingsForm) pause(message string) (context.Context, context.CancelFunc) {
	f.app.post(func() { f.app.showToast(message, theme.Default.BrBlack) })
	return context.WithTimeout(f.ctx, settingsTimeout)
}

// untilQuit lasts as long as the UI, which can end before the app's context.
func (a *App) untilQuit() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(a.ctx)
	go func() {
		select {
		case <-a.quit:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// runSettingsForm works beside the input loop and then runs done in it, unless
// the user went on to something else.
func (a *App) runSettingsForm(work func(f *settingsForm) (string, error), done func()) {
	epoch := a.sessionEpoch
	go func() {
		ctx, cancel := a.untilQuit()
		defer cancel()
		if a.acquirePrompt(ctx) != nil {
			return
		}
		f := &settingsForm{app: a, ctx: ctx, release: sync.OnceFunc(a.releasePrompt)}
		message, err := work(f)
		err = cmp.Or(f.err, err)
		f.release()
		a.post(func() {
			switch {
			case errors.Is(err, errCancelled), errors.Is(err, context.Canceled):
			case err != nil:
				a.appendChat(cellError("Settings", err.Error(), a.width()))
			case message != "":
				a.showToast(message, theme.Default.Green)
			}
			if f.warning != "" {
				a.appendChat(cellNotice(f.warning, theme.Default.Yellow, a.width()))
			}
			if a.sessionEpoch == epoch && a.popup == nil && a.overlay == nil && !a.askActive {
				done()
			}
			a.invalidate()
		})
	}()
}

// restartAgent starts the agent afresh, which reads its provider and its
// plugins only once.
func (a *App) restartAgent() {
	if a.agents == nil || a.agents.Restart == nil || a.isStreaming() {
		a.showToast("Start Wingman again to apply this", theme.Default.Yellow)
		return
	}
	a.agents.Restart(a.sessionID)
	a.stop()
}

func checkWebAddress(text string) error {
	u, err := url.Parse(text)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("Enter an address that starts with http:// or https://")
	}
	return nil
}
