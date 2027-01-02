package worktree

import (
	"errors"
	"os"

	"github.com/go-git/go-billy/v6"
)

// go-git keeps an in-memory filesystem of its own in a browser, which would
// hide the files of the workspace.
func rootFilesystem(*os.Root) (billy.Filesystem, error) {
	return nil, errors.New("worktrees are not available in a browser")
}
