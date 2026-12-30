// Package login runs the login commands of agents' CLIs.
package login

import (
	"context"
	"errors"
	"os/exec"
	"strings"
)

// Run runs cmd, which was made with ctx, and fails with the last line it
// printed. It leaves out lines with a URL: a login page belongs to one attempt.
func Run(ctx context.Context, cmd *exec.Cmd) error {
	output, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for line := range strings.Lines(string(output)) {
		if line = strings.TrimSpace(line); line != "" && !strings.Contains(line, "://") {
			err = errors.New(line)
		}
	}
	return err
}
