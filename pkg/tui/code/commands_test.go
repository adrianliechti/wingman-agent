package code

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

func TestSlashToken(t *testing.T) {
	tests := []struct {
		text      string
		cursor    int
		wantStart int
		wantToken string
		wantOK    bool
	}{
		{"/mod", 4, 0, "/mod", true},
		{"/", 1, 0, "/", true},
		{"fix this then /sim", 18, 14, "/sim", true},
		{"line one\n/mod", 13, 9, "/mod", true},
		{"tab\t/mod", 8, 4, "/mod", true},
		{"", 0, 0, "", false},
		{"hello", 5, 0, "", false},
		{"/mod ", 5, 0, "", false},
		{"see /Users/adrian", 17, 0, "", false},
		{"https://example.com", 19, 0, "", false},
		{"path/to", 7, 0, "", false},
		{"fix this then /sim", 10, 0, "", false},
	}

	for _, tt := range tests {
		start, token, ok := slashToken([]rune(tt.text), tt.cursor)
		if ok != tt.wantOK || token != tt.wantToken || (ok && start != tt.wantStart) {
			t.Errorf("slashToken(%q, %d) = (%d, %q, %v), want (%d, %q, %v)",
				tt.text, tt.cursor, start, token, ok, tt.wantStart, tt.wantToken, tt.wantOK)
		}
	}
}

func TestEditorReplaceRange(t *testing.T) {
	e := NewEditor()
	e.SetText("do /sim now")
	e.cursor = 7

	e.ReplaceRange(3, 7, "/simplify ")

	if got := e.Text(); got != "do /simplify  now" {
		t.Fatalf("Text() = %q", got)
	}
	if e.cursor != 13 {
		t.Fatalf("cursor = %d, want 13", e.cursor)
	}
}

type compactUITestAgent struct {
	*uiTestAgent
	focus string
}

func (a *compactUITestAgent) Compact(_ context.Context, _ string, focus string) (harness.CompactResult, error) {
	a.focus = focus
	return harness.CompactResult{TokensBefore: 120_000, TokensAfter: 18_000}, nil
}

func TestCompactCommandRunsThroughTurnManagerWithFocus(t *testing.T) {
	a, _ := newDiffPanelTestApp(t, 80, 20)
	if a.findBuiltin("/compact") != nil {
		t.Fatal("/compact offered for an agent that cannot compact")
	}
	compactor := &compactUITestAgent{uiTestAgent: a.agent.(*uiTestAgent)}
	a.agent = compactor
	a.queue = make(chan func(), 8)
	a.turns = code.NewTurnManager(context.Background(), compactor, nil)
	defer a.turns.Close()

	a.editor.SetText("/compact keep the API design")
	a.submitInput()
	if footer := termtext.Strip(a.footerLine(80)); !strings.Contains(footer, "Compacting context · Esc cancels") {
		t.Fatalf("footer = %q, want compaction status", footer)
	}
	waitForSessionOperation(t, a)

	if compactor.focus != "keep the API design" {
		t.Fatalf("focus = %q", compactor.focus)
	}
	if chat := termtext.Strip(strings.Join(a.chat, "\n")); !strings.Contains(chat, "Context compacted · ~120.0K → ~18.0K tokens") {
		t.Fatalf("chat missing result:\n%s", chat)
	}
}

func TestSlashCommandLabelIncludesArgumentHint(t *testing.T) {
	command := slashCommand{Name: "/migrate", Hint: "[component] [from] [to]"}
	if got := command.Label(); got != "/migrate [component] [from] [to]" {
		t.Fatalf("Label = %q", got)
	}
	if command.Name != "/migrate" {
		t.Fatalf("command identity changed to %q", command.Name)
	}
}

func TestTerminalOmitsBundledDesign(t *testing.T) {
	a, _ := newDiffPanelTestApp(t, 100, 40)
	a.agent.(*uiTestAgent).workspace = newTestWorkspace(t, t.TempDir())
	a.skillRefreshAt = time.Now()
	a.showSkills()
	screen := termtext.Strip(strings.Join(a.overlay.Render(100, 40), "\n"))
	if strings.Contains(screen, "/design") || !strings.Contains(screen, "/review") {
		t.Fatalf("unexpected /skills list: %s", screen)
	}
	a.overlay = nil
	a.editor.SetText("/design")
	a.syncCommandPopup()
	if item, ok := a.popup.Current(); ok {
		t.Fatalf("unexpected completion for /design: %s", item.ID)
	}
	a.handlePopupKey(tui.KeyEvent{Key: tui.KeyEnter})
	if !strings.Contains(termtext.Strip(strings.Join(a.chat, "\n")), "Unknown command: /design") {
		t.Fatal("the terminal accepted the bundled /design command")
	}
}

func TestHintedSkillCompletionShowsAndWaitsForArguments(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	workDir := t.TempDir()
	skillDir := filepath.Join(workDir, ".agents", "skills", "migrate")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(`---
name: migrate
description: Migrate a component.
arguments: component from to
---
Migrate the requested component.
`), 0644); err != nil {
		t.Fatal(err)
	}

	agent := newUITestAgent(nil)
	agent.workspace.RootPath = workDir
	a := &App{ctx: t.Context(), queue: make(chan func(), 8), agent: agent, editor: NewEditor()}
	a.editor.SetText("/mig")
	a.syncCommandPopup()
	// Discovery is asynchronous; drive the same metadata refresh as the UI.
	timeout := time.NewTimer(20 * time.Second)
	defer timeout.Stop()
	for a.skillRefreshPending {
		select {
		case update := <-a.queue:
			update()
		case <-timeout.C:
			t.Fatal("skill discovery did not complete")
		}
	}

	item, ok := a.popup.Current()
	if !ok || item.ID != "/migrate" || item.Label != "/migrate [component] [from] [to]" {
		t.Fatalf("popup item = %+v, %v", item, ok)
	}

	a.handlePopupKey(tui.KeyEvent{Key: tui.KeyEnter})
	if got := a.editor.Text(); got != "/migrate " {
		t.Fatalf("editor text = %q, want command ready for arguments", got)
	}
	if a.popup != nil {
		t.Fatal("command popup remained open")
	}
}

func TestApplyContextSelectionKeepsUnofferedAttachments(t *testing.T) {
	a := &App{agent: newUITestAgent(nil), editor: NewEditor()}
	a.pendingFiles = []string{"/abs/outside.pdf", "src/main.go", ".env"}

	files := []fileMatch{{Path: "src/main.go"}, {Path: "docs/readme.md"}}
	ids := []string{
		contextFileID("docs/readme.md"),
		contextFileID("/abs/outside.pdf"),
		contextFileID(".env"),
	}

	a.applyContextSelection(nil, files, ids)

	want := []string{"docs/readme.md", "/abs/outside.pdf", ".env"}
	if !slices.Equal(a.pendingFiles, want) {
		t.Fatalf("pendingFiles = %v, want %v", a.pendingFiles, want)
	}
}

func TestFilePickerPutsImagesInTheText(t *testing.T) {
	a := &App{agent: newUITestAgent(nil), editor: NewEditor()}
	root := t.TempDir()
	a.agent.Workspace().RootPath = root
	for name, data := range map[string][]byte{"logo.png": testPNG(t), "main.go": []byte("package main")} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := []fileMatch{{Path: "logo.png"}, {Path: "main.go"}}
	pasted := &harness.File{Data: "pasted"}

	a.editor.SetText("compare")
	a.editor.InsertImage(pasted)
	a.editor.Insert("with")
	a.applyContextSelection(contextImageIDs(a.editor.Images(), files), files, []string{"image:0", contextFileID("logo.png"), contextFileID("main.go")})
	if got := a.editor.Text(); got != "compare [Image 1] with [Image 2 · logo.png] " || !slices.Equal(a.pendingFiles, []string{"main.go"}) {
		t.Fatalf("text %q, files %v", got, a.pendingFiles)
	}

	// The picker shows both as selected. Leaving them out removes them.
	images := contextImageIDs(a.editor.Images(), files)
	if want := []string{"image:0", contextFileID("logo.png")}; !slices.Equal(images, want) {
		t.Fatalf("picker IDs = %v, want %v", images, want)
	}
	a.applyContextSelection(images, files, images)
	if len(a.editor.Images()) != 2 || len(a.pendingFiles) != 0 {
		t.Fatalf("%d images, files %v", len(a.editor.Images()), a.pendingFiles)
	}
	a.applyContextSelection(images, files, images[1:])
	if got := a.editor.Text(); got != "compare  with [Image 1 · logo.png] " {
		t.Fatalf("text = %q", got)
	}
}
