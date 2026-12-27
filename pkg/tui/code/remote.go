package code

import (
	"cmp"
	"context"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/tui/markdown"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// remoteAgent works on another computer. Its workspace here is empty, and its
// turns go on without this side.
type remoteAgent interface {
	Location() (computer, folder string)
	Busy(sessionID string) bool
	Show(sessionID string)
	Detach()
}

func (a *App) remote() (remoteAgent, bool) {
	agent, ok := a.agent.(remoteAgent)
	return agent, ok
}

// location names the folder the agent works in, for people.
func (a *App) location() string {
	if agent, ok := a.remote(); ok {
		computer, folder := agent.Location()
		return markdown.Sanitize(computer + ":" + folder)
	}
	return a.agent.Workspace().RootPath
}

// projectName is the same in short.
func (a *App) projectName() string {
	if agent, ok := a.remote(); ok {
		computer, folder := agent.Location()
		return markdown.Sanitize(path.Base(folder) + " @ " + computer)
	}
	return filepath.Base(filepath.Clean(a.agent.Workspace().RootPath))
}

// followTurn shows a turn that another device started as running.
func (a *App) followTurn() {
	agent, ok := a.remote()
	if !ok {
		return
	}
	busy := agent.Busy(a.sessionID)
	if busy && a.getPhase() == PhaseIdle {
		a.following = true
		a.setPhase(PhaseThinking)
	} else if !busy && a.following {
		a.following = false
		if len(a.turns.Snapshot(a.sessionID).Inputs) == 0 {
			a.setPhase(PhaseIdle)
		}
	}
}

// pasteImages attaches dropped images. Other files of this computer mean
// nothing to an agent on another one.
func (a *App) pasteImages(paths []string) bool {
	var images []harness.Content
	for _, file := range paths {
		data := readAttachedImageFile(file, "")
		if data == "" {
			return false
		}
		images = append(images, harness.Content{File: &harness.File{Name: filepath.Base(file), Data: data}})
	}
	a.pendingContent = append(a.pendingContent, images...)
	return len(images) > 0
}

// AgentChoice is an agent the user can switch to.
type AgentChoice struct {
	ID       string
	Name     string
	Computer string // empty for this one
}

// AgentSource finds other agents. Open starts one, which the caller of Run
// shows next.
type AgentSource struct {
	List func(context.Context) ([]AgentChoice, error)
	Open func(context.Context, AgentChoice) error
}

func (a *App) WithAgents(source AgentSource) { a.agents = &source }

func (a *App) showAgentPicker(back bool) {
	epoch := a.sessionEpoch
	a.showToast("Looking for agents…", theme.Default.BrBlack)
	go func() {
		choices, err := a.agents.List(a.ctx)
		a.post(func() {
			if a.popup != nil || a.sessionEpoch != epoch {
				return
			}
			a.toast = nil
			if err != nil {
				a.showToast(err.Error(), theme.Default.Yellow)
			}
			items := make([]PopupItem, 0, len(choices))
			for _, choice := range choices {
				items = append(items, PopupItem{
					ID: choice.ID, Label: choice.Name, Detail: cmp.Or(choice.Computer, "this computer"),
					Keywords: choice.ID, Checked: strings.EqualFold(choice.ID, a.agent.Name()),
				})
			}
			kind, title := popupList, "harness"
			if back {
				kind, title = popupPalette, "commands › harness"
			}
			popup := newPopup(kind, title, items, func(ids []string) {
				choice := choices[slices.IndexFunc(choices, func(choice AgentChoice) bool { return choice.ID == ids[0] })]
				a.runSessionOperation("Could not start "+choice.Name, func(ctx context.Context, _ string) error { return a.agents.Open(ctx, choice) }, a.stop)
			})
			if back {
				popup.onCancel = a.showCommandCenter
			}
			popup.SelectID(a.agent.Name())
			a.popup = popup
			a.invalidate()
		})
	}()
}

// shellQuote makes a name that another computer chose safe to paste.
func shellQuote(name string) string {
	switch {
	case strings.ContainsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-._@ ", r)
	}):
		return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'"
	case strings.Contains(name, " "):
		return `"` + name + `"`
	}
	return name
}
