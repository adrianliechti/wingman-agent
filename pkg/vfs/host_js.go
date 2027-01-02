package vfs

import (
	"os"
	"syscall"
)

const ReadFlags = os.O_RDONLY

// Like os.Root on js, use the checked parent path because there is no
// unlinkat. Rmdir refuses files and symlinks even if the entry changed.
func removeEmptyDir(parent *os.File, name string) error {
	path := parent.Name() + "/" + name
	if err := syscall.Rmdir(path); err != nil {
		return &os.PathError{Op: "rmdir", Path: path, Err: err}
	}
	return nil
}
