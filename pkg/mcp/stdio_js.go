package mcp

import (
	"errors"
	"os/exec"
)

type processGroup struct{}

func startProcessGroup(*exec.Cmd) (*processGroup, error) {
	return nil, errors.New("a browser cannot start local MCP servers; use one with a URL")
}

func (*processGroup) alive() bool { return false }

func (*processGroup) terminate() {}

func (*processGroup) kill() {}

func (*processGroup) release() {}
