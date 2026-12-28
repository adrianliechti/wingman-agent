package mcp

import (
	"errors"
	"time"
)

type State string

const (
	StatePending       State = "pending"
	StateConnecting    State = "connecting"
	StateConnected     State = "connected"
	StateFailed        State = "failed"
	StateUnapproved    State = "unapproved"
	StateLoginRequired State = "login_required"
	StateDisconnected  State = "disconnected"
	StateDisabled      State = "disabled"
	StateStopped       State = "stopped"
)

type Status struct {
	State State
	Error string

	ConnectDuration time.Duration
}

// Status reports how far a configured server got; one never tried is pending.
func (m *Manager) Status(name string) Status {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if state, ok := m.held[name]; ok {
		return Status{State: state}
	}
	if status, ok := m.status[name]; ok {
		return status
	}
	return Status{State: StatePending}
}

func (m *Manager) SetStatusChangedHandler(handler func()) {
	if handler == nil {
		m.statusChanged.Store(nil)
		return
	}
	m.statusChanged.Store(&handler)
}

func (m *Manager) setStatus(name string, state State, err error, took time.Duration) {
	status := Status{State: state, ConnectDuration: took}
	if err != nil {
		status.Error = Redact(err).Error()
	}

	m.mu.Lock()
	changed := m.status[name] != status
	m.status[name] = status
	m.mu.Unlock()

	if changed {
		m.notifyStatus()
	}
}

func (m *Manager) notifyStatus() {
	if handler := m.statusChanged.Load(); handler != nil {
		(*handler)()
	}
}

func (m *Manager) setFailed(name string, err error, took time.Duration) {
	state := StateFailed
	if errors.Is(err, ErrLoginRequired) {
		state = StateLoginRequired
	}
	m.setStatus(name, state, err, took)
}
