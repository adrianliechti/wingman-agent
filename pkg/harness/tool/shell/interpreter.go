package shell

import (
	"context"
	"io"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// Interpreter runs commands where no program can be started, such as in a
// browser. A command reaches only what the interpreter offers, so the OS
// sandbox does not apply, and there is no wider access to ask for.
type Interpreter interface {
	// System returns the same non-nil filesystem for the interpreter's lifetime.
	// Use a pointer for stateful filesystems so callers can verify identity.
	System() vfs.System
	// Describe tells the model which shell and programs there are.
	Describe() string
	// Run waits for the command to end and stops it on context cancellation.
	// A command that ran and failed returns an error with an ExitCode() int method.
	Run(ctx context.Context, script Script) error
}

// Script is one command for an Interpreter.
type Script struct {
	Command string
	Dir     string
	Env     []string
	// Input is all that the command reads from its standard input.
	Input []byte
	// Stdout and Stderr accept writes from several goroutines.
	Stdout, Stderr io.Writer
}

// exitCoder is the error of a command that ran and failed.
type exitCoder interface {
	error
	ExitCode() int
}

func (o *Options) interpreter() Interpreter {
	if o == nil {
		return nil
	}
	return o.Interpreter
}

func (o *Options) files() vfs.System {
	if in := o.interpreter(); in != nil {
		return in.System()
	}
	return vfs.Host
}

// confined reports whether a command cannot reach beyond what it was given.
func confined(opts *Options) bool {
	return opts.interpreter() != nil || workspaceSandboxEnabled(opts)
}

// Exec and scheduled checks get identical inputs. Interpreters supply their
// own defaults such as HOME and never inherit this process's environment.
func (o *Options) runInterpreted(ctx context.Context, command, dir string, out io.Writer) error {
	var env []string
	if o.Environment != nil {
		env = o.Environment.Filter(nil)
	}
	env = environmentWithTemp(environmentTrace(ctx, env), o.TempDir)
	env = setEnvironment(env, "WINGMAN", "1")
	return o.Interpreter.Run(ctx, Script{Command: command, Dir: dir, Env: env, Stdout: out, Stderr: out})
}

// RunTool runs a model-generated script to completion under the same
// execution policy as exec. Callers approve the script before calling it.
func RunTool(ctx context.Context, command, workspace, dir string, out io.Writer, opts *Options) error {
	if opts.interpreter() != nil {
		if err := ensurePrivateTemp(opts); err != nil {
			return err
		}
		return opts.runInterpreted(ctx, command, dir, out)
	}
	cmd, err := ToolCommand(ctx, command, workspace, dir, opts)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}
