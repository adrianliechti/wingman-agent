// Package settings stores user choices and desktop launcher state.
package settings

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/adrianliechti/wingman-agent/internal/statefile"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

const MaxWorkspaces = 3

type Settings struct {
	TUIDiffPanelHidden bool     `json:"tui.diffPanel.hidden,omitempty"`
	Workspaces         []string `json:"workspaces,omitempty"`

	// Only UI is exposed through /api/settings. All windows share its values.
	UI map[string]any `json:"ui,omitempty"`

	// ReviewExtraPolicy adds the user's own rules, such as trusted destinations,
	// to the automatic approval reviewer's policy.
	ReviewExtraPolicy string `json:"review.extraPolicy,omitempty"`
}

func (s *Settings) AddWorkspace(path string) {
	if path == "" {
		return
	}

	filtered := make([]string, 0, len(s.Workspaces)+1)
	filtered = append(filtered, path)
	for _, existing := range s.Workspaces {
		if existing != path {
			filtered = append(filtered, existing)
		}
	}
	if len(filtered) > MaxWorkspaces {
		filtered = filtered[:MaxWorkspaces]
	}
	s.Workspaces = filtered
}

func (s *Settings) RemoveWorkspace(path string) {
	filtered := make([]string, 0, len(s.Workspaces))
	for _, existing := range s.Workspaces {
		if existing != path {
			filtered = append(filtered, existing)
		}
	}
	s.Workspaces = filtered
}

var fileMu sync.Mutex

func path() (string, error) {
	return layout.WingmanPath("config.json")
}

func Load() (Settings, error) {
	return LoadIn(vfs.Host)
}

// LoadIn reads user preferences from the same filesystem as the workspace.
func LoadIn(fsys vfs.System) (Settings, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	return load(fsys)
}

// Update serializes configuration read-modify-write operations within the process.
func Update(update func(*Settings)) (Settings, error) {
	fileMu.Lock()
	defer fileMu.Unlock()

	value, err := load(vfs.Host)
	if err != nil {
		return Settings{}, err
	}
	update(&value)
	if err := save(value); err != nil {
		return Settings{}, err
	}
	return value, nil
}

func load(fsys vfs.System) (Settings, error) {
	var value Settings
	path, err := layout.WingmanPathIn(fsys, "config.json")
	if err != nil {
		return Settings{}, err
	}
	data, err := vfs.ReadFile(fsys, path)
	if errors.Is(err, fs.ErrNotExist) {
		return value, nil
	}
	if err != nil {
		return Settings{}, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return Settings{}, err
	}
	return value, nil
}

func save(value Settings) error {
	path, err := path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return statefile.Replace(path, data, 0o600)
}
