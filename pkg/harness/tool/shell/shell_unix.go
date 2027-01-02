//go:build !windows && !js

package shell

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

var processStopGrace = time.Second

func setupProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func stopProcessGroup(cmd *exec.Cmd, cause error) error {
	if cmd.Process == nil {
		return nil
	}
	if errors.Is(cause, errForceStop) {
		return signalGroup(cmd.Process.Pid, syscall.SIGKILL)
	}
	return terminateGroup(cmd.Process.Pid)
}

func stopLeftovers(cmd *exec.Cmd) bool {
	return cmd.Process != nil && terminateGroup(cmd.Process.Pid) == nil
}

// os.ErrProcessDone for a group already gone keeps exec.Cmd from reporting a cancellation error.
func terminateGroup(pgid int) error {
	if err := signalGroup(pgid, syscall.SIGTERM); err != nil {
		return err
	}
	// A stopped job handles SIGTERM only once continued.
	_ = syscall.Kill(-pgid, syscall.SIGCONT)
	for deadline := time.Now().Add(processStopGrace); time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
			return nil
		}
	}
	if err := signalGroup(pgid, syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

func signalGroup(pgid int, signal syscall.Signal) error {
	if err := syscall.Kill(-pgid, signal); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}

func interruptProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
}
