package mcp

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	stdioExitGrace = time.Second
	stdioTermGrace = 2 * time.Second
	stdioKillGrace = time.Second

	discoverTimeout = 3 * time.Second
)

// stdioTransport runs a server in its own process group, so closing it also ends what npx or uvx started.
type stdioTransport struct {
	cmd     *exec.Cmd
	started bool
}

func (t *stdioTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	stdin, err := t.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := t.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	group, err := startProcessGroup(t.cmd)
	if err != nil {
		return nil, err
	}
	t.started = true

	p := &stdioProcess{stdin: stdin, stdout: stdout, group: group, exited: make(chan struct{})}
	go func() {
		// Process.Wait, unlike Cmd.Wait, leaves the pipes to a server whose launcher exited early.
		_, _ = t.cmd.Process.Wait()
		close(p.exited)
	}()

	conn, err := (&mcp.IOTransport{Reader: io.NopCloser(stdout), Writer: p}).Connect(ctx)
	if err != nil {
		_ = p.Close()
		return nil, err
	}
	return &probeConn{Connection: conn, timeout: discoverTimeout}, nil
}

type stdioProcess struct {
	stdin  io.WriteCloser
	stdout io.Closer
	group  *processGroup
	exited chan struct{}

	once sync.Once
}

func (p *stdioProcess) Write(b []byte) (int, error) {
	return p.stdin.Write(b)
}

// Close applies the stdio shutdown of the MCP specification to the whole process group.
func (p *stdioProcess) Close() error {
	p.once.Do(func() {
		_ = p.stdin.Close()
		if !p.waitGone(stdioExitGrace) {
			p.group.terminate()
			if !p.waitGone(stdioTermGrace) {
				p.group.kill()
				p.waitGone(stdioKillGrace)
			}
		}
		p.group.release()
		_ = p.stdout.Close()
	})
	return nil
}

func (p *stdioProcess) waitGone(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for !p.gone() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

func (p *stdioProcess) gone() bool {
	select {
	case <-p.exited:
		return !p.group.alive()
	default:
		return false
	}
}

var errDiscoverTimeout = errors.New("server/discover timed out")

// probeConn answers a server/discover that older servers ignore, so go-sdk falls back to initialize in place.
type probeConn struct {
	mcp.Connection
	timeout time.Duration

	mu        sync.Mutex
	probe     *jsonrpc.ID
	expired   []jsonrpc.ID
	reply     *jsonrpc.Response
	interrupt context.CancelCauseFunc
}

func (c *probeConn) Write(ctx context.Context, msg jsonrpc.Message) error {
	if req, ok := msg.(*jsonrpc.Request); ok && req.IsCall() && req.Method == "server/discover" {
		id := req.ID
		c.mu.Lock()
		c.probe = &id
		c.mu.Unlock()
		time.AfterFunc(c.timeout, func() { c.expire(id) })
	}
	return c.Connection.Write(ctx, msg)
}

func (c *probeConn) expire(id jsonrpc.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.probe == nil || *c.probe != id {
		return
	}
	c.probe = nil
	c.expired = append(c.expired, id)
	c.reply = &jsonrpc.Response{ID: id, Error: &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: errDiscoverTimeout.Error()}}
	if c.interrupt != nil {
		c.interrupt(errDiscoverTimeout)
	}
}

func (c *probeConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	for {
		c.mu.Lock()
		if reply := c.reply; reply != nil {
			c.reply = nil
			c.mu.Unlock()
			return reply, nil
		}
		readCtx, interrupt := context.WithCancelCause(ctx)
		c.interrupt = interrupt
		c.mu.Unlock()

		msg, err := c.Connection.Read(readCtx)

		c.mu.Lock()
		c.interrupt = nil
		interrupt(nil)
		if err != nil {
			c.mu.Unlock()
			if ctx.Err() == nil && errors.Is(err, context.Canceled) && errors.Is(context.Cause(readCtx), errDiscoverTimeout) {
				continue
			}
			return nil, err
		}
		if resp, ok := msg.(*jsonrpc.Response); ok {
			if c.probe != nil && *c.probe == resp.ID {
				c.probe = nil
			} else if i := slices.Index(c.expired, resp.ID); i >= 0 {
				c.expired = slices.Delete(c.expired, i, i+1)
				c.mu.Unlock()
				continue
			}
		}
		c.mu.Unlock()
		return msg, nil
	}
}

func (c *probeConn) DropResponse(id jsonrpc.ID) {
	if dropper, ok := c.Connection.(interface{ DropResponse(jsonrpc.ID) }); ok {
		dropper.DropResponse(id)
	}
}
