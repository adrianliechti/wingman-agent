package acp

import (
	"slices"
)

const EffortConfigID = "effort"

// ModeInfo is the client-facing half of a session mode. Each bridge keeps its
// own mode table because the backend half (permission mode, approval and
// sandbox policy) differs, and so do the descriptions that report it.
type ModeInfo struct {
	ID          string
	Name        string
	Description string
}

// ModeConfigID is the config option that selects a session's mode.
const ModeConfigID SessionConfigId = "mode"

// ModeConfigOption builds the mode select of a session.
func ModeConfigOption(modes []ModeInfo, currentID, defaultID string) SessionConfigOption {
	if currentID == "" {
		currentID = defaultID
	}
	choices := make(SessionConfigSelectOptionsUngrouped, 0, len(modes))
	for _, m := range modes {
		desc := m.Description
		choices = append(choices, SessionConfigSelectOption{Value: SessionConfigValueId(m.ID), Name: m.Name, Description: &desc})
	}
	option := SelectConfigOption(ModeConfigID, "Mode", currentID, choices)
	category := SessionConfigOptionCategoryMode
	option.Select.Category = &category
	return option
}

func IsValidEffort(levels []string, level string) bool {
	if level == "" || level == "default" {
		return true
	}
	return slices.Contains(levels, level)
}

// SelectConfigOption builds a flat select using the adapter's labels and choices.
func SelectConfigOption(id SessionConfigId, name, current string, choices SessionConfigSelectOptionsUngrouped) SessionConfigOption {
	var category *SessionConfigOptionCategory
	if id == "model" {
		category = new(SessionConfigOptionCategoryModel)
	}
	return SessionConfigOption{Select: &SessionConfigOptionSelect{
		Category: category,
		ConfigId: id, Name: name, CurrentValue: SessionConfigValueId(current),
		Options: SessionConfigSelectOptions{Ungrouped: &choices},
	}}
}

// ConfigValues returns the choices of a select in display order, across groups.
// Callers must treat the returned slice as read-only.
func ConfigValues(options SessionConfigSelectOptions) []SessionConfigSelectOption {
	if options.Ungrouped != nil {
		return *options.Ungrouped
	}
	if options.Grouped == nil {
		return nil
	}
	var result []SessionConfigSelectOption
	for _, group := range *options.Grouped {
		result = append(result, group.Options...)
	}
	return result
}

// EffortConfigOption renders the reasoning-effort selector for a model, or nil
// when the model exposes no effort levels.
func EffortConfigOption(levels []string, currentEffort string) *SessionConfigOption {
	if len(levels) == 0 {
		return nil
	}

	ungrouped := SessionConfigSelectOptionsUngrouped{
		{Value: "default", Name: "Default"},
	}
	seen := map[string]bool{"default": true, "": true}
	for _, lvl := range levels {
		if seen[lvl] {
			continue
		}
		seen[lvl] = true
		ungrouped = append(ungrouped, SessionConfigSelectOption{
			Value: SessionConfigValueId(lvl),
			Name:  TitleCase(lvl),
		})
	}

	current := currentEffort
	if !IsValidEffort(levels, current) || current == "" {
		current = "default"
	}
	opt := SelectConfigOption(EffortConfigID, "Effort", current, ungrouped)
	desc := "Reasoning effort for the selected model"
	cat := SessionConfigOptionCategoryThoughtLevel
	opt.Select.Description = &desc
	opt.Select.Category = &cat
	return &opt
}

func TitleCase(s string) string {
	if s == "" {
		return s
	}
	out := []byte(s)
	if out[0] >= 'a' && out[0] <= 'z' {
		out[0] -= 0x20
	}
	return string(out)
}
