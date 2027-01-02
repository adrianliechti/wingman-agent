package shell

import (
	"context"
	"errors"
	"io"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// Interpreter runs commands where no program can be started, such as in a
// browser. A command reaches only what the interpreter offers, so the OS
// sandbox does not apply, and there is no wider access to ask for.
type Interpreter interface {
	// FS holds the files that commands work on.
	FS() vfs.FS
	// Describe tells the model which shell and programs there are.
	Describe() string
	// Run returns once the command ended. The error of a command that ran and
	// failed has an ExitCode() int method, as *exec.ExitError does.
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

func (o *Options) files() vfs.FS {
	if in := o.interpreter(); in != nil {
		return in.FS()
	}
	return vfs.Host
}

// confined reports whether a command cannot reach beyond what it was given.
func confined(opts *Options) bool {
	return opts.interpreter() != nil || workspaceSandboxEnabled(opts)
}

// interpretedEnvironment leaves the variables of this process out. Those that
// matter to a command, such as HOME, are the interpreter's to define.
func interpretedEnvironment(ctx context.Context, opts *Options) []string {
	policy := EnvironmentPolicy{}
	if opts.Environment != nil {
		policy.Replace = opts.Environment.Replace
	}
	environment := environmentTrace(ctx, policy.Filter(nil))
	environment = environmentWithTemp(environment, opts.TempDir)
	return setEnvironment(environment, "WINGMAN", "1")
}

// Interpret runs a model-generated script to its end with the interpreter of
// opts. It reports false when opts has none.
func Interpret(ctx context.Context, command, dir string, out io.Writer, opts *Options) (bool, error) {
	in := opts.interpreter()
	if in == nil {
		return false, nil
	}
	if err := ensurePrivateTemp(opts); err != nil {
		return true, err
	}
	return true, in.Run(ctx, Script{Command: command, Dir: dir, Env: interpretedEnvironment(ctx, opts), Stdout: out, Stderr: out})
}

// interpret runs the command of run as part of the session.
func (s *execSession) interpret(ctx context.Context, in Interpreter, run execRun) error {
	err := in.Run(ctx, Script{Command: run.command, Dir: run.dir, Env: interpretedEnvironment(ctx, run.opts), Stdout: s, Stderr: s})
	if err != nil && ctx.Err() != nil {
		s.interrupted.Store(true)
	}
	return err
}

// noInput is the standard input of an interpreted command.
type noInput struct{}

func (noInput) Write([]byte) (int, error) {
	return 0, errors.New("commands take no input here; pass it in the command, such as with a here-document")
}

func (noInput) Close() error { return nil }
