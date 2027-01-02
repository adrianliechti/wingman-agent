//go:build !windows && !js

package mcp

import (
	"errors"
	"os/exec"
	"syscall"
)

type processGroup struct {
	id int
}

func startProcessGroup(cmd *exec.Cmd) (*processGroup, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &processGroup{id: cmd.Process.Pid}, nil
}

func (g *processGroup) alive() bool {
	return !errors.Is(syscall.Kill(-g.id, 0), syscall.ESRCH)
}

func (g *processGroup) terminate() {
	_ = syscall.Kill(-g.id, syscall.SIGTERM)
}

func (g *processGroup) kill() {
	_ = syscall.Kill(-g.id, syscall.SIGKILL)
}

func (g *processGroup) release() {}
