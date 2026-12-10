package acp

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rogpeppe/go-internal/lockedfile"

	"github.com/adrianliechti/wingman-agent/pkg/layout"
)

// Each key has a separate OS lock so independent sessions and submissions
// can proceed concurrently. Keep the raw key and prompt out of the filesystem.
func promptReceiptPath(agent, session, key string) (string, error) {
	hash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	return layout.WingmanPath("acp", "receipts", hash(agent), hash(session), hash(key))
}

// A completed receipt is immutable. A concurrent writer or an incomplete
// receipt always falls back to the locked lookup before starting any work.
func recordedPrompt(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var id string
	if json.Unmarshal(data, &id) != nil {
		return ""
	}
	return id
}

func openPromptReceipt(path string) (*lockedfile.File, string, error) {
	cleanPromptReceipts()
	dir := filepath.Dir(path)

	var f *lockedfile.File
	// The cleanup may remove an emptied directory between these two steps.
	for attempt := 0; ; attempt++ {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, "", err
		}
		var err error
		if f, err = lockedfile.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600); err == nil {
			break
		}
		if attempt > 0 || !errors.Is(err, fs.ErrNotExist) {
			return nil, "", err
		}
	}
	data, err := io.ReadAll(f)
	var messageID string
	if err == nil && len(data) > 0 {
		err = json.Unmarshal(data, &messageID)
		if err == nil && messageID == "" {
			err = fmt.Errorf("prompt insertion outcome is unknown")
		}
	}
	if err != nil || messageID != "" {
		f.Close()
		return nil, messageID, err
	}
	// If the process exits during insertion, a retry must not run the work twice.
	if _, err = f.WriteString("null"); err == nil {
		err = f.Sync()
	}
	if err != nil {
		f.Close()
		return nil, "", err
	}
	return f, "", nil
}

func finishPromptReceipt(f *lockedfile.File, messageID string) error {
	if f == nil {
		return nil
	}
	defer f.Close()
	var data []byte
	if messageID != "" {
		data, _ = json.Marshal(messageID)
	}
	if _, err := f.WriteAt(data, 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(data))); err != nil {
		return err
	}
	return f.Sync()
}

// promptReceiptMaxAge is how long a receipt can answer a retry. A client
// retries a prompt it has no answer for right after it reconnects.
const promptReceiptMaxAge = 7 * 24 * time.Hour

var promptReceiptCleanup sync.Once

// cleanPromptReceipts removes, once per process and in the background, the
// receipts that are too old to be asked for again. Every prompt with an
// idempotency key leaves one behind.
func cleanPromptReceipts() {
	promptReceiptCleanup.Do(func() {
		root, err := layout.WingmanPath("acp", "receipts")
		if err != nil {
			return
		}
		go removePromptReceipts(root, time.Now().Add(-promptReceiptMaxAge))
	})
}

// removePromptReceipts deletes the receipts under root last written before
// cutoff, and the directories that this leaves empty.
func removePromptReceipts(root string, cutoff time.Time) {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			return nil
		}
		switch {
		case entry.IsDir():
			// Only a directory nothing was added to lately is a candidate.
			if path != root {
				dirs = append(dirs, path)
			}
		case info.Mode().IsRegular():
			_ = os.Remove(path)
		}
		return nil
	})
	// Children come after their parents in the walk. Removing a directory
	// that still has entries fails, which keeps it.
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
}
