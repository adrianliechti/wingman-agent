//go:build !windows

package shell

import (
	"context"
	"io"
	"os/exec"

	"github.com/adrianliechti/go-cli/pty"
)

const (
	ttyInSandbox = true
	ttyEOF       = "\x04"
)

// startTTY returns the terminal of cmd and what waits for cmd to end.
func startTTY(_ context.Context, cmd *exec.Cmd) (io.ReadWriteCloser, func() error, error) {
	master, err := pty.StartWithSize(cmd, &ttySize)
	return master, cmd.Wait, err
}
