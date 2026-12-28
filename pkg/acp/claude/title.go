package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// Claude Code does not materialize a transcript until the first prompt. In
// that interval the title, like the model, belongs to the live session.
func (a *Agent) SetSessionTitle(ctx context.Context, p acp.SetSessionTitleRequest) (acp.SetSessionTitleResponse, error) {
	var result acp.SetSessionTitleResponse
	title, err := acp.NormalizeSessionTitle(p.Title)
	if err != nil {
		return result, err
	}
	id := string(p.SessionId)
	if uuid.Validate(id) != nil {
		return result, acp.SessionNotFound(p.SessionId)
	}
	a.titleMu.Lock()
	defer a.titleMu.Unlock()
	s := a.lookup(p.SessionId)
	dirs, err := projectDirs("", a.env)
	if err != nil {
		return result, err
	}
	found := false
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		path := filepath.Join(dir, id+".jsonl")
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return result, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := storeTitle(dir, id, title, info); err != nil {
			return result, fmt.Errorf("store Claude Code session title: %w", err)
		}
		found = true
	}
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		// The CLI may already be running but still writing its first
		// prompt. Flush the latest rename once the transcript exists.
		s.lastTitle = title
		s.pendingTitle = ""
		if !found {
			s.pendingTitle = title
		}
	} else if !found {
		return result, acp.SessionNotFound(p.SessionId)
	}
	return acp.SetSessionTitleResponse{Title: title}, nil
}

// Append the two records used by Claude Code's /rename in one write. Never
// rewrite the transcript, which the CLI may be appending to concurrently.
func storeTitle(dir, id, title string, info os.FileInfo) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(id+".jsonl", os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return fmt.Errorf("transcript changed while renaming")
	}
	var records bytes.Buffer
	enc := json.NewEncoder(&records)
	_ = enc.Encode(map[string]string{"type": "custom-title", "sessionId": id, "customTitle": title})
	_ = enc.Encode(map[string]string{"type": "agent-name", "sessionId": id, "agentName": title})
	data := records.Bytes()
	n := min(current.Size(), int64(len(data)))
	if n > 0 {
		tail := make([]byte, n)
		if _, err := f.ReadAt(tail, current.Size()-n); err != nil {
			return err
		}
		if bytes.Equal(tail, data) {
			data = nil
		} else if tail[n-1] != '\n' {
			data = append([]byte{'\n'}, data...)
		}
	}
	if len(data) > 0 {
		if _, err := f.Write(data); err != nil {
			return err
		}
	}
	// Keep the CLI's fast lookup in sync if the session uses a sidecar.
	sidecar := filepath.Join(id, "custom-title.json")
	if info, err := root.Lstat(sidecar); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("invalid title sidecar")
	}
	tmp := sidecar + ".tmp." + uuid.NewString()
	side, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	err = json.NewEncoder(side).Encode(map[string]string{"customTitle": title})
	closeErr := side.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(tmp, sidecar)
}
