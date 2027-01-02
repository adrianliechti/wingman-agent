package vfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// CopyFS installs a tree of regular files into dir without replacing existing files.
func CopyFS(fsys System, dir string, source fs.FS) error {
	if IsHost(fsys) {
		return os.CopyFS(dir, source)
	}
	return fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		local, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		path := filepath.Join(dir, local)
		if entry.IsDir() {
			return MkdirAll(fsys, path, 0755)
		}
		if !entry.Type().IsRegular() {
			return &fs.PathError{Op: "copy", Path: name, Err: fs.ErrInvalid}
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		in, err := source.Open(name)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := fsys.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644|info.Mode()&0111)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
}
