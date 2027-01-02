package worktree

import (
	"os"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/adrianliechti/wingman-agent/pkg/vfs/gitfs"

	"github.com/go-git/go-billy/v6"
)

// osfs has no FromRoot in a browser, where it is a filesystem of its own.
func rootFilesystem(root *os.Root) (billy.Filesystem, error) {
	return gitfs.New(vfs.FromRoot(root)), nil
}
