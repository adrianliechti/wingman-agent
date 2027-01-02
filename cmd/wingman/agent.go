package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/code/agents"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// agentHost owns the CLI workspace and telemetry; telemetry flushes after the agent and workspace close.
type agentHost struct {
	agent     code.Agent
	workspace *code.Workspace // nil for an agent of another computer
	devices   *device.Client  // for such an agent
	// builtin is false for another agent's CLI, which brings its own tools.
	builtin   bool
	telemetry *telemetry.Telemetry
	closeOnce sync.Once
	closeErr  error
}

// newAgentHost starts an agent. A sessionID is that of a session to continue.
func newAgentHost(ctx context.Context, workDir, name, sessionID string, tui bool) (*agentHost, error) {
	if name, ok := parseRemoteName(name); ok {
		return newRemoteHost(ctx, workDir, name, sessionID != "" && sessionID != "latest", tui)
	}
	ws, err := code.NewWorkspace(vfs.Host, workDir)
	if err != nil {
		return nil, err
	}
	host := &agentHost{workspace: ws}
	if id := agents.ID(name); id == "" || id == code.BuiltinAgentName {
		var cfg agent.Config
		if cfg, err = agent.DefaultConfig(); err == nil {
			host.telemetry = cfg.Telemetry
			host.agent = agent.New(ws, cfg, nil)
			host.builtin = true
		}
	} else {
		host.agent, err = agents.NewExternal(ctx, ws, id)
	}
	if err != nil {
		_ = host.Close()
		return nil, err
	}
	return host, nil
}

func (h *agentHost) Close() error {
	h.closeOnce.Do(func() {
		if h.agent != nil {
			h.closeErr = h.agent.Close()
		}
		if h.workspace != nil {
			h.workspace.Close()
		}
		if h.devices != nil {
			h.devices.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.closeErr = errors.Join(h.closeErr, h.telemetry.Shutdown(ctx))
	})
	return h.closeErr
}
