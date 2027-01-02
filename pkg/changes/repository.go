package changes

import (
	"path/filepath"

	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/adrianliechti/wingman-agent/pkg/vfs/gitfs"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/storage/filesystem"
	"github.com/go-git/go-git/v6/storage/filesystem/dotgit"
)

// plain reports whether go-git itself reaches the files. In a browser its
// filesystem is not the one of package os.
func plain(fsys vfs.System) bool { return hostenv.CanExecute(fsys) }

// OpenRepository opens the repository of the checkout that contains dir.
func OpenRepository(fsys vfs.System, dir string) (*git.Repository, error) {
	if plain(fsys) {
		return git.PlainOpenWithOptions(dir, &git.PlainOpenOptions{DetectDotGit: true})
	}
	checkout, err := findCheckout(fsys, dir)
	if err != nil {
		return nil, err
	}
	worktree, err := directory(fsys, checkout.Root)
	if err != nil {
		return nil, err
	}
	metadata, err := directory(fsys, checkout.GitDir)
	if err != nil {
		return nil, err
	}
	var common billy.Filesystem
	if checkout.Linked() {
		if common, err = directory(fsys, checkout.CommonDir); err != nil {
			return nil, err
		}
	}
	storage := filesystem.NewStorage(dotgit.NewRepositoryFilesystem(metadata, common), cache.NewObjectLRUDefault())
	repo, err := git.Open(storage, worktree)
	if err != nil {
		_ = storage.Close()
		return nil, err
	}
	return repo, nil
}

// CreateRepository makes dir an empty repository on the branch main.
func CreateRepository(fsys vfs.System, dir string) (*git.Repository, error) {
	if plain(fsys) {
		return git.PlainInit(dir, false, git.WithDefaultBranch(plumbing.Main))
	}
	worktree, err := directory(fsys, dir)
	if err != nil {
		return nil, err
	}
	metadata, err := worktree.Chroot(git.GitDirName)
	if err != nil {
		return nil, err
	}
	storage := filesystem.NewStorage(metadata, cache.NewObjectLRUDefault())
	repo, err := git.Init(storage, git.WithWorkTree(worktree), git.WithDefaultBranch(plumbing.Main))
	if err != nil {
		_ = storage.Close()
		return nil, err
	}
	// Init leaves the configuration to its caller, as git.PlainInit does.
	cfg, err := repo.Config()
	if err == nil {
		err = repo.Storer.SetConfig(cfg)
	}
	if err != nil {
		_ = repo.Close()
		return nil, err
	}
	return repo, nil
}

// directory needs no closing: a root holds no handle in a browser, nor does one
// that is not of the computer.
func directory(fsys vfs.System, dir string) (billy.Filesystem, error) {
	root, err := vfs.OpenRoot(fsys, filepath.Clean(dir))
	if err != nil {
		return nil, err
	}
	return gitfs.New(root), nil
}
