package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/adrianliechti/wingman-agent/internal/filelock"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/google/uuid"
)

const sessionFolderName = "Session files"

// NewSessionFolder gives a desktop session its own persistent working directory.
// The ownership marker doubles as a host lock and lives outside the agent's tree.
func NewSessionFolder() (string, error) {
	root, err := layout.WingmanPath("chats")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		return "", fmt.Errorf("%s is not a private directory", root)
	}
	dir := filepath.Join(canonicalPath(root), uuid.NewString())
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	file, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	return dir, file.Close()
}

// IsSessionFolder distinguishes a Wingman-owned directory from a folder the
// user chose, even if that folder also happens to be under WINGMAN_HOME.
func IsSessionFolder(dir string) bool {
	if len(filepath.Base(dir)) != 36 || uuid.Validate(filepath.Base(dir)) != nil {
		return false
	}
	root, err := layout.WingmanPath("chats")
	if err != nil || filepath.Dir(dir) != root && filepath.Dir(dir) != canonicalPath(root) {
		return false
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return false
	}
	info, err := os.Lstat(dir + ".lock")
	return err == nil && info.Mode().IsRegular()
}

// The session list can offer deletion without opening the project first.
func sessionFolderMeta(owned bool) map[string]json.RawMessage {
	if !owned {
		return nil
	}
	return map[string]json.RawMessage{"wingman.sessionFolder": json.RawMessage("true")}
}

type sessionFolder struct {
	dir    string
	info   os.FileInfo
	marker *os.File
	unlock func()
}

// Hold the lock for the project's lifetime. A second host must not remove
// files while this one is still using them.
func claimSessionFolder(dir string) (*sessionFolder, error) {
	if !IsSessionFolder(dir) {
		return nil, nil
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("session folder is not a directory")
	}
	// Windows reads a directory's identity at the first comparison. Compare it
	// now, before another directory can take its place.
	os.SameFile(info, info)
	file, err := os.OpenFile(dir+".lock", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	unlock, err := filelock.Lock(file, false)
	if err != nil {
		file.Close()
		return nil, errors.New("this session folder is open in another Wingman")
	}
	return &sessionFolder{dir: dir, info: info, marker: file, unlock: unlock}, nil
}

func (f *sessionFolder) close(deleting bool) (err error) {
	removed := false
	defer func() {
		f.unlock()
		f.marker.Close()
		// Windows requires closing the handle before removing the file.
		if removed {
			err = errors.Join(err, os.Remove(f.dir+".lock"))
		}
	}()
	// A new window can leave an unused directory without ever creating a
	// session. Only explicit session deletion can remove a nonempty folder.
	aliases, err := aliasDirectory(f.dir)
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(aliases); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	} else if len(entries) != 0 {
		return nil
	}
	if !deleting {
		if entries, err := os.ReadDir(code.SessionsDir(f.dir)); len(entries) > 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	// Do not follow a replacement symlink or remove a different directory
	// renamed over the one that the host opened.
	current, err := os.Lstat(f.dir)
	if err != nil {
		return err
	}
	marker, err := os.Lstat(f.dir + ".lock")
	if err != nil {
		return err
	}
	held, err := f.marker.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(f.info, current) || !os.SameFile(held, marker) {
		return errors.New("session folder changed while open")
	}
	state := code.ProjectStateDir(f.dir)
	shared := code.SessionStorageRoot(f.dir) != f.dir
	if deleting {
		if err := os.RemoveAll(f.dir); err != nil {
			return err
		}
	} else if os.Remove(f.dir) != nil {
		return nil // nonempty draft
	}
	removed = true
	// A surrounding repository owns its own journals and project state.
	if !shared {
		if err := os.RemoveAll(state); err != nil {
			return err
		}
	}
	_ = os.Remove(aliases)
	return nil
}

// removeSessionFolder runs only after successful disposal of a whole session.
// Another session (including a pending agent creation) may share the folder.
func (h *Host) removeSessionFolder(dir string) error {
	if !IsSessionFolder(dir) {
		return nil
	}
	h.projectMu.Lock()
	defer h.projectMu.Unlock()
	h.mu.Lock()
	for _, alias := range h.aliases {
		if alias.Project == dir {
			h.mu.Unlock()
			return nil
		}
	}
	for _, a := range h.sessions {
		if a.project.dir == dir {
			h.mu.Unlock()
			return nil
		}
	}
	p := h.projects[dir]
	if p != nil {
		if p.sessionFolder == nil {
			h.mu.Unlock()
			return nil
		}
		p.detachLocked()
		if h.web == p {
			h.web = nil
		}
	}
	h.mu.Unlock()
	if p != nil {
		return p.finish(true)
	}
	// An idle project may have closed since the session was disposed.
	f, err := claimSessionFolder(dir)
	if err != nil || f == nil {
		return err
	}
	return f.close(true)
}
