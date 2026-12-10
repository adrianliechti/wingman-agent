//go:build !windows

package terminal

import (
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const ptySupported = true

const hangupGrace = 500 * time.Millisecond

// unixPTY runs a command under a creack/pty master, in its own session so the
// whole foreground process group can be signalled on close.
type unixPTY struct {
	cmd    *exec.Cmd
	master *os.File
	exited atomic.Bool

	// ioctls read the descriptor, which Close releases for reuse.
	mu     sync.Mutex
	closed bool
}

func startPTY(spec CommandSpec, cols, rows int) (Terminal, error) {
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = commandEnv(spec.Env)

	// StartWithSize sets Setsid/Setctty, so the child is a session leader and its
	// pgid equals its pid — Close can signal the whole group.
	cmd.SysProcAttr = &syscall.SysProcAttr{}

	master, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}

	return &unixPTY{cmd: cmd, master: master}, nil
}

func (p *unixPTY) Read(b []byte) (int, error)  { return p.master.Read(b) }
func (p *unixPTY) Write(b []byte) (int, error) { return p.master.Write(b) }

func (p *unixPTY) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return os.ErrClosed
	}
	return pty.Setsize(p.master, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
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
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	foregroundGroup, err := unix.IoctlGetInt(int(p.master.Fd()), unix.TIOCGPGRP)
	return err == nil && foregroundGroup > 0 && foregroundGroup != p.cmd.Process.Pid
}

func (p *unixPTY) Wait() error {
	err := p.cmd.Wait()
	p.exited.Store(true)
	return err
}

func (p *unixPTY) Close() error {
	if p.cmd.Process != nil && !p.exited.Load() {
		// A shell passes SIGHUP on to its jobs, which live in other process groups; SIGKILL would orphan them.
		if syscall.Kill(-p.cmd.Process.Pid, syscall.SIGHUP) == nil {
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
	// Closing the master waits for a write the process never reads, which ends only with the process.
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return p.master.Close()
}
