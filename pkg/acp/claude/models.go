package claude

import (
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type ModelEntry struct {
	ID               string
	Name             string
	Description      string
	ResolvedModel    string
	EffortLevels     []string
	SupportsFastMode bool
	FastModeEnabled  bool
}

func findModel(models []ModelEntry, id string) *ModelEntry {
	for i := range models {
		if models[i].ID == id {
			return &models[i]
		}
	}
	return nil
}

func resolveModel(models []ModelEntry, id string) *ModelEntry {
	if m := findModel(models, id); m != nil {
		return m
	}
	want := strings.ToLower(strings.TrimSpace(id))
	if want == "" {
		return nil
	}
	for i := range models {
		if strings.EqualFold(models[i].Name, id) {
			return &models[i]
		}
	}
	canonical := canonicalModelID(id)
	for i := range models {
		if canonicalModelID(models[i].ID) == canonical {
			return &models[i]
		}
	}
	for i := range models {
		if models[i].ID != "default" && models[i].ResolvedModel != "" && canonicalModelID(models[i].ResolvedModel) == canonical {
			return &models[i]
		}
	}
	for i := range models {
		if models[i].ResolvedModel != "" && canonicalModelID(models[i].ResolvedModel) == canonical {
			return &models[i]
		}
	}
	// Do not substitute a family alias for a versioned or date-pinned model.
	base := strings.TrimSuffix(canonical, modelContextHint(id))
	if strings.ContainsAny(base, "0123456789") {
		return nil
	}
	for i := range models {
		lid, lname := strings.ToLower(models[i].ID), strings.ToLower(models[i].Name)
		if modelContextHint(models[i].ID) == modelContextHint(id) &&
			(strings.Contains(lid, want) || strings.Contains(lname, want) || strings.Contains(want, lid)) {
			return &models[i]
		}
	}
	return nil
}

func realModelID(model string) string {
	model = strings.TrimSpace(model)
	if strings.HasPrefix(model, "<") && strings.HasSuffix(model, ">") {
		return ""
	}
	return model
}

func resolveResumedModel(models []ModelEntry, live string) *ModelEntry {
	canonical := canonicalModelID(live)
	for i := range models {
		if models[i].ID == "default" && models[i].ResolvedModel != "" && canonicalModelID(models[i].ResolvedModel) == canonical {
			return &models[i]
		}
	}
	return resolveModel(models, live)
}

func canonicalModelID(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	if base, ok := strings.CutSuffix(s, "-1m"); ok {
		s = base + "[1m]"
	}
	return s
}

func modelContextHint(id string) string {
	s := canonicalModelID(id)
	if i := strings.LastIndex(s, "["); i >= 0 && strings.HasSuffix(s, "]") {
		return s[i:]
	}
	return ""
}

const (
	modelConfigID  = "model"
	effortConfigID = "effort"
)

// buildConfigOptions lists a session's options. The mode comes last.
func buildConfigOptions(models []ModelEntry, currentModelID, currentEffort, currentMode string, allowBypass bool) []acp.SessionConfigOption {
	opts := []acp.SessionConfigOption{modelConfigOption(models, currentModelID)}
	if effort := effortConfigOption(models, currentModelID, currentEffort); effort != nil {
		opts = append(opts, *effort)
	}
	return append(opts, modeConfigOption(currentMode, allowBypass))
}

func modelConfigOption(models []ModelEntry, currentID string) acp.SessionConfigOption {
	ungrouped := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(models))
	for _, m := range models {
		desc := m.Description
		if m.ID == "default" && m.ResolvedModel != "" {
			desc = m.ResolvedModel
			for _, candidate := range models {
				if candidate.ID != "default" && candidate.ResolvedModel == m.ResolvedModel {
					desc = candidate.Name
					break
				}
			}
		}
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
			{Value: acp.SessionConfigValueId(currentID), Name: currentID},
		}, ungrouped...)
	}
	return acp.SelectConfigOption(modelConfigID, "Model", currentID, ungrouped)
}

func effortConfigOption(models []ModelEntry, currentModelID, currentEffort string) *acp.SessionConfigOption {
	m := findModel(models, currentModelID)
	if m == nil {
		return nil
	}
	return acp.EffortConfigOption(m.EffortLevels, currentEffort)
}

func normalizeSessionConfig(models []ModelEntry, modelID, effort string) (string, string) {
	if m := resolveModel(models, modelID); m != nil {
		modelID = m.ID
		if !acp.IsValidEffort(m.EffortLevels, effort) {
			effort = "default"
		}
	}
	return modelID, effort
}

const (
	defaultModeID = "agent"
	planModeID    = "plan"
	bypassModeID  = "unattended"
)

type sessionMode struct {
	id             string
	name           string
	description    string
	permissionMode string
}

var sessionModes = []sessionMode{
	{id: "agent", name: "Agent", description: "Runs routine actions automatically with background safety checks.", permissionMode: "auto"},
	{id: "plan", name: "Plan", description: "Read-only — proposes a plan, doesn't edit code.", permissionMode: "plan"},
	{id: "unattended", name: "Unattended", description: "Runs with full access and without permission prompts.", permissionMode: "bypassPermissions"},
}

func findMode(id string) *sessionMode {
	for i := range sessionModes {
		if sessionModes[i].id == id {
			return &sessionModes[i]
		}
	}
	return nil
}

func modeConfigOption(currentID string, allowBypass bool) acp.SessionConfigOption {
	infos := make([]acp.ModeInfo, 0, len(sessionModes))
	for _, m := range sessionModes {
		if m.id == bypassModeID && !allowBypass {
			continue
		}
		infos = append(infos, acp.ModeInfo{ID: m.id, Name: m.name, Description: m.description})
	}
	return acp.ModeConfigOption(infos, currentID, defaultModeID)
}
