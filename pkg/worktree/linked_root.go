//go:build !js

package worktree

import (
	"os"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/osfs"
)

func rootFilesystem(root *os.Root) (billy.Filesystem, error) {
	return osfs.FromRoot(root)
}
