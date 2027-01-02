package code

import (
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"github.com/adrianliechti/wingman-agent/pkg/skill"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

//go:embed all:skills
var bundledFS embed.FS

var bundledSkillsInstallMu sync.Mutex

const bundledSkillsMarkerFile = ".wingman"

func loadBundledSkills(fsys vfs.System) ([]skill.Skill, string, error) {
	source, err := fs.Sub(bundledFS, "skills")
	if err != nil {
		return nil, "", err
	}

	destination, err := skill.Loader{System: fsys}.SystemRoot()
	if err != nil {
		return nil, "", err
	}
	fingerprint, err := bundledSkillsFingerprint(source)
	if err != nil {
		return nil, "", fmt.Errorf("fingerprint system skills: %w", err)
	}

	// .system is a reserved Wingman-owned snapshot. Refresh it wholesale so
	// changed files are replaced and skills removed from the embedded bundle do
	// not survive as stale personal-looking entries. Serialize workspace starts
	// within this process so two projects cannot interleave the refresh.
	bundledSkillsInstallMu.Lock()
	defer bundledSkillsInstallMu.Unlock()
	if !bundledSkillsInstalled(fsys, destination, fingerprint) {
		if err := installBundledSkills(fsys, source, destination, fingerprint); err != nil {
			return nil, "", err
		}
	}

	skills, err := skill.Loader{System: fsys}.LoadBundledAt(source, ".", destination)
	return skills, destination, err
}

func bundledSkillsInstalled(fsys vfs.System, destination, fingerprint string) bool {
	marker, err := vfs.ReadFile(fsys, filepath.Join(destination, bundledSkillsMarkerFile))
	return err == nil && strings.TrimSpace(string(marker)) == fingerprint
}

// Staging outside skill roots and swapping by rename keeps other processes from seeing a partial tree.
func installBundledSkills(fsys vfs.System, source fs.FS, destination, fingerprint string) error {
	stagingRoot := filepath.Dir(filepath.Dir(destination))
	if err := vfs.MkdirAll(fsys, filepath.Dir(destination), 0755); err != nil {
		return fmt.Errorf("create system skills: %w", err)
	}
	staging, err := vfs.MkdirTemp(fsys, stagingRoot, ".skills-system-*")
	if err != nil {
		return fmt.Errorf("create system skills: %w", err)
	}
	defer vfs.RemoveAll(fsys, staging)
	if err := vfs.CopyFS(fsys, staging, source); err != nil {
		return fmt.Errorf("copy system skills: %w", err)
	}
	if err := vfs.WriteFile(fsys, filepath.Join(staging, bundledSkillsMarkerFile), []byte(fingerprint+"\n"), 0644); err != nil {
		return fmt.Errorf("mark system skills: %w", err)
	}

	previous := staging + "-previous"
	backedUp := false
	var swapErr error
	for range 5 {
		swapErr = fsys.Rename(staging, destination)
		if swapErr == nil || bundledSkillsInstalled(fsys, destination, fingerprint) {
			if backedUp {
				return vfs.RemoveAll(fsys, previous)
			}
			return nil
		}
		if backedUp {
			break
		}
		// Another installer may have moved the old snapshot in the meantime.
		err := fsys.Rename(destination, previous)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("move old system skills: %w", err)
		}
		backedUp = err == nil
	}
	if backedUp {
		if err := fsys.Rename(previous, destination); err != nil {
			return fmt.Errorf("install system skills: %w (previous snapshot left at %s: %w)", swapErr, previous, err)
		}
	}
	return fmt.Errorf("install system skills: %w", swapErr)
}

func bundledSkillsFingerprint(source fs.FS) (string, error) {
	digest := sha256.New()
	writeField := func(value []byte) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = digest.Write(size[:])
		_, _ = digest.Write(value)
	}

	err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			writeField([]byte("directory"))
			writeField([]byte(name))
			return nil
		}

		data, err := fs.ReadFile(source, name)
		if err != nil {
			return err
		}
		writeField([]byte("file"))
		writeField([]byte(name))
		writeField(data)
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}
