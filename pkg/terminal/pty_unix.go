//go:build !windows

package terminal

import (
	"math"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/adrianliechti/go-cli/pty"
)

const ptySupported = pty.Supported

const hangupGrace = 500 * time.Millisecond

// unixPTY runs the command in a new session so Close can signal its process group.
type unixPTY struct {
	cmd    *exec.Cmd
	master *os.File
	exited atomic.Bool
}

// winsize also has the size in pixels, which programs need to show pictures.
// Clients tell only columns and rows, so it is the one of the web UI's
// terminals on a high-density display.
func winsize(cols, rows int) *pty.Winsize {
	const width, height = 15, 33
	return &pty.Winsize{
		Cols: uint16(cols), Rows: uint16(rows),
		X: uint16(min(cols*width, math.MaxUint16)), Y: uint16(min(rows*height, math.MaxUint16)),
	}
}

func startPTY(spec CommandSpec, cols, rows int) (Terminal, error) {
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = commandEnv(spec.Env)

	master, err := pty.StartWithSize(cmd, winsize(cols, rows))
	if err != nil {
		return nil, err
	}

	return &unixPTY{cmd: cmd, master: master}, nil
}

func (p *unixPTY) Read(b []byte) (int, error)  { return p.master.Read(b) }
func (p *unixPTY) Write(b []byte) (int, error) { return p.master.Write(b) }

func (p *unixPTY) Resize(cols, rows int) error {
	return pty.Setsize(p.master, winsize(cols, rows))
}

func (p *unixPTY) ProcessID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *unixPTY) HasForegroundProcess() bool {
	if p.master == nil || p.cmd.Process == nil {
		return false
	}
	foregroundGroup, err := pty.ForegroundProcessGroup(p.master)
	return err == nil && foregroundGroup > 0 && foregroundGroup != p.cmd.Process.Pid
}

func (p *unixPTY) Wait() error {
	err := p.cmd.Wait()
	p.exited.Store(true)
	return err
}

func (p *unixPTY) Close() error {
	if p.cmd.Process != nil && !p.exited.Load() {
		waitForJobExec(p.cmd.Process.Pid)
		// A shell passes SIGHUP on to its jobs, which live in other process groups; SIGKILL would orphan them.
		if !p.exited.Load() && syscall.Kill(-p.cmd.Process.Pid, syscall.SIGHUP) == nil {
			for deadline := time.Now().Add(hangupGrace); !p.exited.Load() && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond)
			}
		}
		if !p.exited.Load() {
			if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err != nil {
				_ = p.cmd.Process.Kill()
			}
		}
	}
	return p.master.Close()
}
