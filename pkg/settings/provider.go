package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/adrianliechti/wingman-agent/internal/statefile"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
)

// providerFile is apart from the other settings, since it holds a key: the
// sandbox can hide it from commands, see sandboxpolicy.CredentialStateFiles.
const providerFile = "provider.json"

// Provider is the OpenAI-compatible endpoint that the user chose. The
// environment takes priority over it.
type Provider struct {
	Type  string `json:"type"` // wingman, openai or openai-compatible
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// LoadProvider returns nil if none was chosen.
func LoadProvider() (*Provider, error) {
	path, err := layout.WingmanPath(providerFile)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var value Provider
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if value.URL == "" {
		return nil, fmt.Errorf("%s names no url", path)
	}
	return &value, nil
}

// SaveProvider replaces the choice, or deletes it with its key if value is nil.
func SaveProvider(value *Provider) error {
	path, err := layout.WingmanPath(providerFile)
	if err != nil {
		return err
	}
	if value == nil {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return statefile.Write(path, data)
}
