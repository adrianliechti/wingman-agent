package shell

import (
	"errors"
	"os/exec"
)

// A browser starts no processes; commands run in an Interpreter.

func setupProcessGroup(*exec.Cmd) {}

func stopProcessGroup(*exec.Cmd, error) error { return errors.ErrUnsupported }

func stopLeftovers(*exec.Cmd) bool { return false }

func interruptProcessGroup(*exec.Cmd) error { return errors.ErrUnsupported }
