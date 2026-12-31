package code

import (
	"cmp"
	"slices"
	"strings"
)

const commandCenterTitle = "commands"

func builtinGroup(name string) string {
	switch name {
	case "/diff", "/context", "/mcp", "/skills", "/plugins":
		return "Workspace"
	case "/resume", "/fork", "/chat", "/recap", "/btw", "/clear", "/copy", "/export", "/queue", "/discard", "/voice":
		return "Session"
	case "/model", "/settings", "/harness", "/agent", "/plan", "/unattended", "/agents":
		return "Agent"
	default:
		return "Application"
	}
}

func builtinShortcut(name string) string {
	switch name {
	case "/queue":
		return "ctrl+q"
	case "/agent", "/plan":
		return "tab"
	case "/unattended":
		return "shift+tab"
	case "/clear":
		return "ctrl+l"
	case "/quit":
		return "ctrl+c ×2"
	default:
		return ""
	}
}

func (a *App) showCommandCenter() {
	runs := map[string]func(){}
	var items []PopupItem
	busy := a.isStreaming()
	_, currentMode := a.agent.Modes(a.sessionID)

	add := func(item PopupItem, run func()) {
		items = append(items, item)
		runs[item.ID] = run
	}

	add(PopupItem{
		ID: "action:transcript", Label: "Open transcript", Detail: "Search and inspect the complete session",
		Group: "Workspace", Keywords: "history tools reasoning activity", Shortcut: "ctrl+o",
	}, a.showTranscript)
	add(PopupItem{
		ID: "action:attachments", Label: "Manage context", Detail: "Attach or remove images and workspace files",
		Group: "Workspace", Keywords: "files images context attach", Shortcut: "@", Disabled: busy,
		DisabledReason: "available when the current turn finishes",
	}, a.showFilePicker)

	if busy {
		add(PopupItem{
			ID: "action:interrupt", Label: "Interrupt current turn", Detail: "Stop active model and tool work",
			Group: "Agent", Keywords: "cancel stop escape",
		}, a.cancelStream)
	}

	for _, cmd := range a.builtinCommands() {
		if cmd.Name == "/help" {
			continue
		}
		command := cmd
		item := PopupItem{
			ID: "builtin:" + command.Name, Label: command.Name, Detail: command.Desc,
			Group: builtinGroup(command.Name), Keywords: strings.TrimPrefix(command.Name, "/"),
			Shortcut: builtinShortcut(command.Name), Disabled: busy && !command.Busy,
			DisabledReason: "available when the current turn finishes",
		}
		switch command.Name {
		case "/agent", "/plan":
			item.Checked = strings.TrimPrefix(command.Name, "/") == currentMode
		case "/unattended":
			item.Checked = a.unattended()
		}

		run := func() { command.Run(a) }
		switch command.Name {
		case "/resume":
			run = func() { a.showSessionPicker(true) }
		case "/harness":
			run = func() { a.showAgentPicker(true) }
		case "/model":
			run = func() { a.showModelPicker(pickerPath{commandCenterTitle, a.showCommandCenter}) }
		case "/settings":
			run = func() { a.showSettings(pickerPath{commandCenterTitle, a.showCommandCenter}, "") }
		}
		add(item, run)
	}

	for _, cmd := range a.skillCommands() {
		command := cmd
		add(PopupItem{
			ID: "skill:" + command.Name, Label: command.Label(), Detail: command.Desc,
			Group: "Skills", Keywords: "workflow skill", Disabled: busy,
			DisabledReason: "available when the current turn finishes",
		}, func() { a.insertPaletteCommand(command.Name) })
	}
	for _, cmd := range a.agentCommands() {
		command := cmd
		add(PopupItem{
			ID: "agent-command:" + command.Name, Label: command.Name, Detail: command.Desc,
			Group: "Agent commands", Keywords: "provider command", Disabled: busy,
			DisabledReason: "available when the current turn finishes",
		}, func() { a.insertPaletteCommand(command.Name) })
	}

	groupOrder := map[string]int{
		"Workspace": 0, "Session": 1, "Agent": 2, "Skills": 3,
		"Agent commands": 4, "Application": 5,
	}
	slices.SortStableFunc(items, func(left, right PopupItem) int {
		return cmp.Compare(groupOrder[left.Group], groupOrder[right.Group])
	})

	popup := newPopup(popupPalette, commandCenterTitle, items, func(ids []string) {
		if run := runs[ids[0]]; run != nil {
			run()
		}
	})
	popup.action = "run"
	popup.refresh = a.showCommandCenter
	a.popup = popup
	a.invalidate()
}

// refreshPicker rebuilds an open picker, for example when the busy state
// flips, preserving the query and, when still listed, the selection.
func (a *App) refreshPicker() {
	previous := a.popup
	if previous == nil || previous.refresh == nil {
		return
	}

	previous.refresh()
	a.popup.maxRows = previous.maxRows
	a.popup.SetQuery(previous.list.Query)
	if item, ok := previous.Current(); ok {
		a.popup.SelectID(item.ID)
		a.popup.list.Scroll.Offset = max(a.popup.list.Row()-(previous.list.Row()-previous.list.Scroll.Offset), 0)
	}
}

func (a *App) insertPaletteCommand(command string) {
	a.editor.Insert(command + " ")
	a.syncCommandPopup()
	a.invalidate()
}
