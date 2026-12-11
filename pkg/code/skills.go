package code

import (
	"fmt"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/skill"
)

// IsAgentCommand reports whether the backend owns a leading slash command.
// Inline mentions and $skill always resolve against workspace skills.
func IsAgentCommand(agent Agent, sessionID, prompt string) bool {
	provider, ok := agent.(CommandProvider)
	if !ok {
		return false
	}
	name, slash := skill.ParseSlashCommand(prompt)
	if !slash || name == "" {
		return false
	}
	for _, cmd := range provider.Commands(sessionID) {
		if strings.EqualFold(strings.TrimPrefix(cmd.Name, "/"), name) {
			return true
		}
	}
	return false
}

// HasSkill resolves a command name without copying the entire catalog.
func (w *Workspace) HasSkill(name string) bool {
	return w != nil && skill.FindSkill(name, w.skillSnapshot()) != nil
}

// ExpandSkills binds only the user's prompt, before queuing or steering.
// The first block may also contain attachment names or piped data. The
// returned bool reports a catalog change so clients can update completions.
func (w *Workspace) ExpandSkills(prompt string, input []harness.Content) ([]harness.Content, bool, error) {
	if w == nil || len(input) == 0 || input[0].SkillsExpanded {
		return input, false, nil
	}
	var changed bool
	var blocks []harness.Content
	if skill.MayInvoke(prompt) {
		changed = w.RefreshSkills()
		for _, inv := range skill.Invocations(prompt, w.skillSnapshot()) {
			block, err := inv.Instructions(w.RootPath)
			if err != nil {
				return nil, changed, fmt.Errorf("load skill %q: %w", inv.Skill.Qualified(), err)
			}
			blocks = append(blocks, harness.Content{Text: block, Hidden: true})
		}
	} else if prompt == input[0].Text {
		return input, false, nil
	}
	expanded := slices.Concat(input, blocks)
	expanded[0].SkillsExpanded = true
	return expanded, changed, nil
}
