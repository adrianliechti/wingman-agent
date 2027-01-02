package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/adrianliechti/wingman-agent/pkg/code"
)

const turnQueueFile = "turn-queue.json"

func (a *Agent) LoadTurnQueue(sessionID string) (code.TurnQueueState, error) {
	data, err := a.store.ReadArtifact(sessionID, turnQueueFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return code.TurnQueueState{}, nil
		}
		return code.TurnQueueState{}, err
	}
	var state code.TurnQueueState
	if err := json.Unmarshal(data, &state); err != nil {
		return code.TurnQueueState{}, fmt.Errorf("parse turn queue: %w", err)
	}
	return state, nil
}

func (a *Agent) SaveTurnQueue(sessionID string, state code.TurnQueueState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return a.store.WriteArtifact(sessionID, turnQueueFile, data)
}
