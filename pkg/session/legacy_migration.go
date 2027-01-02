package session

// This file is the complete compatibility boundary for pre-ledger sessions.
// Remove it, the ensureCurrentFormat call sites, and the legacy List branches
// together when support for v1 JSON/JSONL sessions is retired.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type legacyRecord struct {
	Type      string           `json:"type"`
	ID        string           `json:"id,omitempty"`
	Title     string           `json:"title,omitempty"`
	CreatedAt *time.Time       `json:"created_at,omitempty"`
	Message   *harness.Message `json:"message,omitempty"`
	Usage     *harness.Usage   `json:"usage,omitempty"`
}

func (store *Store) ensureCurrentFormat(id string) error {
	path := sessionPath(store.dir, id)
	current, err := store.isCurrentJournal(path)
	if err == nil {
		if current {
			return nil
		}
		legacy, loadErr := store.loadLegacyJSONL(path, id)
		if loadErr != nil {
			return loadErr
		}
		return store.migrateLegacySession(path, legacy)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("detect session journal format: %w", err)
	}

	legacyPath := filepath.Join(store.dir, id+".json")
	legacy, err := store.loadLegacyJSON(legacyPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if legacy.ID == "" {
		legacy.ID = id
	}
	if err := store.migrateLegacySession(path, legacy); err != nil {
		return err
	}
	return store.fsys.Remove(legacyPath)
}

func (store *Store) loadLegacyJSONL(path, fallbackID string) (Session, error) {
	f, err := store.fsys.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return Session{}, fmt.Errorf("failed to read legacy session file: %w", err)
	}
	defer f.Close()

	s := Session{ID: fallbackID}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 128*1024*1024)
	for scanner.Scan() {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var r legacyRecord
		if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
			return Session{}, fmt.Errorf("parse legacy session: %w", err)
		}
		switch r.Type {
		case "meta":
			if r.Title != "" {
				s.Title = r.Title
			}
			if r.ID != "" {
				s.ID = r.ID
			}
			if r.CreatedAt != nil {
				s.CreatedAt = *r.CreatedAt
			}
		case "message":
			if r.Message != nil {
				s.State.Messages = append(s.State.Messages, *r.Message)
			}
		case "state":
			if r.Usage != nil {
				s.State.Usage = *r.Usage
			}
		default:
			return Session{}, fmt.Errorf("unknown legacy session record %q", r.Type)
		}
	}
	if err := scanner.Err(); err != nil {
		return Session{}, err
	}
	if s.CreatedAt.IsZero() && len(s.State.Messages) == 0 {
		return Session{}, fmt.Errorf("failed to parse legacy session file")
	}
	if stat, err := store.fsys.Stat(path); err == nil {
		s.UpdatedAt = stat.ModTime()
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = s.UpdatedAt
	}
	if s.Title == "" {
		s.Title = extractTitle(s.State.Messages)
	}
	return s, nil
}

func (store *Store) loadLegacyJSON(path string) (Session, error) {
	data, err := vfs.ReadFile(store.fsys, path)
	if err != nil {
		return Session{}, fmt.Errorf("failed to read legacy session file: %w", err)
	}

	var s Session
	if err := json.Unmarshal(data, &s); err != nil {
		return Session{}, fmt.Errorf("failed to parse legacy session file: %w", err)
	}
	if len(s.State.Messages) == 0 && len(s.State.Events) == 0 && s.State.Usage == (harness.Usage{}) {
		var flat struct {
			Messages []harness.Message `json:"messages,omitempty"`
			Usage    harness.Usage     `json:"usage"`
		}
		if err := json.Unmarshal(data, &flat); err == nil {
			s.State.Messages = flat.Messages
			s.State.Usage = flat.Usage
		}
	}
	if s.Title == "" {
		s.Title = extractTitle(s.State.Messages)
	}
	return s, nil
}

func (store *Store) migrateLegacySession(path string, legacy Session) error {
	state, err := normalizeState(legacy.State)
	if err != nil {
		return err
	}
	created := legacy.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	id := legacy.ID
	if id == "" {
		id = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}

	if err := vfs.MkdirAll(store.fsys, filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := store.writeJournal(path, record{Type: "meta", Version: journalVersion, ID: id, CreatedAt: &created, Title: legacy.Title}, state.Events); err != nil {
		return fmt.Errorf("migrate legacy session: %w", err)
	}
	return nil
}
