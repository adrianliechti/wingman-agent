//go:build !windows

package shell

import (
	"os"
	"os/exec"

	"github.com/adrianliechti/go-cli/pty"
)

func startTTY(cmd *exec.Cmd) (*os.File, error) {
	cmd.Env = append(cmd.Env, "TERM=dumb")
	return pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 120})
}
