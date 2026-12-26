package worktree

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// IncludeFile lists ignored files a new checkout needs, such as .env, in the
// syntax of .gitignore.
const IncludeFile = ".worktreeinclude"

// copyIncluded copies the ignored files that match IncludeFile. Files that
// Git tracks or that are merely untracked are not its business.
func copyIncluded(ctx context.Context, repo *repository, target string) error {
	patterns := filepath.Join(repo.state.Root, IncludeFile)
	if _, err := os.Stat(patterns); err != nil {
		return nil
	}
	list := func(args ...string) (map[string]bool, error) {
		output, err := repo.run(ctx, call{args: append([]string{"ls-files", "-z", "--others", "--ignored"}, args...)})
		if err != nil {
			return nil, err
		}
		paths := map[string]bool{}
		for path := range strings.SplitSeq(string(output), "\x00") {
			if path != "" && !strings.HasSuffix(path, "/") {
				paths[path] = true
			}
		}
		return paths, nil
	}
	ignored, err := list("--exclude-standard")
	if err != nil {
		return err
	}
	wanted, err := list("--exclude-from=" + patterns)
	if err != nil {
		return err
	}
	from, err := os.OpenRoot(repo.state.Root)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer to.Close()
	for path := range wanted {
		if !ignored[path] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := copyFile(from, to, filepath.FromSlash(path)); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(from, to *os.Root, path string) error {
	info, err := from.Lstat(path)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := to.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		link, err := from.Readlink(path)
		if err != nil {
			return err
		}
		return to.Symlink(link, path)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	source, err := from.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := to.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	_, err = io.Copy(target, source)
	return errors.Join(err, target.Close())
}
