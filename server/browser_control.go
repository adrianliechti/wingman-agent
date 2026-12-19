package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	web "github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Only the authenticated desktop host calls this entry point. Route through
// the usual workspace and chat checks, then bind the window's Scout session
// instead of creating another one in the background process.
type browserControlKey struct{}

func (s *Server) ServeBrowserControl(w http.ResponseWriter, r *http.Request) {
	s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), browserControlKey{}, true)))
}

// The host sends one tool call at a time. The window can ask for review
// while executing it. IDs keep a canceled call's late responses separate.
type browserCommand struct {
	ID      uint64
	Args    map[string]any
	Verdict *tool.Verdict
	Cancel  bool
}

type browserReply struct {
	ID       uint64
	Approval *tool.Approval
	Result   tool.Result
	Error    string
}

type browserControl struct {
	ctx     context.Context
	conn    *websocket.Conn
	gate    chan struct{}
	replies chan browserReply
	id      uint64
}

func newBrowserControl(ctx context.Context, conn *websocket.Conn) *browserControl {
	return &browserControl{ctx: ctx, conn: conn, gate: make(chan struct{}, 1), replies: make(chan browserReply, 2)}
}

func (b *browserControl) serve(shared bool) {
	b.conn.SetReadLimit(2 * tool.MaxImageResultBytes)
	if wsjson.Write(b.ctx, b.conn, shared) != nil {
		return
	}
	b.gate <- struct{}{}
	for {
		var reply browserReply
		if wsjson.Read(b.ctx, b.conn, &reply) != nil {
			return
		}
		select {
		case b.replies <- reply:
		default:
			// There can be at most one outstanding review or result.
			// Never stop reading the socket on a late response.
			return
		}
	}
}

func (b *browserControl) send(cmd browserCommand) error {
	ctx, cancel := context.WithTimeout(b.ctx, 10*time.Second)
	defer cancel()
	return wsjson.Write(ctx, b.conn, cmd)
}

func (b *browserControl) Tool(elicit *tool.Elicitation) tool.Tool {
	return web.Tool(func(ctx context.Context, args map[string]any) (tool.Result, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(b.ctx, cancel)
		defer stop()
		select {
		case <-ctx.Done():
			return tool.Result{}, ctx.Err()
		case <-b.gate:
		}
		defer func() { b.gate <- struct{}{} }()
		if err := ctx.Err(); err != nil {
			return tool.Result{}, err
		}
		if args == nil {
			args = map[string]any{}
		}
		b.id++
		if err := b.send(browserCommand{ID: b.id, Args: args}); err != nil {
			return tool.Result{}, err
		}
		for {
			select {
			case <-ctx.Done():
				_ = b.send(browserCommand{ID: b.id, Cancel: true})
				return tool.Result{}, ctx.Err()
			case r := <-b.replies:
				if r.ID != b.id {
					continue
				}
				if r.Approval == nil {
					if r.Error != "" {
						return tool.Result{}, errors.New(r.Error)
					}
					return r.Result, nil
				}
				// Keep the original tool context (turn, permissions and deadline).
				if elicit == nil {
					_ = b.send(browserCommand{ID: b.id, Cancel: true})
					return tool.Result{}, errors.New("browser control unavailable")
				}
				verdict, err := elicit.Approve(ctx, *r.Approval)
				if err == nil {
					err = ctx.Err()
				}
				if err != nil {
					_ = b.send(browserCommand{ID: b.id, Cancel: true})
					return tool.Result{}, err
				}
				if err := b.send(browserCommand{ID: b.id, Verdict: &verdict}); err != nil {
					return tool.Result{}, err
				}
			}
		}
	})
}

// The window keeps reading while a call waits on the page or a review, so
// cancellation and host shutdown reach the tab even during navigation.
func serveBrowserCalls(ctx context.Context, conn *websocket.Conn, tab *web.Session) {
	var id uint64
	var cancel context.CancelFunc
	var verdicts chan tool.Verdict
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	for {
		var cmd browserCommand
		if wsjson.Read(ctx, conn, &cmd) != nil {
			return
		}
		switch {
		case cmd.Args != nil:
			if cancel != nil {
				cancel()
			}
			callCtx, stop := context.WithCancel(ctx)
			cancel, id = stop, cmd.ID
			verdicts = make(chan tool.Verdict, 1)
			go runBrowserCall(callCtx, conn, tab, cmd, verdicts)
		case cmd.ID != id || cancel == nil:
			continue
		case cmd.Cancel:
			cancel()
		case cmd.Verdict != nil:
			select {
			case verdicts <- *cmd.Verdict:
			default:
				return
			}
		}
	}
}

func runBrowserCall(ctx context.Context, conn *websocket.Conn, tab *web.Session, cmd browserCommand, verdicts <-chan tool.Verdict) {
	// Canceling a websocket write also closes the connection. Finish the
	// write under a separate deadline, even if this call was canceled.
	send := func(reply browserReply) error {
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return wsjson.Write(write, conn, reply)
	}
	control := tab.Tool(&tool.Elicitation{Review: func(ctx context.Context, a tool.Approval) (tool.Verdict, error) {
		if err := send(browserReply{ID: cmd.ID, Approval: &a}); err != nil {
			return tool.Verdict{}, err
		}
		select {
		case v := <-verdicts:
			return v, nil
		case <-ctx.Done():
			return tool.Verdict{}, ctx.Err()
		}
	}})
	result, err := control.Execute(ctx, cmd.Args)
	if ctx.Err() != nil {
		return
	}
	reply := browserReply{ID: cmd.ID, Result: result}
	if err != nil {
		reply.Error = err.Error()
	}
	_ = send(reply)
}
