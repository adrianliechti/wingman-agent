package worktree

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	toolfs "github.com/adrianliechti/wingman-agent/pkg/harness/tool/fs"
	"github.com/go-git/go-git/v6/plumbing/format/gitignore"
)

// IncludeFile lists ignored files a new checkout needs, such as .env, in the
// syntax of .gitignore.
const IncludeFile = ".worktreeinclude"

// copyIncluded copies the ignored files that match IncludeFile. Files that
// Git tracks or that are merely untracked are not its business.
func copyIncluded(ctx context.Context, repo *repository, target string) error {
	from, err := os.OpenRoot(repo.state.Root)
	if err != nil {
		return err
	}
	defer from.Close()
	patterns, err := toolfs.ReadIgnoreFile(ctx, from.FS(), IncludeFile, nil)
	if err != nil || len(patterns) == 0 {
		return err
	}
	tracked, err := repo.tracked()
	if err != nil {
		return err
	}
	to, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer to.Close()
	return repo.walkFiles(ctx, from, tracked, gitignore.NewMatcher(patterns), func(name string, _ fs.DirEntry) error {
		return copyFile(from, to, filepath.FromSlash(name))
	})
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
