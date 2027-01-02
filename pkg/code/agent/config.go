package agent

import (
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// Config holds the startup settings for New.
type Config struct {
	harness.Config
	Options
}

// DefaultConfig loads settings from the environment; the caller must shut down Telemetry after closing its agents.
func DefaultConfig() (Config, error) {
	cfg, err := harness.ConfigFromEnvironment()
	if err != nil {
		return Config{}, err
	}
	cfg.ConfirmUnphased = true
	return Config{Config: *cfg, Options: optionsFromEnvironment()}, nil
}

// FileSystem is the filesystem to use when opening a workspace for this
// configuration. An interpreter owns the filesystem its commands can see.
func (cfg *Config) FileSystem() vfs.FS {
	if cfg.Interpreter != nil {
		return cfg.Interpreter.FS()
	}
	return vfs.Host
}
