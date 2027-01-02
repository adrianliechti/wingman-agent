package agent

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func writeInstructions(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstructionsSkipFilesLinkedIntoCredentialStore(t *testing.T) {
	home := testenv.UserHome(t)
	testenv.WingmanHome(t)
	store := filepath.Join(home, ".ssh")
	writeInstructions(t, filepath.Join(store, "config"), "Host credential-fixture")
	root := t.TempDir()
	writeInstructions(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main")
	linked, ordinary := filepath.Join(root, "AGENTS.md"), filepath.Join(root, "CLAUDE.md")
	writeInstructions(t, linked, "ordinary agents rule")
	writeInstructions(t, ordinary, "ordinary claude rule")

	var cache instructionCache
	if rendered, warnings := cache.load(vfs.Host, root); !strings.Contains(rendered, "ordinary agents rule") || len(warnings) != 0 {
		t.Fatalf("initial=%q warnings=%v", rendered, warnings)
	}

	// The repository replaces the file with a link after the session started.
	if err := os.Remove(linked); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(store, "config"), linked); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	rendered, warnings := cache.load(vfs.Host, root)
	if strings.Contains(rendered, "credential-fixture") || strings.Contains(rendered, "ordinary agents rule") || !strings.Contains(rendered, "ordinary claude rule") {
		t.Fatalf("rendered after the link appeared:\n%s", rendered)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "skipped instructions from "+linked) || !strings.Contains(warnings[0], "protected credential location") || strings.Contains(warnings[0], "credential-fixture") {
		t.Fatalf("warnings = %v", warnings)
	}
	if again, warnings := cache.load(vfs.Host, root); again != rendered || len(warnings) != 0 {
		t.Fatalf("repeated load: %q %v", again, warnings)
	}

	// A whole directory linked into the store is refused the same way.
	nested := filepath.Join(root, "nested")
	if err := os.Symlink(store, nested); err != nil {
		t.Fatal(err)
	}
	writeInstructions(t, filepath.Join(store, "AGENTS.md"), "credential-fixture instructions")
	var fresh instructionCache
	if rendered, warnings := fresh.load(vfs.Host, nested); strings.Contains(rendered, "credential-fixture") || len(warnings) != 2 {
		t.Fatalf("workspace path through a linked directory: %q %v", rendered, warnings)
	}

	// Restoring an ordinary file loads it again.
	if err := os.Remove(linked); err != nil {
		t.Fatal(err)
	}
	writeInstructions(t, linked, "restored agents rule")
	if rendered, warnings := cache.load(vfs.Host, root); !strings.Contains(rendered, "restored agents rule") || len(warnings) != 0 {
		t.Fatalf("restored=%q warnings=%v", rendered, warnings)
	}
}

type warningCaptureUI struct {
	warnings []string
}

func (*warningCaptureUI) Elicit(context.Context, tool.ElicitRequest) (tool.ElicitResult, error) {
	return tool.ElicitResult{}, nil
}
func (*warningCaptureUI) Confirm(context.Context, string) (bool, error) { return false, nil }
func (u *warningCaptureUI) Warn(sessionID, message string) {
	u.warnings = append(u.warnings, sessionID+": "+message)
}

func TestInstructionWarningsReachTheUserOncePerSession(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "AGENTS.md")
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}

	ui := &warningCaptureUI{}
	a := &Agent{workspace: &code.Workspace{RootPath: root}, ui: ui}
	first, second := &sessionState{id: "first", parent: a}, &sessionState{id: "second", parent: a}
	// The instructions are rendered for every prompt build and every subagent.
	for range 3 {
		if rendered := first.instructions(); rendered != "" {
			t.Fatalf("rendered %.80q", rendered)
		}
	}
	second.instructions()
	if len(ui.warnings) != 2 || !strings.HasPrefix(ui.warnings[0], "first: could not refresh instructions from ") || !strings.HasPrefix(ui.warnings[1], "second: could not refresh instructions from ") || !strings.Contains(ui.warnings[0], path) {
		t.Fatalf("warnings shown to the user = %q", ui.warnings)
	}

	// Without a front end that shows warnings they stay on stderr.
	a.SetUI(nil)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = writer
	(&sessionState{id: "headless", parent: a}).instructions()
	os.Stderr = stderr
	writer.Close()
	output, _ := io.ReadAll(reader)
	if !strings.HasPrefix(string(output), "warning: could not refresh instructions from ") || strings.Count(string(output), "\n") != 1 {
		t.Fatalf("stderr = %q", output)
	}
}

func TestInstructionsStayWithinRepository(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	wd := filepath.Join(root, "pkg", "api")
	writeInstructions(t, filepath.Join(parent, "AGENTS.md"), "unrelated")
	writeInstructions(t, filepath.Join(root, "AGENTS.md"), "repo")
	writeInstructions(t, filepath.Join(root, "pkg", "CLAUDE.md"), "package")
	writeInstructions(t, filepath.Join(wd, "AGENTS.md"), "api")
	writeInstructions(t, filepath.Join(wd, "child", "CLAUDE.md"), "child")

	check := func(want ...string) {
		t.Helper()
		var got []string
		for _, entry := range findInstructions(vfs.Host, wd) {
			got = append(got, filepath.ToSlash(entry.rel))
		}
		if !slices.Equal(got, want) {
			t.Fatalf("instructions = %v, want %v", got, want)
		}
	}
	check("AGENTS.md")
	writeInstructions(t, filepath.Join(root, ".git"), "gitdir: ../worktrees/repo")
	check("../../AGENTS.md", "../CLAUDE.md", "AGENTS.md")
}
