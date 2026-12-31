package code

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// setting is something the user can choose for the session.
type setting struct {
	id      string
	label   string
	current string // the ID of a choice
	choices []settingChoice
	idle    bool // only changes between turns
	set     func(ctx context.Context, sessionID, choice string) error
}

type settingChoice struct {
	id, label, detail string
}

func (s setting) currentIndex() int {
	return slices.IndexFunc(s.choices, func(c settingChoice) bool { return c.id == s.current })
}

func (a *App) settings() []setting {
	var settings []setting
	add := func(s setting) {
		if len(s.choices) > 0 {
			settings = append(settings, s)
		}
	}

	model := setting{id: "model", label: "Model", idle: true, set: a.agent.SetModel}
	models, current := a.agent.Models(a.sessionID)
	model.current = current
	for _, m := range models {
		model.choices = append(model.choices, settingChoice{m.ID, cmp.Or(m.Name, m.ID), m.Description})
	}
	add(model)

	effort := setting{id: "effort", label: "Effort", idle: true, set: a.agent.SetEffort}
	current, efforts := a.agent.Effort(a.sessionID)
	for _, id := range efforts {
		effort.choices = append(effort.choices, settingChoice{id: id, label: id})
	}
	for _, id := range []string{current, "default", "auto"} {
		if effort.current == "" && slices.Contains(efforts, id) {
			effort.current = id
		}
	}
	if effort.current == "" && len(efforts) > 0 {
		effort.current = efforts[0]
	}
	add(effort)

	mode := setting{id: "mode", label: "Mode", set: a.agent.SetMode}
	modes, current := a.agent.Modes(a.sessionID)
	mode.current = current
	for _, m := range modes {
		mode.choices = append(mode.choices, settingChoice{m.ID, m.Name, m.Description})
	}
	add(mode)

	if policy, ok := a.agent.(code.UnattendedAgent); ok {
		unattended := setting{
			id: "unattended", label: "Unattended", current: "off",
			choices: []settingChoice{
				{"off", "Off", "Review actions and answer questions"},
				{"on", "On", "Run every action without review and skip questions"},
			},
			set: func(ctx context.Context, sessionID, choice string) error {
				return policy.SetUnattended(ctx, sessionID, choice == "on")
			},
		}
		if policy.Unattended(a.sessionID) {
			unattended.current = "on"
		}
		add(unattended)
	}
	return settings
}

// pickerPath is where a picker was opened from: the breadcrumb and the way
// back.
type pickerPath struct {
	title string
	back  func()
}

func (p pickerPath) join(title string) string {
	if p.title == "" {
		return title
	}
	return p.title + breadcrumbSeparator + title
}

// showSettings lists the settings, with the cursor on one of them.
func (a *App) showSettings(from pickerPath, id string) {
	settings := a.settings()
	items := make([]PopupItem, len(settings))
	for i, s := range settings {
		items[i] = PopupItem{ID: s.id, Label: s.label, Value: s.current}
		if current := s.currentIndex(); current >= 0 {
			items[i].Value, items[i].Detail = s.choices[current].label, s.choices[current].detail
		}
		if s.idle && a.isStreaming() {
			items[i].Disabled, items[i].DisabledReason = true, "available when the current turn finishes"
		}
	}
	pages := a.settingsPages()
	for _, page := range pages {
		items = append(items, PopupItem{
			ID: page.id, Label: page.label, Value: page.value, Detail: page.detail,
			Disabled: page.idle && a.isStreaming(), DisabledReason: "available when the current turn finishes",
		})
	}
	title := from.join("settings")
	popup := newPopup(popupPalette, title, items, func(ids []string) {
		back := func() { a.showSettings(from, ids[0]) }
		for _, page := range pages {
			if page.id == ids[0] {
				page.show(pickerPath{title, back})
				return
			}
		}
		a.showChoices(pickerPath{title, back}, ids[0], back)
	})
	popup.action = "choices"
	popup.onCancel = from.back
	popup.refresh = func() { a.showSettings(from, "") }
	popup.onStep = func(id string, step int) {
		s, ok := a.setting(id)
		if !ok {
			return
		}
		n := len(s.choices)
		if next := s.choices[(max(s.currentIndex(), 0)+step+n)%n]; next.id != s.current {
			a.choose(s, next.id, func() {
				if a.popup == popup {
					a.refreshPicker()
				}
			})
		}
	}
	popup.SelectID(id)
	a.popup = popup
	a.invalidate()
}

// showModelPicker lists the models and then the efforts, which depend on the
// model.
func (a *App) showModelPicker(from pickerPath) {
	back := func() { a.showModelPicker(from) }
	a.showChoices(from, "model", func() {
		a.showChoices(pickerPath{from.join("model"), back}, "effort", nil)
	})
}

// showChoices lists what a setting can be and calls done after a change.
func (a *App) showChoices(from pickerPath, id string, done func()) {
	s, ok := a.setting(id)
	if !ok {
		return
	}
	items := make([]PopupItem, len(s.choices))
	for i, choice := range s.choices {
		items[i] = PopupItem{ID: choice.id, Label: choice.label, Detail: choice.detail, Checked: choice.id == s.current}
	}
	var popup *Popup
	popup = newPopup(popupPalette, from.join(strings.ToLower(s.label)), items, func(ids []string) {
		a.choose(s, ids[0], func() {
			if a.popup != popup {
				return
			}
			a.popup = nil
			if done != nil {
				done()
			}
		})
	})
	popup.action = "apply"
	popup.stay = true
	popup.onCancel = from.back
	popup.SelectID(s.current)
	a.popup = popup
	a.invalidate()
}

func (a *App) setting(id string) (setting, bool) {
	settings := a.settings()
	i := slices.IndexFunc(settings, func(s setting) bool { return s.id == id })
	if i < 0 {
		return setting{}, false
	}
	return settings[i], true
}

func (a *App) choose(s setting, choice string, done func()) {
	if s.idle && a.isStreaming() {
		a.showToast(s.label+" can change when the current turn finishes", theme.Default.Yellow)
		return
	}
	a.runSessionOperation("Could not change "+strings.ToLower(s.label), func(ctx context.Context, sessionID string) error {
		return s.set(ctx, sessionID, choice)
	}, done)
}
