package codex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type modelEntry struct {
	ID           string
	Name         string
	Description  string
	EffortLevels []string
	Default      bool
	SpeedTiers   []modelServiceTier
}

func modelsFromCodex(list []codexModel) []modelEntry {
	out := make([]modelEntry, 0, len(list))
	seen := map[string]bool{}
	for _, m := range list {
		if m.Hidden || m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		efforts := make([]string, 0, len(m.SupportedReasoningEfforts))
		for _, e := range m.SupportedReasoningEfforts {
			efforts = append(efforts, e.ReasoningEffort)
		}
		name := m.DisplayName
		if name == "" {
			name = m.ID
		}
		out = append(out, modelEntry{
			ID:           m.ID,
			Name:         formatModelDisplayName(name),
			Description:  m.Description,
			EffortLevels: efforts,
			Default:      m.IsDefault,
			SpeedTiers:   modelSpeedTiers(m),
		})
	}
	return out
}

var (
	gptPrefixRe        = regexp.MustCompile(`(?i)^gpt-`)
	modelNameSeparator = regexp.MustCompile(`[-/]+`)
)

// formatModelDisplayName turns Codex's GPT ids into compact picker labels
// ("gpt-5.3-codex" -> "5.3 Codex"); other provider names keep their punctuation.
func formatModelDisplayName(name string) string {
	if !gptPrefixRe.MatchString(name) {
		return name
	}
	var parts []string
	for _, part := range modelNameSeparator.Split(name[len("gpt-"):], -1) {
		if part != "" {
			parts = append(parts, strings.ToUpper(part[:1])+part[1:])
		}
	}
	return strings.Join(parts, " ")
}

func findModel(models []modelEntry, id string) *modelEntry {
	for i := range models {
		if models[i].ID == id {
			return &models[i]
		}
	}
	return nil
}

func resolveModel(models []modelEntry, id string) *modelEntry {
	if id != "" && id != "default" {
		return findModel(models, id)
	}
	for i := range models {
		if models[i].Default {
			return &models[i]
		}
	}
	return nil
}

const (
	modelConfigID             = "model"
	effortConfigID            = "effort"
	collaborationModeConfigID = "collaboration_mode"

	defaultCollaborationMode = "default"
	planCollaborationMode    = "plan"
)

// buildConfigOptions lists a session's options. The mode select comes last.
func buildConfigOptions(models []modelEntry, currentModelID, currentEffort, collaborationMode, modeID string) []acp.SessionConfigOption {
	model := modelConfigOption(models, currentModelID)
	effort := effortConfigOption(models, currentModelID, currentEffort)
	opts := []acp.SessionConfigOption{model}
	if effort != nil {
		opts = append(opts, *effort)
	}
	opts = append(opts, collaborationModeConfigOption(collaborationMode))
	return append(opts, modeConfigOption(modeID))
}

func collaborationModeConfigOption(current string) acp.SessionConfigOption {
	if current != planCollaborationMode {
		current = defaultCollaborationMode
	}
	ungrouped := acp.SessionConfigSelectOptionsUngrouped{
		{Value: defaultCollaborationMode, Name: "Default"},
		{
			Value:       planCollaborationMode,
			Name:        "Plan",
			Description: new("Plan before making changes"),
		},
	}
	opt := acp.SelectConfigOption(collaborationModeConfigID, "Collaboration mode", current, ungrouped)
	desc := "How Codex collaborates for subsequent turns"
	category := acp.SessionConfigOptionCategory("_codex_collaboration_mode")
	opt.Select.Description = &desc
	opt.Select.Category = &category
	return opt
}

func resumedCollaborationMode(mode *codexCollaborationMode) string {
	if mode != nil && mode.Mode == planCollaborationMode {
		return planCollaborationMode
	}
	return defaultCollaborationMode
}

func isValidCollaborationMode(mode string) bool {
	return mode == defaultCollaborationMode || mode == planCollaborationMode
}

func modelConfigOption(models []modelEntry, currentID string) acp.SessionConfigOption {
	ungrouped := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(models))
	for _, m := range models {
		desc := m.Description
		opt := acp.SessionConfigSelectOption{
			Value: acp.SessionConfigValueId(m.ID),
			Name:  m.Name,
		}
		if desc != "" {
			opt.Description = &desc
		}
		ungrouped = append(ungrouped, opt)
	}
	if currentID == "" && len(models) > 0 {
		currentID = models[0].ID
	}
	if currentID == "" {
		currentID = "default"
	}
	if findModel(models, currentID) == nil {
		ungrouped = append(acp.SessionConfigSelectOptionsUngrouped{
			{Value: acp.SessionConfigValueId(currentID), Name: formatModelDisplayName(currentID)},
		}, ungrouped...)
	}
	return acp.SelectConfigOption(modelConfigID, "Model", currentID, ungrouped)
}

func effortConfigOption(models []modelEntry, currentModelID, currentEffort string) *acp.SessionConfigOption {
	m := findModel(models, currentModelID)
	if m == nil {
		return nil
	}
	return acp.EffortConfigOption(m.EffortLevels, currentEffort)
}

func normalizeSessionConfig(models []modelEntry, modelID, effort string) (string, string) {
	if modelID == "" {
		modelID = "default"
	}
	if m := resolveModel(models, modelID); m != nil {
		modelID = m.ID
		if !acp.IsValidEffort(m.EffortLevels, effort) {
			effort = "default"
		}
	}
	return modelID, effort
}

const defaultModeID = "agent"

type sessionMode struct {
	id             string
	name           string
	description    string
	approvalPolicy any
	sandboxPolicy  any
}

var sessionModes = []sessionMode{
	{
		id:             "agent",
		name:           "Agent",
		description:    "Read and edit files and run commands. Asks before acting outside the workspace.",
		approvalPolicy: "on-request",
		sandboxPolicy: map[string]any{
			"type":                "workspaceWrite",
			"writableRoots":       []string{},
			"networkAccess":       false,
			"excludeTmpdirEnvVar": false,
			"excludeSlashTmp":     false,
		},
	},
	{
		id:             "plan",
		name:           "Plan",
		description:    "Read-only — proposes a plan, doesn't edit code.",
		approvalPolicy: "on-request",
		sandboxPolicy:  map[string]any{"type": "readOnly", "networkAccess": false},
	},
	{
		id:             "unattended",
		name:           "Unattended",
		description:    "Runs with full access and without permission prompts.",
		approvalPolicy: "never",
		sandboxPolicy:  map[string]any{"type": "dangerFullAccess"},
	},
}

// restoredMode is the mode whose policies a saved thread has. Policies set
// elsewhere, such as in the Codex CLI, get the closest mode that allows no more.
func restoredMode(sandbox string, approvalPolicy json.RawMessage) string {
	switch {
	case sandbox == "readOnly":
		return "plan"
	case sandbox == "dangerFullAccess" && string(approvalPolicy) == `"never"`:
		return "unattended"
	}
	return defaultModeID
}

func findMode(id string) *sessionMode {
	for i := range sessionModes {
		if sessionModes[i].id == id {
			return &sessionModes[i]
		}
	}
	return nil
}

func modeFor(id string) sessionMode {
	if m := findMode(id); m != nil {
		return *m
	}
	return *findMode(defaultModeID)
}

func modeConfigOption(currentID string) acp.SessionConfigOption {
	infos := make([]acp.ModeInfo, 0, len(sessionModes))
	for _, m := range sessionModes {
		infos = append(infos, acp.ModeInfo{ID: m.id, Name: m.name, Description: m.description})
	}
	return acp.ModeConfigOption(infos, currentID, defaultModeID)
}

const speedConfigID = "fast-mode"

// A model may list a tier that has been disabled by the provider or by
// local settings. Omitted flags leave the model catalog authoritative.
func filterSpeedTiers(models []modelEntry, config map[string]any) {
	features, _ := config["features"].(map[string]any)
	for i := range models {
		models[i].SpeedTiers = slices.DeleteFunc(models[i].SpeedTiers, func(t modelServiceTier) bool {
			enabled, ok := features[t.ID+"_mode"].(bool)
			return ok && !enabled
		})
	}
}

// Codex describes Fast as priority in the catalog and accepts fast on
// turn/start. Older app-servers only expose additionalSpeedTiers.
func modelSpeedTiers(m codexModel) []modelServiceTier {
	var tiers []modelServiceTier
	for _, id := range []string{"fast", "ultrafast"} {
		i := slices.IndexFunc(m.ServiceTiers, func(t modelServiceTier) bool { return speedTier(t.ID) == id })
		if i >= 0 {
			tiers = append(tiers, modelServiceTier{ID: id, Description: m.ServiceTiers[i].Description})
		} else if slices.Contains(m.AdditionalSpeedTiers, id) {
			tiers = append(tiers, modelServiceTier{ID: id})
		}
	}
	return tiers
}

func speedTier(id string) string {
	switch id {
	case "fast", "priority":
		return "fast"
	case "ultrafast":
		return id
	default:
		return "off"
	}
}

func (m *modelEntry) supportsSpeed(speed string) bool {
	return m != nil && len(m.SpeedTiers) > 0 && (speed == "off" || slices.ContainsFunc(m.SpeedTiers, func(t modelServiceTier) bool { return t.ID == speed }))
}

func speedConfigOption(m *modelEntry, speed string) *acp.SessionConfigOption {
	if m == nil || len(m.SpeedTiers) == 0 {
		return nil
	}
	choices := acp.SessionConfigSelectOptionsUngrouped{{Name: "Standard", Value: "off"}}
	for _, t := range m.SpeedTiers {
		description := t.Description
		if description == "" {
			description = "Faster responses. May increase usage."
		}
		choices = append(choices, acp.SessionConfigSelectOption{Name: acp.TitleCase(t.ID), Value: acp.SessionConfigValueId(t.ID), Description: &description})
	}
	if !m.supportsSpeed(speed) {
		speed = "off"
	}
	option := acp.SelectConfigOption(speedConfigID, "Speed", speed, choices)
	option.Select.Category = new(acp.SessionConfigOptionCategorySpeed)
	return &option
}
