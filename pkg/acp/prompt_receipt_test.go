package acp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOldPromptReceiptsAreRemoved(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := now.Add(-2 * promptReceiptMaxAge)
	write := func(modified time.Time, parts ...string) string {
		t.Helper()
		path := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`"message"`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write(old, "agent", "old-session", "key")
	mixedOld := write(old, "agent", "mixed-session", "old-key")
	mixedNew := write(now, "agent", "mixed-session", "new-key")
	fresh := write(now, "agent", "new-session", "key")
	// A directory is as old as its last added entry.
	for _, dir := range []string{filepath.Dir(stale), filepath.Dir(mixedOld)} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}

	removePromptReceipts(root, now.Add(-promptReceiptMaxAge))

	for _, gone := range []string{stale, filepath.Dir(stale), mixedOld} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s was kept (%v)", gone, err)
		}
	}
	for _, kept := range []string{mixedNew, fresh, filepath.Join(root, "agent"), root} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
}
