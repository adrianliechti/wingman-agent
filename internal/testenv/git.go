package testenv

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// GitRepo creates an empty repository on branch main, for tests that check
// behavior against the Git command line. They are skipped without it.
func GitRepo(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	Git(t, dir, "init", "-q", "-b", "main")
	return dir
}

// Git runs a Git command that must succeed and returns its trimmed output. The
// user's and the system's configuration do not apply.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	output, err := runGit(t, dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return output
}

// GitFails runs a Git command that must fail, such as a conflicting merge.
func GitFails(t testing.TB, dir string, args ...string) string {
	t.Helper()
	output, err := runGit(t, dir, args...)
	if err == nil {
		t.Fatalf("git %s succeeded\n%s", strings.Join(args, " "), output)
	}
	return output
}

func runGit(t testing.TB, dir string, args ...string) (string, error) {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	cmd := exec.Command(path, append([]string{"-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	output, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(output)), err
}
