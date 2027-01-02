package code

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/skill"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestTerminalSkillsKeepProjectDesign(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	w, err := NewWorkspace(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for _, prompt := range []string{"$design draft", "check /design", "check $DESIGN"} {
		input, _, err := w.ExpandTerminalSkills(prompt, []harness.Content{{Text: prompt}})
		if err != nil || len(input) != 1 || input[0].Text != prompt || !input[0].SkillsExpanded {
			t.Fatalf("terminal prompt %q = %+v, %v", prompt, input, err)
		}
		// The built-in agent also checks raw input for invocations.
		if next, _, err := w.ExpandSkills(prompt, input); err != nil || len(next) != 1 {
			t.Fatal("the agent re-expanded the filtered skill")
		}
	}
	dir := filepath.Join(w.RootPath, ".wingman", "skills", "design")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "SKILL.md"), "---\nname: design\ndescription: Sketch an API\n---\nOutline the API for $ARGUMENTS.")
	const prompt = "/design users"
	input, changed, err := w.ExpandTerminalSkills(prompt, []harness.Content{{Text: prompt}})
	if err != nil || !changed || len(input) != 2 || !strings.Contains(input[1].Text, "Outline the API for users.") {
		t.Fatalf("project skill after refresh = %+v, %v", input, err)
	}
	if sk := skill.FindSkill("design", w.TerminalSkills()); sk == nil || sk.Bundled {
		t.Fatal("terminal lost the project skill")
	}
}

func TestExpandSkillsUsesOnlyPrompt(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	w := &Workspace{RootPath: t.TempDir(), baseSkills: []skill.Skill{
		{Name: "check", Content: "Check $ARGUMENTS."},
		{Name: "other", Content: "Other skill."},
	}}
	for _, prompt := range []string{"", "summarize", "/check main"} {
		display := "/other piped data\n" + prompt + "\n[$other attachment]"
		input := []harness.Content{{Text: display}}
		got, _, err := w.ExpandSkills(prompt, input)
		if err != nil || len(got) == 0 || got[0].Text != display || !got[0].SkillsExpanded || input[0].SkillsExpanded {
			t.Fatalf("expanded %q = %+v, err = %v", prompt, got, err)
		}
		if prompt == "/check main" {
			if len(got) != 2 || !got[1].Hidden || !strings.Contains(got[1].Text, "Check main.") {
				t.Fatalf("unexpected instructions: %+v", got)
			}
		} else if len(got) != 1 {
			t.Fatalf("prompt %q invoked a skill from extra text: %+v", prompt, got)
		}
		data, err := json.Marshal(TurnInput{Content: got})
		if err != nil {
			t.Fatal(err)
		}
		var queued TurnInput
		if err := json.Unmarshal(data, &queued); err != nil {
			t.Fatal(err)
		}
		again, changed, err := w.ExpandSkills(display, queued.Content)
		if err != nil || changed || len(again) != len(got) {
			t.Fatalf("replayed %q = %+v, err = %v", prompt, again, err)
		}
	}
}

type skillCommandAgent struct{ Agent }

func (skillCommandAgent) Commands(sessionID string) []Command {
	return []Command{{Name: "/review"}, {Name: sessionID}}
}

func TestIsAgentCommand(t *testing.T) {
	for prompt, want := range map[string]bool{
		"/REVIEW main": true, "/current": true, "/other": false,
		"$review": false, "inline /review": false, "/reviewer": false,
	} {
		if got := IsAgentCommand(skillCommandAgent{}, "current", prompt); got != want {
			t.Errorf("IsAgentCommand(%q) = %v, want %v", prompt, got, want)
		}
	}
}

func TestExpandSkillsFailsEntireStack(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	w := &Workspace{RootPath: t.TempDir(), baseSkills: []skill.Skill{
		{Name: "check", Content: "Check $ARGUMENTS."},
		{Name: "missing", Plugin: "tools", Location: "missing"},
	}}
	input := []harness.Content{{Text: "/check $tools:missing main"}}
	got, _, err := w.ExpandSkills(input[0].Text, input)
	if err == nil || !strings.Contains(err.Error(), `load skill "tools:missing"`) || got != nil || input[0].SkillsExpanded {
		t.Fatalf("expected failed stack without partial expansion, got %+v, err = %v", got, err)
	}
}
