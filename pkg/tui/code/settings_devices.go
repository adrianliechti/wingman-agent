package code

import (
	"context"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// DeviceSource manages the user's devices, which share a relay and a password.
type DeviceSource struct {
	Name        func() string // suggested for this device
	NewPassword func() string
	// List returns what it knows along with an error.
	List func(context.Context) (DeviceGroup, error)
	Join func(ctx context.Context, relay, password, name string, client bool) error
	// Remove needs no password for this device. The warning is about others
	// that did not hear of it.
	Remove func(ctx context.Context, id, password string) (warning string, err error)
}

type DeviceGroup struct {
	Joined  bool
	Relay   string
	Client  bool // the others cannot use this one
	Devices []DeviceChoice
}

type DeviceChoice struct {
	ID, Name     string
	Kind         string // computer, client, worker or key
	This, Online bool
	Agents       []string
}

func (a *App) WithDevices(source DeviceSource) { a.devices = &source }

func (a *App) showDeviceSettings(from pickerPath) {
	epoch := a.sessionEpoch
	a.showToast("Looking for devices…", theme.Default.BrBlack)
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, settingsTimeout)
		defer cancel()
		group, err := a.devices.List(ctx)
		a.post(func() {
			if a.popup != nil || a.overlay != nil || a.askActive || a.sessionEpoch != epoch {
				return
			}
			a.toast = nil
			a.showDevices(from, group, err)
		})
	}()
}

func (a *App) showDevices(from pickerPath, group DeviceGroup, problem error) {
	title := from.join("devices")
	var menu settingsMenu
	for _, device := range group.Devices {
		state := deviceState(device, group, problem)
		menu.add(PopupItem{ID: device.ID, Label: device.Name, Value: state, Detail: strings.Join(device.Agents, ", "), Group: group.Relay}, func() {
			a.showDevice(pickerPath{title, func() { a.showDevices(from, group, problem) }}, func() { a.showDeviceSettings(from) }, device)
		})
	}
	switch {
	case !group.Joined:
		menu.add(PopupItem{ID: "join", Label: "Join my devices", Detail: "with the relay and password that they have"}, func() { a.joinDevices(from, false) })
		menu.add(PopupItem{ID: "first", Label: "Start with this device", Detail: "makes the password for the others"}, func() { a.joinDevices(from, true) })
	case a.agents != nil && !a.isStreaming():
		menu.add(PopupItem{ID: "use", Label: "Switch to another agent", Detail: "here or on another device"}, func() { a.showAgentPicker(false) })
	}
	popup := a.showSettingsMenu(title, menu, from.back)
	if problem != nil {
		popup.header = cellNotice(problem.Error(), theme.Default.Yellow, a.width())
	}
}

func deviceState(device DeviceChoice, group DeviceGroup, problem error) string {
	switch {
	case device.This && group.Client:
		return "this one, only uses others"
	case device.This:
		return "this one"
	case device.Kind == "client":
		return "only uses others"
	case device.Kind == "key":
		return "key for containers"
	case problem != nil:
		return "unknown"
	case device.Online:
		return "online"
	}
	return "offline"
}

func (a *App) showDevice(from pickerPath, reload func(), device DeviceChoice) {
	var menu settingsMenu
	item := PopupItem{ID: "remove", Label: "Remove", Detail: "needs the password of your devices"}
	switch {
	case device.This:
		item.Label, item.Detail = "Leave", "your other devices"
	case device.Kind == "worker":
		item.Disabled, item.DisabledReason = true, "remove its key to remove all of its containers"
	}
	menu.add(item, func() {
		a.runSettingsForm(func(f *settingsForm) (string, error) {
			password, message := "", "Removed "+device.Name
			if device.This {
				message = "Left your other devices"
				f.confirm("Leave your other devices? To join again you need the password.", "Leave")
			} else {
				f.confirm("Remove "+device.Name+"? It can then no longer use the others.", "Remove it")
				password = f.line(lineQuestion{prompt: "Password of your devices", placeholder: "password", secret: true}, nil)
			}
			if f.err != nil {
				return "", f.err
			}
			ctx, cancel := f.busy("Removing…")
			defer cancel()
			var err error
			f.warning, err = a.devices.Remove(ctx, device.ID, password)
			return message, err
		}, reload)
	})
	a.showSettingsMenu(from.join(device.Name), menu, from.back)
}

func (a *App) joinDevices(from pickerPath, first bool) {
	a.runSettingsForm(func(f *settingsForm) (string, error) {
		relay := f.line(lineQuestion{prompt: "Address of the relay", placeholder: "https://relay.example.com"}, checkWebAddress)
		var password string
		if first {
			password = a.devices.NewPassword()
			prompt := "The password for your devices is\n\n" + password + "\n\nSave it in your password manager. You need it on the others, and Wingman does not keep it."
			for f.choose(prompt, PopupItem{ID: "copy", Label: "Copy it"}, PopupItem{ID: "saved", Label: "I saved it"}) == "copy" {
				a.post(func() { a.copyTextToClipboard(password) })
			}
		} else {
			password = f.line(lineQuestion{prompt: "Password of your devices", placeholder: "password", secret: true}, nil)
		}
		name := f.line(lineQuestion{prompt: "Name that the others see for this device", placeholder: "name", text: a.devices.Name()}, nil)
		client := f.choose("May your other devices use this one? They can run commands and change files here.",
			PopupItem{ID: "yes", Label: "Yes", Detail: "while the desktop app or 'wingman host' runs"},
			PopupItem{ID: "no", Label: "No", Detail: "only use the others from here"}) == "no"
		if f.err != nil {
			return "", f.err
		}
		ctx, cancel := f.busy("Joining…")
		defer cancel()
		return "Joined as " + name, a.devices.Join(ctx, relay, password, name, client)
	}, func() { a.showDeviceSettings(from) })
}
