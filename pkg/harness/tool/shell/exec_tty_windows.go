package shell

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/adrianliechti/go-cli/pty"
)

const (
	// The launcher of the sandbox, and not the program in the terminal, starts
	// a command in the sandbox.
	ttyInSandbox = false
	// Ctrl+Z ends the input as a line of its own.
	ttyEOF = "\x1a\r"
)

// startTTY returns the terminal of cmd and what waits for cmd to end.
func startTTY(ctx context.Context, cmd *exec.Cmd) (io.ReadWriteCloser, func() error, error) {
	// Read-Host and other prompts work in a terminal.
	cmd.Args = slices.DeleteFunc(cmd.Args, func(arg string) bool { return arg == "-NonInteractive" })
	// Without its attributes, the command gets the console of the terminal and
	// Ctrl+C. The terminal takes no context, so stop the command here.
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	stop := cmd.Cancel
	cmd.Cancel = nil
	terminal, err := pty.StartTerminal(cmd, ttySize)
	if err != nil {
		return nil, nil, err
	}
	stopped := make(chan struct{})
	release := context.AfterFunc(ctx, func() {
		defer close(stopped)
		_ = stop()
	})
	return windowsTTY{terminal}, func() error {
		err := terminal.Wait()
		// As with exec.Cmd, a stop is complete once the command has ended.
		if !release() {
			<-stopped
		}
		return err
	}, nil
}

type windowsTTY struct{ *pty.Terminal }

func (t windowsTTY) Read(p []byte) (int, error) {
	n, err := t.Terminal.Read(p)
	// Newer consoles wait seconds for the terminal to tell what it can do.
	if bytes.Contains(p[:n], []byte("\x1b[c")) {
		_, _ = t.Terminal.Write([]byte("\x1b[?62c"))
	}
	return n, err
}

// Write sends line breaks as the Enter key.
func (t windowsTTY) Write(p []byte) (int, error) {
	keys := strings.NewReplacer("\r\n", "\r", "\n", "\r").Replace(string(p))
	if _, err := io.WriteString(t.Terminal, keys); err != nil {
		return 0, err
	}
	return len(p), nil
}
