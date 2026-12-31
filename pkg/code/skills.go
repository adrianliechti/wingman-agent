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

// The canvas workflow needs a graphical client. A project, plugin or
// personal skill with the same name still works.
func canvasSkill(s skill.Skill) bool {
	return s.Bundled && s.Name == "design"
}

// TerminalSkills leaves the shared workspace catalog intact for other clients.
func (w *Workspace) TerminalSkills() []skill.Skill {
	return slices.DeleteFunc(w.Skills(), canvasSkill)
}

func (w *Workspace) ExpandTerminalSkills(prompt string, input []harness.Content) ([]harness.Content, bool, error) {
	return w.expandSkills(prompt, input, true)
}

// ExpandSkills binds only the user's prompt, before queuing or steering.
// The first block may also contain attachment names or piped data. The
// returned bool reports a catalog change so clients can update completions.
func (w *Workspace) ExpandSkills(prompt string, input []harness.Content) ([]harness.Content, bool, error) {
	return w.expandSkills(prompt, input, false)
}

func (w *Workspace) expandSkills(prompt string, input []harness.Content, terminal bool) ([]harness.Content, bool, error) {
	if w == nil || len(input) == 0 || input[0].SkillsExpanded {
		return input, false, nil
	}
	var changed bool
	var blocks []harness.Content
	if skill.MayInvoke(prompt) {
		changed = w.RefreshSkills()
		skills := w.skillSnapshot()
		if terminal {
			// A remote terminal also relies on the host to reject a typed
			// command before it becomes an ordinary prompt.
			if name, slash := skill.ParseSlashCommand(prompt); slash {
				if s := skill.FindSkill(name, skills); s != nil && canvasSkill(*s) {
					return nil, changed, fmt.Errorf("Unknown command: /%s", name)
				}
			}
			skills = slices.DeleteFunc(slices.Clone(skills), canvasSkill)
		}
		for _, inv := range skill.Invocations(prompt, skills) {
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
