package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

// queuePeer feeds a Connection frames through a pipe, whose writes return
// only once the connection has read them.
func queuePeer(t *testing.T, stall time.Duration, handler MethodHandler) (c *Connection, frames *io.PipeWriter, out *bufio.Scanner) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	c = newConnection(outW, inR)
	c.handler = handler
	if stall > 0 {
		c.stall = stall
	}
	c.start()
	out = bufio.NewScanner(outR)
	out.Buffer(nil, maxFrameSize)
	return c, inW, out
}

func TestConnectionHoldsThePeerBackWhileTheQueueIsFull(t *testing.T) {
	const total = 3 * maxQueuedNotifications
	gate := make(chan struct{})
	var handled []int
	done := make(chan struct{})
	c, frames, _ := queuePeer(t, 0, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		<-gate
		var n int
		_ = json.Unmarshal(params, &n)
		handled = append(handled, n)
		if n == total-1 {
			close(done)
		}
		return nil, nil
	})

	var written atomic.Int64
	writeErr := make(chan error, 1)
	go func() {
		for i := range total {
			if _, err := fmt.Fprintf(frames, `{"jsonrpc":"2.0","method":"n","params":%d}`+"\n", i); err != nil {
				writeErr <- err
				return
			}
			written.Add(1)
		}
		writeErr <- nil
	}()

	// With its handler held, the connection takes one notification to run and
	// a full queue, and then stops reading.
	deadline := time.Now().Add(5 * time.Second)
	for written.Load() < maxQueuedNotifications+1 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d frames were read", written.Load())
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := written.Load(); got > maxQueuedNotifications+2 {
		t.Fatalf("%d frames were read with the handler held; the queue holds %d", got, maxQueuedNotifications)
	}
	select {
	case <-c.Done():
		t.Fatalf("connection closed on a full queue: %v", c.Err())
	default:
	}

	close(gate)
	if err := receive(t, writeErr); err != nil {
		t.Fatal(err)
	}
	receive(t, done)
	if len(handled) != total {
		t.Fatalf("handled %d of %d notifications", len(handled), total)
	}
	for i, n := range handled {
		if n != i {
			t.Fatalf("notification %d was handled at place %d", n, i)
		}
	}
	if err := c.Err(); err != nil {
		t.Fatalf("connection closed: %v", err)
	}
}

func TestConnectionClosesWhenAFullQueueStalls(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c, frames, _ := queuePeer(t, 50*time.Millisecond, func(context.Context, string, json.RawMessage) (any, error) {
		<-release
		return nil, nil
	})
	go func() {
		for {
			if _, err := io.WriteString(frames, `{"jsonrpc":"2.0","method":"n"}`+"\n"); err != nil {
				return
			}
		}
	}()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled handler kept the connection open")
	}
	if !errors.Is(c.Err(), errQueueStalled) {
		t.Fatalf("cause = %v", c.Err())
	}
}

// A handler that waits for the peer's answer needs the stream read past a
// full queue: the answer comes after the notifications that fill it.
func TestConnectionReadsPastAFullQueueForABlockedHandler(t *testing.T) {
	const later = 2 * maxQueuedNotifications
	var answer string
	var handled atomic.Int64
	done := make(chan struct{})
	var c *Connection
	c, frames, out := queuePeer(t, 0, func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "ask" {
			reply, err := SendRequest[string](c, ctx, "question", nil)
			if err != nil {
				t.Errorf("question: %v", err)
			}
			answer = reply
		}
		if handled.Add(1) == later+1 {
			close(done)
		}
		return nil, nil
	})

	if _, err := io.WriteString(frames, `{"jsonrpc":"2.0","method":"ask"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if !out.Scan() {
		t.Fatalf("no request from the handler: %v", out.Err())
	}
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.Unmarshal(out.Bytes(), &request); err != nil || request.Method != "question" {
		t.Fatalf("request = %s (%v)", out.Bytes(), err)
	}

	written := make(chan error, 1)
	go func() {
		for range later {
			if _, err := io.WriteString(frames, `{"jsonrpc":"2.0","method":"n"}`+"\n"); err != nil {
				written <- err
				return
			}
		}
		_, err := fmt.Fprintf(frames, `{"jsonrpc":"2.0","id":%s,"result":"yes"}`+"\n", request.ID)
		written <- err
	}()
	if err := receive(t, written); err != nil {
		t.Fatal(err)
	}
	receive(t, done)
	if answer != "yes" {
		t.Fatalf("answer = %q", answer)
	}
	if err := c.Err(); err != nil {
		t.Fatalf("connection closed: %v", err)
	}
}
