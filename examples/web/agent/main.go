//go:build js

// Command agent is the Wingman coding agent as a Web Worker runs it. It talks
// ACP with the page, reads files through package os, which the worker points at
// its own filesystem, and runs commands in the shell that the worker offers.
//
// The worker passes both ends in a global named "wingman"; see ui/agent.js.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp/server"
	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "wingman:", err)
		os.Exit(1)
	}
}

func run() error {
	host := js.Global().Get("wingman")
	cfg, err := agent.DefaultConfig()
	if err != nil {
		return err
	}
	cfg.Interpreter = workerShell{host.Get("shell")}
	if err := startRepository(cfg.System()); err != nil {
		fmt.Fprintln(os.Stderr, "wingman: start a Git repository:", err)
	}

	in := newInbox()
	receive := js.FuncOf(func(_ js.Value, args []js.Value) any {
		in.add(args[0].String())
		return nil
	})
	defer receive.Release()
	host.Call("ready", receive)
	return server.RunWithConfig(context.Background(), cfg, in, &outbox{send: host.Get("send")})
}

// startRepository makes the workspace a Git repository with an empty commit.
// Helper agents can work in a checkout of their own only in one that has some.
func startRepository(fsys vfs.System) error {
	dir, err := vfs.Abs(fsys, ".")
	if err != nil {
		return err
	}
	if state, err := changes.ReadState(fsys, dir); err == nil && state.Head != "" {
		return nil
	}
	repo, err := changes.OpenRepository(fsys, dir)
	if errors.Is(err, changes.ErrNotGitRepository) {
		repo, err = changes.CreateRepository(fsys, dir)
	}
	if err != nil {
		return err
	}
	defer repo.Close()
	worktree, err := repo.Worktree()
	if err != nil {
		return err
	}
	_, err = worktree.Commit("Start", &git.CommitOptions{
		Author:            &object.Signature{Name: "Wingman", Email: "wingman@localhost", When: time.Now()},
		AllowEmptyCommits: true,
	})
	return err
}

// inbox holds the messages of the page until the agent reads them. Adding one
// must not wait, because nothing else happens in the worker meanwhile.
type inbox struct {
	mu    sync.Mutex
	added *sync.Cond
	data  bytes.Buffer
}

func newInbox() *inbox {
	b := &inbox{}
	b.added = sync.NewCond(&b.mu)
	return b
}

func (b *inbox) add(message string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data.WriteString(message)
	b.data.WriteByte('\n')
	b.added.Signal()
}

func (b *inbox) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.data.Len() == 0 {
		b.added.Wait()
	}
	return b.data.Read(p)
}

// outbox sends each line to the page as one message.
type outbox struct {
	send js.Value
	rest []byte
}

func (b *outbox) Write(p []byte) (int, error) {
	b.rest = append(b.rest, p...)
	for {
		line, rest, ok := bytes.Cut(b.rest, []byte("\n"))
		if !ok {
			return len(p), nil
		}
		b.send.Invoke(string(line))
		b.rest = rest
	}
}

// workerShell runs commands in the shell of the worker, which works on the same
// files as package os does here.
type workerShell struct{ js.Value }

func (workerShell) System() vfs.System { return vfs.Host }

func (s workerShell) Describe() string { return s.Get("description").String() }

func (s workerShell) Run(ctx context.Context, script shell.Script) error {
	env := map[string]any{}
	for _, entry := range script.Env {
		name, value, _ := strings.Cut(entry, "=")
		env[name] = value
	}
	controller := js.Global().Get("AbortController").New()
	stop := context.AfterFunc(ctx, func() { controller.Call("abort") })
	defer stop()

	result, err := await(s.Call("run", script.Command, map[string]any{
		"dir": script.Dir, "env": env, "input": string(script.Input), "signal": controller.Get("signal"),
	}))
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil {
		return err
	}
	if _, err := script.Stdout.Write(goBytes(result.Get("stdout"))); err != nil {
		return err
	}
	if _, err := script.Stderr.Write(goBytes(result.Get("stderr"))); err != nil {
		return err
	}
	if code := result.Get("exitCode").Int(); code != 0 {
		return exitError(code)
	}
	return nil
}

type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitError) ExitCode() int { return int(e) }

func goBytes(array js.Value) []byte {
	data := make([]byte, array.Length())
	js.CopyBytesToGo(data, array)
	return data
}

func await(promise js.Value) (js.Value, error) {
	type settled struct {
		value js.Value
		err   error
	}
	done := make(chan settled, 1)
	resolve := js.FuncOf(func(_ js.Value, args []js.Value) any {
		done <- settled{value: args[0]}
		return nil
	})
	defer resolve.Release()
	reject := js.FuncOf(func(_ js.Value, args []js.Value) any {
		done <- settled{err: errors.New(js.Global().Get("String").Invoke(args[0]).String())}
		return nil
	})
	defer reject.Release()
	promise.Call("then", resolve, reject)
	result := <-done
	return result.value, result.err
}
