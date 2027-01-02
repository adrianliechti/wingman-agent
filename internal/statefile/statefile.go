// Package statefile writes private application state using temporary files.
package statefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// Write replaces path with data using a private (0600) temporary file in the same
// directory. It syncs and closes the file before renaming it. The parent directory
// must exist; replacement has the same atomicity guarantees as os.Rename.
func Write(path string, data []byte) error {
	return write(vfs.Host, path, data, 0o600)
}

// Save creates the private state directory if needed and atomically replaces
// the file on the supplied filesystem.
func Save(fsys vfs.System, path string, data []byte) error {
	if err := vfs.MkdirAll(fsys, filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return write(fsys, path, data, 0o600)
}

// Replace is Write for a file that people edit too: it keeps the permissions of
// an existing file and writes through a symbolic link. A new file gets perm.
func Replace(path string, data []byte, perm os.FileMode) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	return write(vfs.Host, path, data, perm)
}

func write(fsys vfs.System, path string, data []byte, perm os.FileMode) error {
	file, err := vfs.CreateTemp(fsys, filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer fsys.Remove(file.Name())

	// CreateTemp makes the file 0600.
	var chmodErr error
	if perm != 0o600 {
		chmodErr = file.Chmod(perm)
	}
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(chmodErr, writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return rename(fsys, file.Name(), path)
}

// rename waits a moment on Windows, where path cannot be replaced while another
// program reads or replaces it.
func rename(fsys vfs.System, from, to string) error {
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		err := fsys.Rename(from, to)
		if runtime.GOOS != "windows" || !errors.Is(err, fs.ErrPermission) || time.Now().After(deadline) {
			return err
		}
		// Windows also reports access denied for a directory destination.
		// A file can never replace a directory, even after its handles close.
		if info, statErr := fsys.Lstat(to); statErr == nil && info.IsDir() {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}
