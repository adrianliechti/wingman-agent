package code

import (
	"net/url"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/settings"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

type providerPreset struct {
	id, label, detail string
	url               string // the address, unless it is asked for
	ask               string // the address to start from
	keyOptional       bool
}

var providerPresets = []providerPreset{
	{id: "wingman", label: "Wingman", detail: "by its URL", ask: "http://localhost:4242", keyOptional: true},
	{id: "openai", label: "OpenAI", detail: "with an API key", url: "https://api.openai.com/v1"},
	{id: "openai-compatible", label: "OpenAI-compatible", detail: "by its URL", keyOptional: true},
}

// providerInUse names the host of the provider that an agent starts with, or
// nothing if none was chosen.
func providerInUse() string {
	if _, address, ok := harness.ProviderFromEnvironment(); ok {
		return addressHost(address)
	}
	if stored, err := settings.LoadProvider(); err != nil {
		return "unreadable"
	} else if stored != nil {
		return addressHost(stored.URL)
	}
	return ""
}

func addressHost(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return address
}

func (a *App) showProviderSettings(from pickerPath) {
	stored, err := settings.LoadProvider()
	var menu settingsMenu
	for _, preset := range providerPresets {
		item := PopupItem{ID: preset.id, Label: preset.label, Detail: preset.detail}
		if stored != nil && stored.Type == preset.id {
			item.Checked, item.Detail = true, addressHost(stored.URL)
		}
		menu.add(item, func() { a.askProvider(from, preset) })
	}
	if stored != nil || err != nil {
		menu.add(PopupItem{ID: "forget", Label: "Forget the provider", Detail: "and its key"}, func() { a.forgetProvider(from) })
	}
	popup := a.showSettingsMenu(from.join("provider"), menu, from.back)
	if stored != nil {
		popup.SelectID(stored.Type)
	}
	if err != nil {
		popup.header = cellNotice(err.Error(), theme.Default.Yellow, a.width())
	}
	if variable, address, ok := harness.ProviderFromEnvironment(); ok {
		popup.header = cellNotice(variable+" is set, so Wingman uses "+addressHost(address)+" whatever you choose here.", theme.Default.Yellow, a.width())
	}
}

func (a *App) forgetProvider(from pickerPath) {
	changed := false
	a.runSettingsForm(func(f *settingsForm) (string, error) {
		f.confirm("Forget the provider and its key?"+providerRestartNotice(), "Forget it")
		if f.err != nil {
			return "", f.err
		}
		err := settings.SaveProvider(nil)
		changed = err == nil
		return "Provider forgotten", err
	}, func() { a.providerChanged(from, changed) })
}

func (a *App) askProvider(from pickerPath, preset providerPreset) {
	changed := false
	a.runSettingsForm(func(f *settingsForm) (string, error) {
		value := settings.Provider{Type: preset.id, URL: preset.url}
		if value.URL == "" {
			prompt := "Address of Wingman"
			if preset.id == "openai-compatible" {
				prompt = "Address of the OpenAI-compatible provider, with the path of its API such as /v1"
			}
			value.URL = strings.TrimRight(f.line(lineQuestion{prompt: prompt, placeholder: "https://…/v1", text: preset.ask}, checkWebAddress), "/")
			if preset.id != "openai-compatible" && !strings.HasSuffix(value.URL, "/v1") {
				value.URL += "/v1"
			}
		}
		needsKey := true
		if preset.keyOptional {
			needsKey = f.choose("Does it need a key?", PopupItem{ID: "yes", Label: "Yes"}, PopupItem{ID: "no", Label: "No"}) == "yes"
		}
		if needsKey {
			value.Token = f.line(lineQuestion{prompt: "API key for " + addressHost(value.URL), placeholder: "key", secret: true}, nil)
		}
		if f.err != nil {
			return "", f.err
		}

		ctx, cancel := f.pause("Checking " + addressHost(value.URL) + "…")
		problem := harness.CheckProvider(ctx, value)
		cancel()
		if problem != nil {
			f.confirm("Wingman cannot use "+addressHost(value.URL)+" now:\n\n"+problem.Error()+"\n\nSave it anyway?"+providerRestartNotice(), "Save it")
		} else if notice := providerRestartNotice(); notice != "" {
			f.confirm(addressHost(value.URL)+" works. Use it?"+notice, "Use it")
		}
		if f.err != nil {
			return "", f.err
		}
		err := settings.SaveProvider(&value)
		changed = err == nil
		return "Provider saved", err
	}, func() { a.providerChanged(from, changed) })
}

// The environment decides until Wingman starts without it.
func providerRestartNotice() string {
	if _, _, ok := harness.ProviderFromEnvironment(); ok {
		return ""
	}
	return "\n\n" + restartNotice
}

func (a *App) providerChanged(from pickerPath, changed bool) {
	if changed && providerRestartNotice() != "" {
		a.restartAgent()
		return
	}
	a.showProviderSettings(from)
}
