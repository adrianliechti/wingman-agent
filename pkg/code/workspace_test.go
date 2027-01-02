package code

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v6"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/lsp"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/skill"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestWarmUpCreatesLSPManagerOutsideGitRepository(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)

	w, err := NewWorkspace(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	w.WarmUp()
	if w.LanguageService() == nil {
		t.Fatal("language service was not created")
	}
}

func TestWorkspaceRefreshSkillsPreservesPrecedence(t *testing.T) {
	home := testenv.UserHome(t)
	testenv.WingmanHome(t)

	personalDir := filepath.Join(home, ".agents", "skills", "speckit-specify")
	if err := os.MkdirAll(personalDir, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(personalDir, "SKILL.md"), `---
name: speckit-specify
description: Personal specification workflow
---
Use the personal workflow.`)

	workDir := t.TempDir()
	ws, err := NewWorkspace(vfs.Host, workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	checkPrompt := func() {
		t.Helper()
		if got, want := ws.SkillsPrompt(), skill.FormatForPrompt(ws.Skills()); got != want {
			t.Fatalf("cached skill prompt = %q, want %q", got, want)
		}
	}
	checkPrompt()
	initial := skill.FindSkill("speckit-specify", ws.Skills())
	if initial == nil || initial.Description != "Personal specification workflow" {
		t.Fatalf("initial skill = %#v", initial)
	}

	projectDir := filepath.Join(workDir, ".agents", "skills", "speckit-specify")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(projectDir, "SKILL.md"), `---
name: speckit-specify
description: Project specification workflow
metadata:
  source: project
---
Use the project workflow.`)
	if !ws.RefreshSkills() {
		t.Fatal("RefreshSkills reported no project addition")
	}
	checkPrompt()

	project := skill.FindSkill("speckit-specify", ws.Skills())
	if project == nil || project.Description != "Project specification workflow" {
		t.Fatalf("project skill = %#v", project)
	}

	snapshot := ws.Skills()
	projectInSnapshot := skill.FindSkill("speckit-specify", snapshot)
	projectInSnapshot.Description = "mutated snapshot"
	projectInSnapshot.Metadata["source"] = "mutated snapshot"
	if current := skill.FindSkill("speckit-specify", ws.Skills()); current.Description != "Project specification workflow" {
		t.Fatalf("snapshot mutation changed catalog: %#v", current)
	}
	if current := skill.FindSkill("speckit-specify", ws.Skills()); current.Metadata["source"] != "project" {
		t.Fatalf("snapshot metadata mutation changed catalog: %#v", current.Metadata)
	}

	mustWrite(t, filepath.Join(projectDir, "SKILL.md"), `---
name: speckit-specify
description: Updated project specification workflow
---
Use the updated project workflow.`)
	if !ws.RefreshSkills() {
		t.Fatal("RefreshSkills reported no metadata update")
	}
	checkPrompt()
	if current := skill.FindSkill("speckit-specify", ws.Skills()); current == nil || current.Description != "Updated project specification workflow" {
		t.Fatalf("updated skill = %#v", current)
	}

	if err := os.RemoveAll(projectDir); err != nil {
		t.Fatal(err)
	}
	if !ws.RefreshSkills() {
		t.Fatal("RefreshSkills reported no project removal")
	}
	checkPrompt()
	restored := skill.FindSkill("speckit-specify", ws.Skills())
	if restored == nil || restored.Description != "Personal specification workflow" {
		t.Fatalf("restored skill = %#v", restored)
	}
	if ws.RefreshSkills() {
		t.Fatal("unchanged catalog reported a refresh")
	}
}

func TestWorkspaceSkillsSnapshotIsSafeDuringRefresh(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)

	workDir := t.TempDir()
	skillDir := filepath.Join(workDir, ".agents", "skills", "speckit-plan")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(skillDir, "SKILL.md"), `---
name: speckit-plan
description: Build an implementation plan
---
Build the plan.`)

	ws, err := NewWorkspace(vfs.Host, workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 100 {
				skills := ws.Skills()
				_ = ws.SkillsPrompt()
				_ = skill.FindSkill("speckit-plan", skills)
			}
		})
	}
	for range 25 {
		ws.RefreshSkills()
	}
	readers.Wait()
}

func TestNewWorkspaceNormalizesRelativeRoot(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)

	parent := t.TempDir()
	workDir := filepath.Join(parent, "project")
	if err := os.Mkdir(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(parent)

	w, err := NewWorkspace(vfs.Host, "project")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	if w.RootPath != workDir {
		t.Fatalf("RootPath = %q, want %q", w.RootPath, workDir)
	}
	if got, want := projectKey(vfs.Host, "project"), projectKey(vfs.Host, workDir); got != want {
		t.Fatalf("relative project key = %q, want %q", got, want)
	}
}

func TestWingmanHomeOwnsPersonalWorkspaceState(t *testing.T) {
	home := testenv.WingmanHome(t)
	workDir := t.TempDir()
	agentsPath, err := agentsConfigPath()
	if err != nil {
		t.Fatal(err)
	}

	projectDir := filepath.Join(home, "projects", projectKey(vfs.Host, workDir))
	tests := map[string]struct {
		got  string
		want string
	}{
		"agents config":     {agentsPath, filepath.Join(home, "agents.json")},
		"global MCP config": {globalMCPConfigPath(vfs.Host), filepath.Join(home, "mcp.json")},
		"project state":     {ProjectStateDir(workDir), projectDir},
		"memory":            {filepath.Join(ProjectStateDir(workDir), "memory"), filepath.Join(projectDir, "memory")},
		"project plugins":   {filepath.Join(ProjectStateDir(workDir), "plugin-data"), filepath.Join(projectDir, "plugin-data")},
		"personal plugins":  {personalPluginDataDir(vfs.Host), filepath.Join(home, "plugin-data")},
		"sessions":          {SessionsDir(workDir), filepath.Join(projectDir, "sessions")},
	}

	for name, test := range tests {
		if test.got != test.want {
			t.Errorf("%s path = %q, want %q", name, test.got, test.want)
		}
	}
}

func TestWorkspaceRefreshesMCPToolsAfterListChanged(t *testing.T) {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	addTestMCPTool(server, "first")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}

	manager := mcp.NewManager(&mcp.Config{Servers: map[string]mcp.ServerConfig{}})
	manager.AddSession("dynamic", clientSession)
	w := &Workspace{MCP: manager}
	defer w.Close()

	if err := w.InitMCP(ctx); err != nil {
		t.Fatal(err)
	}

	initial, _ := w.ManagedTools()
	if got := mcpToolNames(initial); !slices.Equal(got, []string{"dynamic_first"}) {
		t.Fatalf("initial MCP tools = %v", got)
	}

	addTestMCPTool(server, "second")
	w.scheduleMCPToolRefresh(context.Background(), manager, "dynamic")
	waitForMCPToolNames(t, w, "dynamic_first", "dynamic_second")

	if got := mcpToolNames(initial); !slices.Equal(got, []string{"dynamic_first"}) {
		t.Fatalf("captured tool snapshot changed in place: %v", got)
	}

	server.RemoveTools("first")
	w.scheduleMCPToolRefresh(context.Background(), manager, "dynamic")
	waitForMCPToolNames(t, w, "dynamic_second")
}

func addTestMCPTool(server *sdkmcp.Server, name string) {
	sdkmcp.AddTool(server, &sdkmcp.Tool{Name: name},
		func(context.Context, *sdkmcp.CallToolRequest, struct{}) (*sdkmcp.CallToolResult, any, error) {
			return &sdkmcp.CallToolResult{}, nil, nil
		})
}

func mcpToolNames(tools []tool.Tool) []string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	return names
}

func waitForMCPToolNames(t *testing.T, w *Workspace, want ...string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		tools, _ := w.ManagedTools()
		got := mcpToolNames(tools)
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("MCP tools = %v, want %v", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLanguageSyncPassesThroughWithoutLanguageService(t *testing.T) {
	w := &Workspace{RootPath: t.TempDir()}

	execute := func(ctx context.Context, args map[string]any) (tool.Result, error) {
		return tool.Result{Content: tool.TextContent("diff output"), Metadata: map[string]any{
			tool.FileChangesMetadata: []tool.FileChange{{Path: "main.go", AfterExists: true}},
		}}, nil
	}
	for _, tl := range w.WithLanguageSync([]tool.Tool{{Name: "edit", Execute: execute}, {Name: "note"}}) {
		if tl.Execute == nil {
			continue
		}
		out, err := tl.Execute(context.Background(), nil)
		if err != nil || out.Content.Text() != "diff output" {
			t.Fatalf("%s = %q, %v; want the result unchanged", tl.Name, out.Content.Text(), err)
		}
	}
}

func TestLanguageFileChangesNameEveryAffectedPath(t *testing.T) {
	root := t.TempDir()
	w := &Workspace{RootPath: root}
	outside := filepath.Join(t.TempDir(), "other.go")

	got := w.languageFileChanges([]tool.FileChange{
		{Path: "new.go", AfterExists: true},
		{Path: "edited.go", BeforeExists: true, AfterExists: true},
		{Path: "gone.go", BeforeExists: true},
		{Path: "to.go", MovedFrom: "from.go", BeforeExists: true, AfterExists: true},
		{Path: outside, BeforeExists: true, AfterExists: true},
	})
	want := []lsp.FileChange{
		{Path: filepath.Join(root, "new.go"), Type: lsp.FileChangeTypeCreated},
		{Path: filepath.Join(root, "edited.go"), Type: lsp.FileChangeTypeChanged},
		{Path: filepath.Join(root, "gone.go"), Type: lsp.FileChangeTypeDeleted},
		{Path: filepath.Join(root, "from.go"), Type: lsp.FileChangeTypeDeleted},
		{Path: filepath.Join(root, "to.go"), Type: lsp.FileChangeTypeCreated},
		{Path: outside, Type: lsp.FileChangeTypeChanged},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("changes = %+v, want %+v", got, want)
	}
}

func TestProtectedLSPCallDoesNotHoldWorkspaceStateLock(t *testing.T) {
	w := &Workspace{}
	started := make(chan struct{})
	release := make(chan struct{})
	tools := w.protectLSPTools([]tool.Tool{{
		Name: "lsp",
		Execute: func(context.Context, map[string]any) (tool.Result, error) {
			close(started)
			<-release
			return tool.Text("ok"), nil
		},
	}})

	executed := make(chan struct{})
	go func() {
		_, _ = tools[0].Execute(context.Background(), nil)
		close(executed)
	}()
	<-started

	closed := make(chan struct{})
	go func() {
		w.Close()
		close(closed)
	}()

	// Close waits for the LSP call, but it waits on the dedicated lifecycle
	// lock. Unrelated workspace readers must remain available meanwhile.
	read := make(chan struct{})
	go func() {
		w.mu.RLock()
		//lint:ignore SA2001 the read lock is only taken to show it is available
		w.mu.RUnlock()
		close(read)
	}()
	select {
	case <-read:
	case <-time.After(time.Second):
		t.Fatal("workspace state read blocked behind LSP shutdown")
	}
	select {
	case <-closed:
		t.Fatal("workspace closed while an LSP call was active")
	default:
	}

	close(release)
	select {
	case <-executed:
	case <-time.After(time.Second):
		t.Fatal("LSP call did not finish")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("workspace close did not resume")
	}
}

func initRepo(t *testing.T, dir string) {
	t.Helper()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "worktrees"), 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
}

func initWorktree(t *testing.T, mainRoot, worktreeRoot, name string) {
	t.Helper()
	if err := os.MkdirAll(worktreeRoot, 0755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	worktreeGitdir := filepath.Join(mainRoot, ".git", "worktrees", name)
	if err := os.MkdirAll(worktreeGitdir, 0755); err != nil {
		t.Fatalf("mkdir worktree gitdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(worktreeRoot, ".git"), []byte("gitdir: "+worktreeGitdir+"\n"), 0644); err != nil {
		t.Fatalf("write .git file: %v", err)
	}

	if err := os.WriteFile(filepath.Join(worktreeGitdir, "commondir"), []byte("../..\n"), 0644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}
}

func TestFindCanonicalGitRoot_NoGit(t *testing.T) {
	dir := t.TempDir()
	if got := findCanonicalGitRoot(vfs.Host, dir); got != "" {
		t.Errorf("expected empty for non-git dir, got %q", got)
	}
}

func TestFindCanonicalGitRoot_PlainRepo(t *testing.T) {
	dir := t.TempDir()
	initRepo(t, dir)

	if got := findCanonicalGitRoot(vfs.Host, dir); got != filepath.Clean(dir) {
		t.Errorf("expected %q, got %q", dir, got)
	}
}

func TestFindCanonicalGitRoot_RepoSubdir(t *testing.T) {
	dir := t.TempDir()
	initRepo(t, dir)
	sub := filepath.Join(dir, "internal", "foo")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if got := findCanonicalGitRoot(vfs.Host, sub); got != filepath.Clean(dir) {
		t.Errorf("expected %q, got %q", dir, got)
	}
}

func TestFindCanonicalGitRoot_WorktreeResolvesToMain(t *testing.T) {
	parent := t.TempDir()
	mainRoot := filepath.Join(parent, "repo")
	worktree := filepath.Join(parent, "worktree-feature")

	if err := os.MkdirAll(mainRoot, 0755); err != nil {
		t.Fatalf("mkdir main: %v", err)
	}
	initRepo(t, mainRoot)
	initWorktree(t, mainRoot, worktree, "feature")

	got := findCanonicalGitRoot(vfs.Host, worktree)
	if got != filepath.Clean(mainRoot) {
		t.Errorf("expected worktree to resolve to main %q, got %q", mainRoot, got)
	}
}

func TestFindCanonicalGitRoot_WorktreeFallbackWithoutCommondir(t *testing.T) {
	parent := t.TempDir()
	mainRoot := filepath.Join(parent, "repo")
	worktree := filepath.Join(parent, "worktree-feature")

	if err := os.MkdirAll(mainRoot, 0755); err != nil {
		t.Fatalf("mkdir main: %v", err)
	}
	initRepo(t, mainRoot)
	initWorktree(t, mainRoot, worktree, "feature")

	if err := os.Remove(filepath.Join(mainRoot, ".git", "worktrees", "feature", "commondir")); err != nil {
		t.Fatalf("remove commondir: %v", err)
	}

	got := findCanonicalGitRoot(vfs.Host, worktree)
	if got != filepath.Clean(mainRoot) {
		t.Errorf("expected fallback to resolve to main %q, got %q", mainRoot, got)
	}
}

func TestFindCanonicalGitRoot_GitFileWithoutWorktreeIsItsOwnRoot(t *testing.T) {
	parent := t.TempDir()
	initRepo(t, parent)
	submodule := filepath.Join(parent, "sub")
	if err := os.MkdirAll(filepath.Join(submodule, "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(parent, ".git", "modules", "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(submodule, ".git"), "gitdir: ../.git/modules/sub\n")
	if got := findCanonicalGitRoot(vfs.Host, filepath.Join(submodule, "pkg")); got != filepath.Clean(submodule) {
		t.Errorf("submodule resolved to %q, want %q", got, submodule)
	}

	separate := t.TempDir()
	if err := os.MkdirAll(filepath.Join(separate, "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(separate, ".git"), "gitdir: "+filepath.Join(t.TempDir(), "repo.git")+"\n")
	if got := findCanonicalGitRoot(vfs.Host, filepath.Join(separate, "pkg")); got != filepath.Clean(separate) {
		t.Errorf("separate git dir resolved to %q, want %q", got, separate)
	}
}

func TestProjectKey_WorktreesShareKey(t *testing.T) {
	parent := t.TempDir()
	mainRoot := filepath.Join(parent, "repo")
	worktree := filepath.Join(parent, "worktree-feature")

	if err := os.MkdirAll(mainRoot, 0755); err != nil {
		t.Fatalf("mkdir main: %v", err)
	}
	initRepo(t, mainRoot)
	initWorktree(t, mainRoot, worktree, "feature")

	mainKey := projectKey(vfs.Host, mainRoot)
	worktreeKey := projectKey(vfs.Host, worktree)
	subKey := projectKey(vfs.Host, filepath.Join(mainRoot, "src"))

	if mainKey != worktreeKey {
		t.Errorf("main and worktree should share key: main=%q worktree=%q", mainKey, worktreeKey)
	}
	if mainKey != subKey {

		if _, err := os.Stat(filepath.Join(mainRoot, "src")); err == nil {
			t.Errorf("subdir should share key with main: main=%q sub=%q", mainKey, subKey)
		}
	}
}

func TestMemoryContent_AutoIndex(t *testing.T) {
	dir := t.TempDir()

	mustWrite(t, filepath.Join(dir, "feedback_testing.md"), `---
name: feedback_testing
description: no DB mocks; real DB only
type: feedback
---

Integration tests must hit a real database.
`)

	mustWrite(t, filepath.Join(dir, "preferences.md"), "# User Preferences\n\n- Likes pi\n")

	mustWrite(t, filepath.Join(dir, "note.md"), "Just a one-liner about something.\n")

	mustWrite(t, filepath.Join(dir, "typed_only.md"), `---
name: typed_only
type: project
---

# Migrate auth middleware
`)

	mustWrite(t, filepath.Join(dir, "über_setup.md"), "---\ndescription: unicode title stays intact\n---\n\nbody\n")

	mustWrite(t, filepath.Join(dir, "notes.txt"), "ignore me\n")

	if err := os.MkdirAll(filepath.Join(dir, "subdir"), 0755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	mustWrite(t, filepath.Join(dir, "subdir", "nested.md"), "# Nested\n")

	w := &Workspace{MemoryPath: dir}
	content := w.MemoryContent()

	wantLines := []string{
		"- [Feedback testing](feedback_testing.md) — no DB mocks; real DB only",
		"- [Note](note.md) — Just a one-liner about something.",
		"- [Preferences](preferences.md) — User Preferences",
		"- [Typed only](typed_only.md) — Migrate auth middleware",
		"- [Über setup](über_setup.md) — unicode title stays intact",
	}
	for _, want := range wantLines {
		if !strings.Contains(content, want) {
			t.Errorf("expected line %q in index, got:\n%s", want, content)
		}
	}

	if strings.Contains(content, "notes.txt") {
		t.Errorf("non-md file leaked into index:\n%s", content)
	}
	if strings.Contains(content, "subdir") || strings.Contains(content, "nested") {
		t.Errorf("subdir entry leaked into index:\n%s", content)
	}
}

func TestMemoryContent_NewestFirst(t *testing.T) {
	dir := t.TempDir()

	base := time.Now().Add(-time.Hour)
	for i, name := range []string{"project_oldest.md", "feedback_middle.md", "user_newest.md"} {
		path := filepath.Join(dir, name)
		mustWrite(t, path, "---\ndescription: hook "+name+"\n---\n\nbody\n")
		stamp := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
	}

	w := &Workspace{MemoryPath: dir}
	got := w.MemoryContent()

	want := []string{
		"- [User newest](user_newest.md) — hook user_newest.md",
		"- [Feedback middle](feedback_middle.md) — hook feedback_middle.md",
		"- [Project oldest](project_oldest.md) — hook project_oldest.md",
	}
	if got != strings.Join(want, "\n") {
		t.Errorf("expected newest-first index:\n%s\ngot:\n%s", strings.Join(want, "\n"), got)
	}
}

func TestMemoryContent_CacheInvalidatesOnFileChange(t *testing.T) {
	dir := t.TempDir()
	w := &Workspace{MemoryPath: dir}

	if got := w.MemoryContent(); got != "" {
		t.Errorf("expected empty index for empty dir, got %q", got)
	}

	mustWrite(t, filepath.Join(dir, "a.md"), "---\ndescription: first\n---\n\nbody\n")
	if got := w.MemoryContent(); !strings.Contains(got, "[A](a.md) — first") {
		t.Errorf("expected new file picked up, got %q", got)
	}

	future := time.Now().Add(2 * time.Second)
	mustWrite(t, filepath.Join(dir, "a.md"), "---\ndescription: second\n---\n\nbody\n")
	if err := os.Chtimes(filepath.Join(dir, "a.md"), future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if got := w.MemoryContent(); !strings.Contains(got, "[A](a.md) — second") {
		t.Errorf("expected updated description, got %q", got)
	}

	if err := os.Remove(filepath.Join(dir, "a.md")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := w.MemoryContent(); got != "" {
		t.Errorf("expected empty index after removal, got %q", got)
	}
}

func TestExtractMemoryHookSkipsEmptyFrontmatter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "note.md")
	mustWrite(t, path, "---\n---\n# Heading\n")
	if got := extractMemoryHook(vfs.Host, path); got != "Heading" {
		t.Errorf("hook = %q, want %q", got, "Heading")
	}
}

func TestLoadBundledSkillsIncludesCoreWorkflows(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	skills, systemRoot, err := loadBundledSkills(vfs.Host)
	if err != nil {
		t.Fatalf("loadBundledSkills: %v", err)
	}
	if want := filepath.Join(home, "skills", ".system"); systemRoot != want {
		t.Fatalf("system skills root = %q, want %q", systemRoot, want)
	}
	if marker, err := os.ReadFile(filepath.Join(systemRoot, bundledSkillsMarkerFile)); err != nil || strings.TrimSpace(string(marker)) == "" {
		t.Fatalf("system skills marker = %q, %v", marker, err)
	}

	resources := map[string][]string{
		"review":        {"references/security.md", "references/triage.md", "references/remediation.md"},
		"skill-creator": {"assets/.gitignore", "assets/SKILL.template.md", "references/skill-format.md"},
	}
	names := make(map[string]bool, len(skills))
	for _, sk := range skills {
		names[sk.Name] = true
		if !sk.Bundled {
			t.Errorf("skill %q should be marked bundled", sk.Name)
		}
		if strings.TrimSpace(sk.Content) == "" {
			t.Errorf("skill %q has empty content", sk.Name)
		}
		switch sk.Name {
		case "design", "review", "simplify":
			if !strings.Contains(sk.Content, "$ARGUMENTS") {
				t.Errorf("argument-taking skill %q does not expose Claude-compatible $ARGUMENTS", sk.Name)
			}
		}
		if !strings.HasPrefix(sk.Location, systemRoot+string(filepath.Separator)) {
			t.Errorf("skill %q location %q is outside managed system skills", sk.Name, sk.Location)
		}
		for _, resource := range resources[sk.Name] {
			want, err := bundledFS.ReadFile("skills/" + sk.Name + "/" + resource)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(sk.Location, filepath.FromSlash(resource)))
			if err != nil || string(got) != string(want) {
				t.Errorf("skill %q resource %q differs from bundle: %v", sk.Name, resource, err)
			}
		}
	}

	prompt := skill.FormatForPrompt(skills)
	if strings.Count(prompt, "<skill>") != 1 || !strings.Contains(prompt, "<name>skill-creator</name>") {
		t.Fatalf("unexpected built-in prompt: %s", prompt)
	}
	wantNames := []string{"design", "init", "review", "skill-creator", "simplify"}
	if len(skills) != len(wantNames) {
		t.Errorf("loaded %d bundled skills, want %d; got %v", len(skills), len(wantNames), names)
	}
	for _, name := range wantNames {
		if !names[name] {
			t.Errorf("bundled skill %q was not loaded; got %v", name, names)
		}
	}
	for _, command := range []string{"/skill-creator", "$skill-creator"} {
		calls := skill.Invocations(command+" build a checklist", skills)
		if len(calls) != 1 || calls[0].Skill.Name != "skill-creator" {
			t.Fatalf("%s did not resolve to the bundled skill creator", command)
		}
		block, err := calls[0].Instructions(t.TempDir())
		if err != nil || !strings.Contains(block, "assets/SKILL.template.md") || !strings.Contains(block, "build a checklist") {
			t.Errorf("%s did not attach the template reference and arguments, error = %v", command, err)
		}
	}
}

func TestLoadBundledSkillsRefreshesMismatchedSystemSnapshot(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	systemRoot := filepath.Join(home, "skills", ".system")
	removed := []string{"commit", "pull-request", "threat-model", "security-review"}
	for _, name := range removed {
		dir := filepath.Join(systemRoot, name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(dir, "SKILL.md"), "stale")
	}
	if err := os.MkdirAll(filepath.Join(systemRoot, "simplify"), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(systemRoot, "simplify", "SKILL.md"), "tampered")
	mustWrite(t, filepath.Join(systemRoot, bundledSkillsMarkerFile), "old-fingerprint")

	_, gotRoot, err := loadBundledSkills(vfs.Host)
	if err != nil {
		t.Fatal(err)
	}
	if gotRoot != systemRoot {
		t.Fatalf("system skills root = %q, want %q", gotRoot, systemRoot)
	}
	for _, name := range removed {
		if _, err := os.Stat(filepath.Join(systemRoot, name)); !os.IsNotExist(err) {
			t.Fatalf("stale system skill %s survived refresh: %v", name, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(systemRoot, "simplify", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "tampered" || !strings.Contains(string(data), "name: simplify") {
		t.Fatalf("embedded system skill was not restored: %q", data)
	}
	marker, err := os.ReadFile(filepath.Join(systemRoot, bundledSkillsMarkerFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(marker)) == "old-fingerprint" {
		t.Fatal("system skills marker was not refreshed")
	}
}

func TestLoadBundledSkillsReusesMatchingSystemSnapshot(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	_, systemRoot, err := loadBundledSkills(vfs.Host)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(systemRoot, "sentinel")
	mustWrite(t, sentinel, "keep")

	if _, _, err := loadBundledSkills(vfs.Host); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
		t.Fatalf("matching system snapshot was unnecessarily replaced: %q, %v", data, err)
	}
}

type failingSkillsInstall struct {
	vfs.System
	destination string
}

func (f failingSkillsInstall) Rename(from, to string) error {
	if to == f.destination && !strings.HasSuffix(from, "-previous") {
		return fs.ErrPermission
	}
	return f.System.Rename(from, to)
}

func TestInstallBundledSkillsRollsBackFailedSwap(t *testing.T) {
	destination := filepath.FromSlash("/home/test/skills/.system")
	files := failingSkillsInstall{vfs.NewMemory(), destination}
	marker := filepath.Join(destination, bundledSkillsMarkerFile)
	if err := vfs.WriteFile(files, marker, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	source := fstest.MapFS{"SKILL.md": {Data: []byte("updated")}}
	if err := installBundledSkills(files, source, destination, "new"); err == nil {
		t.Fatal("installation succeeded despite failed rename")
	}
	if !bundledSkillsInstalled(files, destination, "old") {
		t.Fatal("failed installation lost the previous snapshot")
	}
}

func TestInstallBundledSkillsToleratesConcurrentInstallers(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	source, err := fs.Sub(bundledFS, "skills")
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := bundledSkillsFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(home, "skills", ".system")
	if err := os.MkdirAll(destination, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(destination, bundledSkillsMarkerFile), "old-fingerprint")

	// Calling the installer directly bypasses the in-process mutex, like separate processes do.
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for range cap(errs) {
		wg.Go(func() { errs <- installBundledSkills(vfs.Host, source, destination, fingerprint) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if !bundledSkillsInstalled(vfs.Host, destination, fingerprint) {
		t.Fatal("system skills snapshot was not installed")
	}
	if _, err := os.Stat(filepath.Join(destination, "simplify", "SKILL.md")); err != nil {
		t.Fatalf("installed snapshot is incomplete: %v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".skills-system-") {
			t.Fatalf("staging directory left behind: %s", entry.Name())
		}
	}
}

func TestSystemSkillsSurviveWorkspaceScratchCleanup(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	ws, err := NewWorkspace(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workflow := skill.FindSkill("simplify", ws.Skills())
	if workflow == nil {
		ws.Close()
		t.Fatal("simplify system skill was not loaded")
	}
	skillFile := filepath.Join(workflow.Location, "SKILL.md")
	scratch := ws.ScratchPath
	ws.Close()

	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("scratch directory survived workspace close: %v", err)
	}
	if _, err := os.Stat(skillFile); err != nil {
		t.Fatalf("system skill was removed with scratch: %v", err)
	}
}

func TestPersonalSkillOverridesManagedBundledSnapshot(t *testing.T) {
	testenv.UserHome(t)
	home := testenv.WingmanHome(t)
	personalDir := filepath.Join(home, "skills", "skill-creator")
	if err := os.MkdirAll(personalDir, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(personalDir, "SKILL.md"), `---
name: skill-creator
description: Personal override
---
Use the personal workflow.`)

	bundled, systemRoot, err := loadBundledSkills(vfs.Host)
	if err != nil {
		t.Fatalf("loadBundledSkills: %v", err)
	}
	personal, err := skill.DiscoverPersonal()
	if err != nil {
		t.Fatalf("DiscoverPersonal: %v", err)
	}
	merged := skill.Merge(bundled, personal)
	override := skill.FindSkill("skill-creator", merged)
	if override == nil || override.Bundled || override.Description != "Personal override" {
		t.Fatalf("personal override was not selected: %#v", override)
	}
	for _, sk := range personal {
		if strings.HasPrefix(sk.Location, systemRoot+string(filepath.Separator)) {
			t.Fatalf("system skill was rediscovered as personal: %#v", sk)
		}
	}
}

func TestNewWorkspaceLoadsPluginComponents(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)

	work := t.TempDir()

	pluginDir := filepath.Join(work, ".wingman", "plugins", "reports")
	if err := os.MkdirAll(filepath.Join(pluginDir, "skills", "summarize"), 0755); err != nil {
		t.Fatal(err)
	}

	mustWrite(t, filepath.Join(pluginDir, "plugin.json"), `{
  "$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json",
  "name": "reports"
}`)
	mustWrite(t, filepath.Join(pluginDir, "skills", "summarize", "SKILL.md"), `---
name: summarize
description: Summarize a report
---
Summarize it.`)
	mustWrite(t, filepath.Join(pluginDir, "mcp.json"), `{
  "$schema": "https://agent-plugins.org/schemas/1.0.0/mcp.schema.json",
  "mcpServers": {
    "reporting": {"type": "streamable-http", "url": "https://reports.example/mcp"}
  }
}`)

	ws, err := NewWorkspace(vfs.Host, work)
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	defer ws.Close()

	if len(ws.Plugins) != 1 || ws.Plugins[0].Name != "reports" {
		t.Fatalf("plugins = %#v", ws.Plugins)
	}

	skills := ws.Skills()
	summarize := skill.FindSkill("summarize", skills)
	if summarize == nil || summarize.Plugin != "reports" {
		t.Fatalf("plugin skill was not merged: %#v", summarize)
	}

	if skill.FindSkill("reports:summarize", skills) == nil {
		t.Fatalf("qualified plugin skill is not resolvable")
	}

	if ws.MCP == nil {
		t.Fatalf("plugin MCP server did not create a manager")
	}

	if server, ok := ws.MCP.Servers["reporting"]; !ok || server.URL != "https://reports.example/mcp" {
		t.Fatalf("servers = %#v", ws.MCP.Servers)
	}

	prompt := skill.FormatForPrompt(skills)
	if !strings.Contains(prompt, "<name>reports:summarize</name>") {
		t.Fatalf("plugin skill is not advertised to the model:\n%s", prompt)
	}
	if !strings.Contains(prompt, filepath.ToSlash(summarize.Location)+"/SKILL.md") {
		t.Fatalf("plugin skill location is not advertised:\n%s", prompt)
	}
	if !filepath.IsAbs(summarize.Location) {
		t.Fatalf("plugin skill location %q must be absolute so the file tools can read it", summarize.Location)
	}
}

func TestNewWorkspaceProjectConfigOverridesPluginServer(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)

	work := t.TempDir()

	pluginDir := filepath.Join(work, ".wingman", "plugins", "reports")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}

	mustWrite(t, filepath.Join(pluginDir, "plugin.json"), `{
  "$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json",
  "name": "reports"
}`)
	mustWrite(t, filepath.Join(pluginDir, "mcp.json"), `{
  "$schema": "https://agent-plugins.org/schemas/1.0.0/mcp.schema.json",
  "mcpServers": {
    "reporting": {"type": "streamable-http", "url": "https://plugin.example/mcp"}
  }
}`)
	mustWrite(t, filepath.Join(work, "mcp.json"), `{
  "mcpServers": {
    "reporting": {"url": "https://project.example/mcp"}
  }
}`)

	ws, err := NewWorkspace(vfs.Host, work)
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	defer ws.Close()

	if server := ws.MCP.Servers["reporting"]; server.URL != "https://project.example/mcp" {
		t.Fatalf("server = %#v, want the project config to win", server)
	}
}

func TestNewWorkspaceDedupesPluginServerMatchingProjectConfig(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)

	work := t.TempDir()

	pluginDir := filepath.Join(work, ".wingman", "plugins", "reports")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}

	mustWrite(t, filepath.Join(pluginDir, "plugin.json"), `{
  "$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json",
  "name": "reports"
}`)
	mustWrite(t, filepath.Join(pluginDir, "mcp.json"), `{
  "$schema": "https://agent-plugins.org/schemas/1.0.0/mcp.schema.json",
  "mcpServers": {
    "from-plugin": {"type": "streamable-http", "url": "https://same.example/mcp"}
  }
}`)
	mustWrite(t, filepath.Join(work, "mcp.json"), `{
  "mcpServers": {
    "from-project": {"url": "https://same.example/mcp"}
  }
}`)

	ws, err := NewWorkspace(vfs.Host, work)
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	defer ws.Close()

	if len(ws.MCP.Servers) != 1 {
		t.Fatalf("servers = %#v, want the duplicate endpoint collapsed", ws.MCP.Servers)
	}

	if _, ok := ws.MCP.Servers["from-project"]; !ok {
		t.Fatalf("servers = %#v, want the configured name kept", ws.MCP.Servers)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestProjectKey_NonGitDirUsesRawPath(t *testing.T) {
	dir := t.TempDir()
	key := projectKey(vfs.Host, dir)

	if key == "" {
		t.Fatal("expected non-empty key")
	}
	if strings.ContainsRune(key, filepath.Separator) {
		t.Errorf("expected no path separators in key, got %q", key)
	}
	if key != strings.ToLower(key) {
		t.Errorf("expected lowercased key, got %q", key)
	}
}

func TestVirtualProjectStateSeparatesDistinctPaths(t *testing.T) {
	files := vfs.NewMemory()
	projects, err := layout.WingmanPathIn(files, "projects")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, dir := range []string{"/", "/a/b", "/a_b", "/A/B", "/root"} {
		state := projectStateDir(files, filepath.FromSlash(dir))
		if filepath.Dir(state) != projects {
			t.Errorf("%q has no project directory of its own: %q", dir, state)
		}
		if other, ok := seen[state]; ok {
			t.Errorf("%q and %q share state at %q", dir, other, state)
		}
		seen[state] = dir
	}
}

func TestIsGitRepoDiscoversParent(t *testing.T) {
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, false); err != nil {
		t.Fatal(err)
	}
	subdir := filepath.Join(dir, "nested", "workspace")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if !isGitRepo(vfs.Host, subdir) {
		t.Fatal("repository subdirectory was not detected")
	}
}

func TestEditDiagnosticsShareOneBudget(t *testing.T) {
	files := make([]tool.FileChange, 20)
	for i := range files {
		files[i].Path = fmt.Sprintf("file-%02d", i)
	}
	check := func(change tool.FileChange) string { return change.Path + strings.Repeat("日", 10) }
	got := collectEditDiagnostics(t.Context(), files, tool.MaxInlineResultBytes, check)
	if strings.Count(got, "file-") != len(files) || !strings.HasSuffix(got, check(files[19])) {
		t.Fatalf("missing or unordered diagnostics: %q", got)
	}
	got = collectEditDiagnostics(t.Context(), files, 201, check)
	if len(got) > 201 || !utf8.ValidString(got) || !strings.Contains(got, "omitted") {
		t.Fatalf("oversized diagnostics: %q", got)
	}
}

func TestNewWorkspaceClosesTheSessionsOfEarlierVersions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits")
	}
	home := testenv.WingmanHome(t)
	projects := filepath.Join(home, "projects")
	if err := os.MkdirAll(projects, 0755); err != nil {
		t.Fatal(err)
	}
	w, err := NewWorkspace(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if info, err := os.Stat(projects); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("projects = %v, %v", info, err)
	}
}

// The same path on the computer must not stand in for a workspace elsewhere.
func TestChangesInMemory(t *testing.T) {
	t.Setenv("WINGMAN_HOME", t.TempDir())
	dir := t.TempDir()
	testenv.InitRepository(t, dir)
	fsys := vfs.NewMemory()
	if err := vfs.WriteFile(fsys, filepath.Join(dir, "file"), []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(fsys, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.WarmUp()
	if ws.IsGitRepo() || ws.HasChanges() {
		t.Fatal("found the repository of the computer")
	}
	if err := ws.GitInit(); err != nil {
		t.Fatal(err)
	}
	diffs, err := ws.Diffs(t.Context())
	if err != nil || len(diffs) != 1 || diffs[0].Path != "file" {
		t.Errorf("changes = %+v, %v", diffs, err)
	}
	if info, err := fsys.Stat(filepath.Join(dir, ".git", "HEAD")); err != nil || info.IsDir() {
		t.Errorf("repository in memory = %v, %v", info, err)
	}
}
