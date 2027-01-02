//go:build unix

package vfs

import (
	"os"

	"golang.org/x/sys/unix"
)

// ReadFlags open a file to read it, without blocking on a special file that was
// substituted for a regular one.
const ReadFlags = unix.O_RDONLY | unix.O_NONBLOCK

func removeEmptyDir(parent *os.File, name string) error {
	return unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
}
