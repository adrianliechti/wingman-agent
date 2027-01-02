package process

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// Stdio owns a child process. The caller owns the streams and can keep
// draining the last frames from Stdout after Done closes.
type Stdio struct {
	Stdin   io.WriteCloser
	Stdout  io.ReadCloser
	Done    <-chan struct{}
	process *os.Process
}

// StartStdio starts a long-lived protocol server with an explicit environment.
func StartStdio(dir, program string, args, env []string) (*Stdio, error) {
	cmd := exec.Command(program, args...)
	Hide(cmd)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = 2 * time.Second
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	// Own stdout so Wait observes process death even if a grandchild
	// inherited the output pipe.
	stdout, writer, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	cmd.Stdout = writer
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start: %w", err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	return &Stdio{Stdin: stdin, Stdout: stdout, Done: done, process: cmd.Process}, nil
}

// Stop gives the process time to exit after the caller closes the streams.
func (s *Stdio) Stop(grace time.Duration) {
	if s == nil {
		return
	}
	select {
	case <-s.Done:
	case <-time.After(grace):
		_ = s.process.Kill()
		<-s.Done
	}
}
