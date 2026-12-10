package codex

import (
	"context"
	"fmt"
	"io"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

const clientWriteTimeout = acp.WriteTimeout

// The ACP connection checks contexts before writes, but an io.Writer can then
// block indefinitely. Bound the stdio write itself and retire a broken transport.
func newClientWriter(w io.Writer) *acp.ConnectionWriter {
	return acp.NewConnectionWriter(w, clientWriteTimeout)
}

// Also honor cancellation when an embedding host supplies its own ACP
// connection. Its calls may be waiting to acquire a shared write mutex.
func callClient[T any](ctx context.Context, conn acp.ClientConnection, call func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := call()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-conn.Done():
		return zero, fmt.Errorf("ACP client disconnected")
	}
}

func notifyClient(ctx context.Context, conn acp.ClientConnection, sid acp.SessionId, update acp.SessionUpdate) error {
	ctx, cancel := context.WithTimeout(ctx, clientWriteTimeout)
	defer cancel()
	_, err := callClient(ctx, conn, func() (struct{}, error) {
		return struct{}{}, conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: update})
	})
	return err
}
