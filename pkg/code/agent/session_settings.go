package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

const sessionSettingsFile = "settings.json"

// sessionSettings is the per-session model selection that must survive a
// restart; conversational history alone does not record an explicit choice.
type sessionSettings struct {
	Model  string  `json:"model,omitempty"`
	Effort *string `json:"effort,omitempty"`
}

func (a *Agent) loadSessionSettings(id string) (sessionSettings, error) {
	data, err := a.store.ReadArtifact(id, sessionSettingsFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return sessionSettings{}, nil
		}
		return sessionSettings{}, err
	}
	var settings sessionSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return sessionSettings{}, fmt.Errorf("parse session settings: %w", err)
	}
	return settings, nil
}

// created reports whether a session that has no journal yet was created here.
func (a *Agent) created(id string) bool { return a.store.HasArtifact(id, sessionSettingsFile) }

// saveSessionSettingsLocked persists the session's selection. Callers hold
// modelMu so concurrent changes are written in the order they were applied.
func (a *Agent) saveSessionSettingsLocked(s *sessionState) error {
	if s == nil || a.SessionsDir() == "" {
		return nil
	}
	return a.writeSessionSettings(s.id, sessionSettings{Model: s.modelID, Effort: s.effort})
}

func (a *Agent) copySessionSettings(fromID, toID string) error {
	settings, err := a.loadSessionSettings(fromID)
	if err != nil || settings == (sessionSettings{}) {
		return err
	}
	return a.writeSessionSettings(toID, settings)
}

func (a *Agent) writeSessionSettings(id string, settings sessionSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return a.store.WriteArtifact(id, sessionSettingsFile, data)
}

// restoreSessionSettings applies saved settings, falling back to the model of
// the last turn for sessions recorded before settings were persisted.
func (a *Agent) restoreSessionSettings(s *sessionState, state harness.State) {
	settings, err := a.loadSessionSettings(s.id)
	if err != nil {
		settings = sessionSettings{}
	}
	if settings.Model == "" {
		settings.Model = lastTurnModel(state.Events)
	}
	s.modelID = settings.Model
	s.effort = settings.Effort
}

func lastTurnModel(events []harness.RuntimeEvent) string {
	for _, event := range slices.Backward(events) {
		if event.Type == harness.EventTurnStarted && event.Model != "" {
			return event.Model
		}
	}
	return ""
}
