package server

import "encoding/json"

func terminalPrompt(meta map[string]json.RawMessage) bool {
	return string(meta["wingman.tui"]) == "true"
}

type SkillEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"input_hint,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

// The catalogue belongs to the workspace. Listing it never starts a backend.
func (s *Project) skillCatalogue(tui bool) []SkillEntry {
	if s.workspace == nil {
		return []SkillEntry{}
	}
	s.refreshSkills()
	catalog := s.workspace.Skills
	if tui {
		catalog = s.workspace.TerminalSkills
	}
	skills := catalog()
	result := make([]SkillEntry, 0, len(skills))
	for _, sk := range skills {
		hint := sk.InvocationHint()
		if hint == "" {
			hint = "[optional arguments]"
		}
		result = append(result, SkillEntry{
			Name:        sk.Qualified(),
			Description: sk.Description,
			InputHint:   hint,
			Scope:       sk.Scope(),
		})
	}
	return result
}
