package vfs

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// TempDir returns the default location for temporary files on fsys.
func TempDir(fsys System) string {
	if IsHost(fsys) {
		return os.TempDir()
	}
	return filepath.FromSlash("/tmp")
}

// MkdirTemp creates a private directory with a unique name. An empty dir
// selects the filesystem's temporary directory.
func MkdirTemp(fsys System, dir, pattern string) (string, error) {
	if IsHost(fsys) {
		return os.MkdirTemp(dir, pattern)
	}
	name, err := tempName(fsys, dir, pattern)
	if err != nil {
		return "", err
	}
	if err := fsys.Mkdir(name, 0o700); err != nil {
		return "", err
	}
	return name, nil
}

// CreateTemp creates a private file in dir, replacing the last * in pattern
// with a random string or appending it if the pattern has no *.
func CreateTemp(fsys System, dir, pattern string) (File, error) {
	if IsHost(fsys) {
		return hostFile(os.CreateTemp(dir, pattern))
	}
	name, err := tempName(fsys, dir, pattern)
	if err != nil {
		return nil, err
	}
	return fsys.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
}

func tempName(fsys System, dir, pattern string) (string, error) {
	for i := range len(pattern) {
		if os.IsPathSeparator(pattern[i]) {
			return "", &fs.PathError{Op: "temp", Path: pattern, Err: errors.New("pattern contains a path separator")}
		}
	}
	if dir == "" {
		dir = TempDir(fsys)
		if err := MkdirAll(fsys, dir, 0o700); err != nil {
			return "", err
		}
	}
	prefix, suffix := pattern, ""
	if i := strings.LastIndexByte(pattern, '*'); i >= 0 {
		prefix, suffix = pattern[:i], pattern[i+1:]
	}
	return filepath.Join(dir, prefix+rand.Text()+suffix), nil
}
