package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func fakeExecutable(t *testing.T, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("test executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func registrationIDs(registrations []Registration) []string {
	ids := make([]string, 0, len(registrations))
	for _, registration := range registrations {
		ids = append(ids, registration.ID)
	}
	return ids
}

func isolateHomes(t *testing.T) (string, string) {
	t.Helper()
	return testenv.UserHome(t), testenv.WingmanHome(t)
}

func TestNativeAdapterRequiresHostWorkspace(t *testing.T) {
	t.Setenv("WINGMAN_ADAPTER_TEST", "value")
	dir := t.TempDir()
	started := errors.New("adapter started")
	r := inProcess("test", "test", func(_ context.Context, cwd string, env []string) (inProcessAgent, error) {
		if cwd != dir || !slices.Contains(env, "WINGMAN_ADAPTER_TEST=value") {
			t.Error("adapter did not receive the workspace directory and host environment")
		}
		return nil, started
	})
	files := vfs.NewMemory()
	if err := vfs.MkdirAll(files, dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		files vfs.System
		want  error
	}{{files, errors.ErrUnsupported}, {vfs.Host, started}} {
		root, err := vfs.OpenRoot(tc.files, dir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.Constructor(t.Context(), &code.Workspace{Root: root, RootPath: dir})
		root.Close()
		if !errors.Is(err, tc.want) {
			t.Fatalf("start on %T: got %v, want %v", tc.files, err, tc.want)
		}
	}
}

func TestNativeOptionsPreserveEnvironmentWithoutProviderOverrides(t *testing.T) {
	isolateHomes(t)
	// Native agents neither resolve nor validate Wingman's gateway settings.
	t.Setenv("WINGMAN_URL", "://invalid-gateway")
	t.Setenv("WINGMAN_TOKEN", "gateway-token")
	env := []string{
		"PATH=/usr/bin",
		"ANTHROPIC_API_KEY=anthropic-key",
		"OPENAI_API_KEY=openai-key",
	}

	claude := nativeClaudeOptions("/workspace", env)
	if claude.Cwd != "/workspace" || !slices.Equal(claude.Env, env) {
		t.Fatalf("nativeClaudeOptions() = %#v", claude)
	}
	if claude.Stderr != io.Discard {
		t.Fatalf("nativeClaudeOptions().Stderr = %T, want io.Discard", claude.Stderr)
	}
	var settings struct{ Permissions struct{ Ask, Allow []string } }
	if len(claude.Args) != 5 || claude.Args[0] != "--settings" || json.Unmarshal([]byte(claude.Args[1]), &settings) != nil ||
		!slices.Equal(settings.Permissions.Ask, []string{"mcp__wingman_host__*"}) || len(settings.Permissions.Allow) != 0 ||
		!slices.Equal(claude.Args[2:], []string{"--no-chrome", "--disallowedTools", "mcp__computer-use__*"}) {
		t.Fatalf("unexpected native Claude tool settings: %q", claude.Args)
	}

	codex := nativeCodexOptions("/workspace", env)
	if codex.Dir != "/workspace" || !slices.Equal(codex.Env, env) {
		t.Fatalf("nativeCodexOptions() = %#v", codex)
	}
	if !slices.Equal(codex.ExtraArgs, []string{
		"--config", "features.browser_use=false", "--config", "features.browser_use_external=false",
		"--config", "features.browser_use_full_cdp_access=false", "--config", "features.computer_use=false",
	}) {
		t.Fatalf("unexpected native Codex tool settings: %q", codex.ExtraArgs)
	}
	if codex.Stderr != io.Discard {
		t.Fatalf("nativeCodexOptions().Stderr = %T, want io.Discard", codex.Stderr)
	}

	copilot := nativeCopilotOptions("/bin/copilot", "/workspace", env)
	if copilot.Path != "/bin/copilot" || copilot.Dir != "/workspace" || !slices.Equal(copilot.Env, env) || !slices.Equal(copilot.ExtraArgs, []string{
		"--disable-mcp-server=browser-use", "--disable-mcp-server=github-copilot-browser",
		"--disable-mcp-server=computer-use",
	}) {
		t.Fatalf("nativeCopilotOptions() = %#v", copilot)
	}

	pi := nativePiOptions(env)
	if !slices.Equal(pi.Env, env) || len(pi.Args) != 0 {
		t.Fatalf("nativePiOptions() = %#v", pi)
	}
	if pi.Stderr != io.Discard {
		t.Fatalf("nativePiOptions().Stderr = %T, want io.Discard", pi.Stderr)
	}
}

func TestDetectedHonorsExternalPathOverrides(t *testing.T) {
	overrides := map[string]string{
		"WINGMAN_ANTIGRAVITY_PATH": "agy",
		"WINGMAN_CLAUDE_PATH":      "claude",
		"WINGMAN_CODEX_PATH":       "codex",
		"WINGMAN_COPILOT_PATH":     "copilot",
		"WINGMAN_OPENCODE_PATH":    "opencode",
		"WINGMAN_PI_PATH":          "pi",
	}
	for env, name := range overrides {
		t.Setenv(env, fakeExecutable(t, name))
	}

	ids := registrationIDs(detected())
	for _, name := range []string{"agy", "claude", "codex", "copilot", "opencode", "pi"} {
		if !slices.Contains(ids, name) {
			t.Errorf("detected() = %q, missing %q path override", ids, name)
		}
	}
}

func TestAvailableMergesConfiguredAndDetectedAgents(t *testing.T) {
	_, home := isolateHomes(t)
	t.Setenv("WINGMAN_CODEX_PATH", fakeExecutable(t, "codex"))

	custom := fakeExecutable(t, "custom-acp")
	defs := []code.AgentDef{
		{Name: "CODEX", Command: custom},
		{Name: "Custom ACP", Command: custom},
		{Name: "Wingman", Command: custom},
	}
	data, err := json.Marshal(defs)
	if err != nil {
		t.Fatal(err)
	}
	dir := home
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agents.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	available, err := Available()
	if err != nil {
		t.Fatal(err)
	}
	ids := registrationIDs(available)
	if !slices.Contains(ids, "codex") || !slices.Contains(ids, "custom-acp") {
		t.Fatalf("Available() = %q, want detected and configured agents", ids)
	}
	if slices.Contains(ids, "wingman") {
		t.Fatalf("Available() = %q, configured agent shadowed the built-in name", ids)
	}
	for _, registration := range available {
		if registration.ID == "codex" && registration.Name != "CODEX" {
			t.Fatalf("configured codex did not replace detected codex: %#v", registration)
		}
	}
}

// Only an agent known to list every folder's sessions is listed from one
// running agent. Another may answer with its own folder's, or with none, so
// it is started and asked in each project.
func TestOnlyKnownAgentsListEveryFolder(t *testing.T) {
	_, home := isolateHomes(t)
	for env, name := range map[string]string{
		"WINGMAN_ANTIGRAVITY_PATH": "agy",
		"WINGMAN_CLAUDE_PATH":      "claude",
		"WINGMAN_CODEX_PATH":       "codex",
		"WINGMAN_COPILOT_PATH":     "copilot",
		"WINGMAN_OPENCODE_PATH":    "opencode",
		"WINGMAN_PI_PATH":          "pi",
	} {
		t.Setenv(env, fakeExecutable(t, name))
	}
	custom := fakeExecutable(t, "custom-acp")
	data, err := json.Marshal([]code.AgentDef{
		{Name: "Scoped", Command: custom},
		{Name: "Global", Command: custom, AllFolders: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "agents.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"agy": true, "claude": true, "codex": true, "copilot": true, "pi": true, "global": true,
		"opencode": false, "scoped": false, "unknown": false, code.BuiltinAgentName: false,
	} {
		if got := ListsAllFolders(name); got != want {
			t.Errorf("ListsAllFolders(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestAvailableReportsMalformedConfiguration(t *testing.T) {
	_, dir := isolateHomes(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agents.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Available(); err == nil {
		t.Fatal("Available() succeeded with malformed agents.json")
	}
}

func TestAvailableReportsIncompleteEntries(t *testing.T) {
	_, dir := isolateHomes(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agents.json"), []byte(`[{"name":"custom"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Available(); err == nil {
		t.Fatal("Available() succeeded with an incomplete agent entry")
	}
}
