// Package worktree gives work a Git checkout of its own: a private one for an
// agent, whose changes are collected and merged back, or a named one with a
// branch for a session. It runs the Git command line, because go-git cannot
// create linked worktrees.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/changes"
)

// repository runs Git in one checkout. Agents can write the repository's
// configuration, and these commands run outside their sandbox, so nothing the
// configuration names is executed: no hooks, no file system monitor and no
// content filters.
type repository struct {
	state   changes.State
	options []string
}

// Available reports whether dir is in a repository and Git is installed.
func Available(dir string) bool {
	if _, err := exec.LookPath("git"); err != nil {
		return false
	}
	_, err := changes.ReadState(dir)
	return err == nil
}

func openRepository(ctx context.Context, dir string) (*repository, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("worktrees need the git command, which is not installed")
	}
	state, err := changes.ReadState(dir)
	if err != nil {
		return nil, err
	}
	r := &repository{state: state, options: []string{
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.fsmonitor=false",
		"-c", "core.quotePath=false",
		"-c", "commit.gpgSign=false",
		"-c", "gc.auto=0",
		"-c", "maintenance.auto=false",
		"-c", "submodule.recurse=false",
		"-c", "advice.addEmbeddedRepo=false",
	}}
	// Exit status 1 means that no filter is configured.
	names, err := r.run(ctx, call{args: []string{"config", "--name-only", "-z", "--get-regexp", `^filter\.`}})
	if err != nil && exitCode(err) != 1 {
		return nil, err
	}
	seen := map[string]bool{}
	for name := range strings.SplitSeq(string(names), "\x00") {
		dot := strings.LastIndex(name, ".")
		if dot < len("filter.") || seen[name[:dot]] {
			continue
		}
		driver := name[:dot]
		seen[driver] = true
		for _, setting := range []string{".clean=", ".smudge=", ".process=", ".required=false"} {
			r.options = append(r.options, "-c", driver+setting)
		}
	}
	return r, nil
}

type call struct {
	dir   string // Empty for the top of the checkout.
	env   []string
	stdin []byte
	args  []string
}

type gitError struct {
	args   []string
	stderr string
	err    error
}

func (e *gitError) Error() string {
	message := strings.TrimSpace(e.stderr)
	if message == "" {
		message = e.err.Error()
	}
	return fmt.Sprintf("git %s: %s", e.args[0], message)
}

func (e *gitError) Unwrap() error { return e.err }

func exitCode(err error) int {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}
	return -1
}

func (r *repository) run(ctx context.Context, c call) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append(append([]string{}, r.options...), c.args...)...)
	cmd.Dir = c.dir
	if cmd.Dir == "" {
		cmd.Dir = r.state.Root
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		// Where the configuration lives still applies; a repository, index or
		// command chosen by whoever started this process does not.
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") && name != "GIT_CONFIG_GLOBAL" && name != "GIT_CONFIG_SYSTEM" && name != "GIT_CONFIG_NOSYSTEM" {
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_LITERAL_PATHSPECS=1", "LC_ALL=C")
	cmd.Env = append(cmd.Env, c.env...)
	if c.stdin != nil {
		cmd.Stdin = bytes.NewReader(c.stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return stdout.Bytes(), &gitError{args: c.args, stderr: stderr.String(), err: err}
	}
	return stdout.Bytes(), nil
}

func (r *repository) git(ctx context.Context, args ...string) (string, error) {
	output, err := r.run(ctx, call{args: args})
	return strings.TrimSpace(string(output)), err
}

// snapshotTree writes the files of the checkout, with untracked ones but
// without ignored ones, as a tree. The index of the checkout is not touched.
func (r *repository) snapshotTree(ctx context.Context) (string, error) {
	if err := r.checkUntracked(ctx); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "wingman-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	index := filepath.Join(dir, "index")
	env := []string{"GIT_INDEX_FILE=" + index}
	// The copy keeps the file times Git needs to skip unchanged files.
	if data, err := os.ReadFile(filepath.Join(r.state.GitDir, "index")); err == nil {
		if err := os.WriteFile(index, data, 0o600); err != nil {
			return "", err
		}
	} else if r.state.Head != "" {
		if _, err := r.run(ctx, call{env: env, args: []string{"read-tree", "HEAD"}}); err != nil {
			return "", err
		}
	}
	if _, err := r.run(ctx, call{env: env, args: []string{"add", "-A"}}); err != nil {
		return "", err
	}
	tree, err := r.run(ctx, call{env: env, args: []string{"write-tree"}})
	return strings.TrimSpace(string(tree)), err
}

// maxUntracked bounds the untracked files a snapshot copies into the
// repository. More is almost always data or build output that nobody ignored.
const maxUntracked = 256 << 20

func (r *repository) checkUntracked(ctx context.Context) error {
	output, err := r.run(ctx, call{args: []string{"ls-files", "-z", "--others", "--exclude-standard"}})
	if err != nil {
		return err
	}
	var total, largest int64
	var name string
	for path := range strings.SplitSeq(string(output), "\x00") {
		if path == "" {
			continue
		}
		if info, err := os.Lstat(filepath.Join(r.state.Root, filepath.FromSlash(path))); err == nil && info.Mode().IsRegular() {
			total += info.Size()
			if info.Size() > largest {
				largest, name = info.Size(), path
			}
		}
	}
	if total > maxUntracked {
		return fmt.Errorf("untracked files take %d MB, more than the %d MB a worktree carries over; ignore or commit them (largest: %s)", total>>20, int64(maxUntracked)>>20, name)
	}
	return nil
}

func (r *repository) commitTree(ctx context.Context, tree, parent, message string) (string, error) {
	output, err := r.run(ctx, call{
		env: []string{
			"GIT_AUTHOR_NAME=Wingman", "GIT_AUTHOR_EMAIL=" + changes.SnapshotEmail,
			"GIT_COMMITTER_NAME=Wingman", "GIT_COMMITTER_EMAIL=" + changes.SnapshotEmail,
		},
		args: []string{"commit-tree", tree, "-p", parent, "-m", message},
	})
	return strings.TrimSpace(string(output)), err
}

// snapshotCommit is the commit that holds the files of the checkout: parent
// itself when they are the same.
func (r *repository) snapshotCommit(ctx context.Context, parent, message string) (string, error) {
	tree, err := r.snapshotTree(ctx)
	if err != nil {
		return "", err
	}
	current, err := r.git(ctx, "rev-parse", "--verify", parent+"^{tree}")
	if err != nil {
		return "", err
	}
	if tree == current {
		return parent, nil
	}
	return r.commitTree(ctx, tree, parent, message)
}

// entry is one side of a changed path.
type entry struct{ mode, hash string }

func (e entry) exists() bool  { return e.mode != "000000" && e.mode != "" }
func (e entry) regular() bool { return e.mode == "100644" || e.mode == "100755" }

type treeChange struct {
	path     string // Slash-separated, from the top of the checkout.
	from, to entry
}

func (c treeChange) status() string {
	switch {
	case !c.from.exists():
		return "A"
	case !c.to.exists():
		return "D"
	default:
		return "M"
	}
}

// diffTrees lists the paths that differ between two commits or trees.
// Nested repositories are left alone: a checkout has no files of them.
func (r *repository) diffTrees(ctx context.Context, from, to string) ([]treeChange, error) {
	output, err := r.run(ctx, call{args: []string{"diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-ext-diff", "--no-textconv", "--full-index", "--no-commit-id", from, to}})
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	var list []treeChange
	for i := 0; i+1 < len(fields); i += 2 {
		parts := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(parts) != 5 {
			return nil, fmt.Errorf("unexpected git diff-tree output %q", fields[i])
		}
		c := treeChange{path: fields[i+1], from: entry{parts[0], parts[2]}, to: entry{parts[1], parts[3]}}
		if c.from.mode == "160000" || c.to.mode == "160000" {
			continue
		}
		list = append(list, c)
	}
	return list, nil
}

// fileContent is a blob as a checkout has it at path, with line endings
// converted.
func (r *repository) fileContent(ctx context.Context, path, hash string) ([]byte, error) {
	return r.run(ctx, call{args: []string{"cat-file", "--filters", "--path=" + path, hash}})
}
