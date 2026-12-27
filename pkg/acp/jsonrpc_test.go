package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rawPeer is the other end of a Connection as bare lines, so a test decides
// the exact frames and their order.
type rawPeer struct {
	t     *testing.T
	conn  net.Conn
	lines *bufio.Scanner
}

func newRawPeer(t *testing.T, handler MethodHandler) (*Connection, *rawPeer) {
	t.Helper()
	near, far := net.Pipe()
	t.Cleanup(func() { _ = far.Close(); _ = near.Close() })
	_ = far.SetDeadline(time.Now().Add(5 * time.Second))
	lines := bufio.NewScanner(far)
	lines.Buffer(nil, maxFrameSize)
	return NewConnection(handler, near, near), &rawPeer{t: t, conn: far, lines: lines}
}

// write sends one frame. It returns once the connection has read it, and so
// has finished reading every frame before it.
func (p *rawPeer) write(frame string) {
	p.t.Helper()
	if _, err := io.WriteString(p.conn, frame+"\n"); err != nil {
		p.t.Fatalf("write %s: %v", frame, err)
	}
}

func (p *rawPeer) read() map[string]json.RawMessage {
	p.t.Helper()
	if !p.lines.Scan() {
		p.t.Fatalf("read: %v", p.lines.Err())
	}
	var frame map[string]json.RawMessage
	if err := json.Unmarshal(p.lines.Bytes(), &frame); err != nil {
		p.t.Fatalf("invalid frame %s: %v", p.lines.Bytes(), err)
	}
	if string(frame["jsonrpc"]) != `"2.0"` {
		p.t.Fatalf("frame without a version: %s", p.lines.Bytes())
	}
	return frame
}

func frameError(t *testing.T, frame map[string]json.RawMessage) RequestError {
	t.Helper()
	var failure RequestError
	if frame["error"] == nil || json.Unmarshal(frame["error"], &failure) != nil {
		t.Fatalf("frame without an error: %s", frame)
	}
	if _, ok := frame["result"]; ok {
		t.Fatalf("frame with an error and a result: %s", frame)
	}
	return failure
}

// receive waits for a value a handler sends.
func receive[T any](t *testing.T, from <-chan T) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func TestConnectionHandlesNotificationsOneAtATimeInArrivalOrder(t *testing.T) {
	const count = 200
	var running, overlaps atomic.Int32
	var mu sync.Mutex
	var handled []string
	var arrivals []uint64
	finished := make(chan struct{})
	_, peer := newRawPeer(t, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if running.Add(1) != 1 {
			overlaps.Add(1)
		}
		defer running.Add(-1)
		if method == "slow" {
			time.Sleep(time.Millisecond)
		}
		mu.Lock()
		handled = append(handled, string(params))
		arrivals = append(arrivals, Arrival(ctx))
		done := len(handled) == count
		mu.Unlock()
		if done {
			close(finished)
		}
		// The result of a notification goes nowhere, and neither does its error.
		return "ignored", errors.New("ignored")
	})
	var want []string
	for i := range count {
		method := "fast"
		if i%20 == 0 {
			method = "slow"
		}
		peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","method":%q,"params":%d}`, method, i))
		want = append(want, fmt.Sprint(i))
	}
	receive(t, finished)
	if !slices.Equal(handled, want) || overlaps.Load() != 0 {
		t.Fatalf("%d notifications overlapped; order: %v", overlaps.Load(), handled)
	}
	if !slices.IsSorted(arrivals) || arrivals[0] != 1 || arrivals[count-1] != count {
		t.Fatalf("arrivals = %v", arrivals)
	}
	// Nothing was answered: the next frame answers the request that follows.
	peer.write(`{"jsonrpc":"2.0","id":1,"method":"last"}`)
	if frame := peer.read(); string(frame["id"]) != "1" {
		t.Fatalf("a notification was answered: %s", frame)
	}
}

func TestConnectionStartsRequestsAfterEarlierNotifications(t *testing.T) {
	events := make(chan string, 16)
	gates := map[string]chan struct{}{"first": make(chan struct{}), "request": make(chan struct{})}
	_, peer := newRawPeer(t, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		events <- method + " starts"
		if gate := gates[method]; gate != nil {
			<-gate
		}
		events <- method + " ends"
		return method, nil
	})
	peer.write(`{"jsonrpc":"2.0","method":"first"}`)
	if got := receive(t, events); got != "first starts" {
		t.Fatal(got)
	}
	peer.write(`{"jsonrpc":"2.0","id":1,"method":"request"}`)
	peer.write(`{"jsonrpc":"2.0","method":"second"}`)
	// The connection has read all three. The request arrived while the first
	// notification was still being handled, so it has to wait.
	select {
	case got := <-events:
		t.Fatalf("%s before the first notification ended", got)
	case <-time.After(20 * time.Millisecond):
	}
	close(gates["first"])
	if got := receive(t, events); got != "first ends" {
		t.Fatal(got)
	}
	// From here the request runs beside the notification that arrived after
	// it: neither waits for the other.
	got := []string{receive(t, events), receive(t, events), receive(t, events)}
	slices.Sort(got)
	if want := []string{"request starts", "second ends", "second starts"}; !slices.Equal(got, want) {
		t.Fatalf("events while the request runs: %v", got)
	}
	close(gates["request"])
	if frame := peer.read(); string(frame["id"]) != "1" || string(frame["result"]) != `"request"` {
		t.Fatalf("response = %s", frame)
	}
}

func TestConnectionCallReturnsAfterEarlierNotifications(t *testing.T) {
	gate := make(chan struct{})
	var mu sync.Mutex
	var handled []string
	conn, peer := newRawPeer(t, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "first" {
			<-gate
		}
		mu.Lock()
		handled = append(handled, method)
		mu.Unlock()
		return nil, nil
	})
	type outcome struct {
		result  string
		err     error
		handled []string
	}
	returned := make(chan outcome, 1)
	go func() {
		result, err := SendRequest[string](conn, t.Context(), "ask", map[string]int{"n": 1})
		mu.Lock()
		defer mu.Unlock()
		returned <- outcome{result, err, slices.Clone(handled)}
	}()
	request := peer.read()
	if string(request["method"]) != `"ask"` || string(request["params"]) != `{"n":1}` {
		t.Fatalf("request = %s", request)
	}
	peer.write(`{"jsonrpc":"2.0","method":"first"}`)
	peer.write(`{"jsonrpc":"2.0","method":"second"}`)
	peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"answer"}`, request["id"]))
	peer.write(`{"jsonrpc":"2.0","method":"third"}`)
	// The response has been read, but two notifications arrived before it.
	select {
	case got := <-returned:
		t.Fatalf("the call returned %+v before the notifications ahead of its response were handled", got)
	case <-time.After(20 * time.Millisecond):
	}
	close(gate)
	got := receive(t, returned)
	if got.err != nil || got.result != "answer" {
		t.Fatalf("call = %+v", got)
	}
	if len(got.handled) < 2 || got.handled[0] != "first" || got.handled[1] != "second" {
		t.Fatalf("handled when the call returned: %v", got.handled)
	}
}

// A notification handler that calls the peer cannot wait for itself, nor for
// the notifications queued behind it. And while it waits, the peer's requests
// are let through: the peer may need one answered to answer the call.
func TestConnectionCallFromInsideANotificationHandler(t *testing.T) {
	var conn *Connection
	events := make(chan string, 16)
	ready := make(chan struct{})
	conn, peer := newRawPeer(t, func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		<-ready
		switch method {
		case "notify":
			answer, err := SendRequest[string](conn, ctx, "ask", nil)
			events <- fmt.Sprintf("ask answered %q %v", answer, err)
		case "second":
			events <- "second handled"
		case "need":
			events <- "need handled"
			return "given", nil
		}
		return nil, nil
	})
	close(ready)
	peer.write(`{"jsonrpc":"2.0","method":"notify"}`)
	ask := peer.read()
	if string(ask["method"]) != `"ask"` {
		t.Fatalf("frame = %s", ask)
	}
	peer.write(`{"jsonrpc":"2.0","method":"second"}`)
	// The request arrives after two notifications that have not been handled.
	// It runs all the same, because the first of them waits for the peer.
	peer.write(`{"jsonrpc":"2.0","id":"need-1","method":"need"}`)
	if got := receive(t, events); got != "need handled" {
		t.Fatal(got)
	}
	if frame := peer.read(); string(frame["id"]) != `"need-1"` || string(frame["result"]) != `"given"` {
		t.Fatalf("response = %s", frame)
	}
	peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"answer"}`, ask["id"]))
	if got := receive(t, events); got != `ask answered "answer" <nil>` {
		t.Fatal(got)
	}
	if got := receive(t, events); got != "second handled" {
		t.Fatal(got)
	}
}

func TestConnectionCancelRequestEndsTheHandler(t *testing.T) {
	started := make(chan string, 4)
	causes := make(chan error, 4)
	_, peer := newRawPeer(t, func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		started <- method
		switch method {
		case "obedient":
			<-ctx.Done()
			causes <- context.Cause(ctx)
			return nil, ctx.Err()
		case "wrapping":
			<-ctx.Done()
			return nil, fmt.Errorf("backend: %w", ctx.Err())
		case "stubborn":
			<-ctx.Done()
			return "finished anyway", nil
		}
		return nil, nil
	})
	peer.write(`{"jsonrpc":"2.0","id":7,"method":"obedient"}`)
	peer.write(`{"jsonrpc":"2.0","id":"a<b","method":"wrapping"}`)
	peer.write(`{"jsonrpc":"2.0","id":9,"method":"stubborn"}`)
	for range 3 {
		receive(t, started)
	}
	// Requests this side does not know, or that are spelled wrongly, cancel nothing.
	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":"7"}}`)
	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":70}}`)
	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{}}`)
	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request"}`)
	select {
	case cause := <-causes:
		t.Fatalf("a cancellation for another request ended the handler: %v", cause)
	case <-time.After(20 * time.Millisecond):
	}

	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":7}}`)
	if cause := receive(t, causes); !errors.Is(cause, context.Canceled) {
		t.Fatalf("handler context ended with %v", cause)
	}
	frame := peer.read()
	if failure := frameError(t, frame); string(frame["id"]) != "7" || failure.Code != CodeRequestCancelled {
		t.Fatalf("cancelled request = %s", frame)
	}
	// A string ID is the same ID however it is escaped.
	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":"a\u003cb"}}`)
	frame = peer.read()
	if failure := frameError(t, frame); idKey(frame["id"]) != idKey(json.RawMessage(`"a<b"`)) || failure.Code != CodeRequestCancelled {
		t.Fatalf("cancelled request = %s", frame)
	}
	// Cancellation is a request to stop. A handler that finishes is answered.
	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":9}}`)
	if frame := peer.read(); string(frame["id"]) != "9" || string(frame["result"]) != `"finished anyway"` {
		t.Fatalf("finished request = %s", frame)
	}
}

// A request that is cancelled while it waits for earlier notifications is
// answered without running its handler.
func TestConnectionCancelRequestBeforeTheHandlerStarts(t *testing.T) {
	gate := make(chan struct{})
	var requests atomic.Int32
	_, peer := newRawPeer(t, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "hold" {
			<-gate
			return nil, nil
		}
		requests.Add(1)
		return method, nil
	})
	peer.write(`{"jsonrpc":"2.0","method":"hold"}`)
	peer.write(`{"jsonrpc":"2.0","id":1,"method":"withdrawn"}`)
	peer.write(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":1}}`)
	frame := peer.read()
	if failure := frameError(t, frame); string(frame["id"]) != "1" || failure.Code != CodeRequestCancelled {
		t.Fatalf("cancelled request = %s", frame)
	}
	close(gate)
	peer.write(`{"jsonrpc":"2.0","id":2,"method":"kept"}`)
	if frame := peer.read(); string(frame["id"]) != "2" || string(frame["result"]) != `"kept"` || requests.Load() != 1 {
		t.Fatalf("response = %s after %d handlers", frame, requests.Load())
	}
}

func TestConnectionCancelledCallSendsCancelRequest(t *testing.T) {
	conn, peer := newRawPeer(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	returned := make(chan error, 1)
	go func() {
		_, err := SendRequest[string](conn, ctx, "slow", nil)
		returned <- err
	}()
	request := peer.read()
	if string(request["method"]) != `"slow"` || request["params"] != nil {
		t.Fatalf("request = %s", request)
	}
	cancel()
	if err := receive(t, returned); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call = %v", err)
	}
	notice := peer.read()
	var params struct {
		RequestId json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(notice["params"], &params); err != nil || string(notice["method"]) != `"$/cancel_request"` || notice["id"] != nil || string(params.RequestId) != string(request["id"]) {
		t.Fatalf("after cancelling request %s: %s", request["id"], notice)
	}
	// The peer may answer all the same. Nobody waits for it any more.
	peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"late"}`, request["id"]))
	peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32800,"message":"Request cancelled"}}`, request["id"]))

	// A call that is cancelled before it is made sends nothing.
	if _, err := SendRequest[string](conn, ctx, "never", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("call with an ended context = %v", err)
	}
	if err := conn.SendNotification(ctx, "never", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("notification with an ended context = %v", err)
	}
	go func() { returned <- conn.SendNotification(t.Context(), "next", nil) }()
	if frame := peer.read(); string(frame["method"]) != `"next"` {
		t.Fatalf("frame = %s", frame)
	}
	if err := receive(t, returned); err != nil {
		t.Fatal(err)
	}

	// A deadline cancels a call the same way.
	timeout, stop := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer stop()
	go func() {
		_, err := SendRequest[string](conn, timeout, "slower", nil)
		returned <- err
	}()
	request = peer.read()
	if err := receive(t, returned); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed out call = %v", err)
	}
	if notice := peer.read(); string(notice["method"]) != `"$/cancel_request"` || !strings.Contains(string(notice["params"]), string(request["id"])) {
		t.Fatalf("after the deadline of request %s: %s", request["id"], notice)
	}
}

func TestConnectionPeerDisconnectFailsPendingCalls(t *testing.T) {
	handled := make(chan string, 8)
	gate := make(chan struct{})
	requestEnded := make(chan error, 1)
	conn, peer := newRawPeer(t, func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "request":
			handled <- method
			<-ctx.Done()
			requestEnded <- context.Cause(ctx)
			return nil, ctx.Err()
		case "first":
			<-gate
		}
		handled <- method
		return nil, nil
	})
	if conn.Err() != nil {
		t.Fatalf("open connection reports %v", conn.Err())
	}
	const calls = 3
	failed := make(chan error, calls)
	for range calls {
		go func() {
			_, err := SendRequest[string](conn, t.Context(), "pending", nil)
			failed <- err
		}()
	}
	for range calls {
		peer.read()
	}
	peer.write(`{"jsonrpc":"2.0","id":1,"method":"request"}`)
	receive(t, handled)
	peer.write(`{"jsonrpc":"2.0","method":"first"}`)
	peer.write(`{"jsonrpc":"2.0","method":"second"}`)
	_ = peer.conn.Close()

	for range calls {
		if err := receive(t, failed); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("pending call after the disconnect = %v", err)
		}
	}
	receive(t, conn.Done())
	if err := conn.Err(); !errors.Is(err, errPeerClosed) {
		t.Fatalf("connection ended with %v", err)
	}
	// A request that was being handled learns that nobody waits for it.
	if cause := receive(t, requestEnded); !errors.Is(cause, errPeerClosed) {
		t.Fatalf("handler context ended with %v", cause)
	}
	// Notifications that were read before the disconnect are still handled.
	close(gate)
	if first, second := receive(t, handled), receive(t, handled); first != "first" || second != "second" {
		t.Fatalf("handled after the disconnect: %s, %s", first, second)
	}
	if _, err := SendRequest[string](conn, t.Context(), "late", nil); err == nil {
		t.Fatal("a call on a closed connection succeeded")
	}
}

func TestConnectionAnswersUnderTheRequestID(t *testing.T) {
	_, peer := newRawPeer(t, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		return json.RawMessage(params), nil
	})
	for _, id := range []string{`9007199254740991`, `-9007199254740991`, `0`, `1`, `"1"`, `""`, `"prompt"`, `"<prompt&reply>"`, `"line\u2028separator"`, `"\u0070rompt"`, `"quote\"d"`, `"ünïcode"`, `"123456789012345678901234567890"`} {
		peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"echo","params":{"big":9007199254740993}}`, id))
		frame := peer.read()
		// A number comes back digit for digit. A string comes back with the
		// same value, though its escapes may differ.
		if got := frame["id"]; idKey(got) != idKey(json.RawMessage(id)) || (id[0] != '"' && string(got) != id) {
			t.Fatalf("request %s was answered under %s", id, got)
		}
		if string(frame["result"]) != `{"big":9007199254740993}` {
			t.Fatalf("result = %s", frame["result"])
		}
	}
}

func TestConnectionSwitchesToStringIDsBeyondSafeIntegerRange(t *testing.T) {
	conn, peer := newRawPeer(t, nil)
	conn.nextID.Store(maxRequestID - 1)
	for _, id := range []string{`9007199254740991`, `"9007199254740992"`, `"9007199254740993"`} {
		done := make(chan error, 1)
		go func() {
			_, err := SendRequest[bool](conn, t.Context(), "ask", nil)
			done <- err
		}()
		if got := string(peer.read()["id"]); got != id {
			t.Fatalf("sent id %s, want %s", got, id)
		}
		peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":true}`, id))
		if err := receive(t, done); err != nil {
			t.Fatalf("response for %s: %v", id, err)
		}
	}
}

func TestConnectionMatchesResponsesByIDValue(t *testing.T) {
	conn, peer := newRawPeer(t, nil)
	returned := make(chan string, 1)
	go func() {
		result, err := SendRequest[string](conn, t.Context(), "ask", nil)
		returned <- fmt.Sprint(result, " ", err)
	}()
	request := peer.read()
	id := string(request["id"])
	// Neither a string that spells the number, nor a response without an ID,
	// nor one for a request never made answers the call.
	peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":"%s","result":"string id"}`, id))
	peer.write(`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`)
	peer.write(`{"jsonrpc":"2.0","id":987654,"result":"other id"}`)
	peer.write(`{"jsonrpc":"2.0","result":"no id"}`)
	select {
	case got := <-returned:
		t.Fatalf("the call was answered by another response: %s", got)
	case <-time.After(20 * time.Millisecond):
	}
	peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"right"}`, id))
	if got := receive(t, returned); got != "right <nil>" {
		t.Fatal(got)
	}
	// Each call has its own ID.
	go func() { _, _ = SendRequest[string](conn, t.Context(), "again", nil) }()
	if next := peer.read(); string(next["id"]) == id || !validRequestID(next["id"]) {
		t.Fatalf("request IDs %s and %s", id, next["id"])
	} else {
		peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":""}`, next["id"]))
	}
}

func TestConnectionRejectsFramesThatAreNotMessages(t *testing.T) {
	var handled atomic.Int32
	_, peer := newRawPeer(t, func(context.Context, string, json.RawMessage) (any, error) {
		handled.Add(1)
		return "ok", nil
	})
	for _, tt := range []struct {
		frame string
		code  int
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"m"`, CodeParseError},
		{`not json`, CodeParseError},
		{`{"jsonrpc":"2.0","id":1,"method":"m"} trailing`, CodeParseError},
		{`[]`, CodeInvalidRequest},
		{`[{"jsonrpc":"2.0","id":1,"method":"m"}]`, CodeInvalidRequest},
		{`"m"`, CodeInvalidRequest},
		{`7`, CodeInvalidRequest},
		{`null`, CodeInvalidRequest},
		{`{}`, CodeInvalidRequest},
		{`{"id":1,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"1.0","id":1,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":2.0,"id":1,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":1,"method":""}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":1,"method":7}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":null,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":1}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":1,"method":"m","result":true}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":9007199254740992,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":-9007199254740992,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":123456789012345678901234567890,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":1,"method":"` + "\xff" + `"}`, CodeParseError},
		{`{"jsonrpc":"2.0","id":1.5,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":1e3,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":true,"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":[1],"method":"m"}`, CodeInvalidRequest},
		{`{"jsonrpc":"2.0","id":{"n":1},"method":"m"}`, CodeInvalidRequest},
	} {
		peer.write(tt.frame)
		frame := peer.read()
		if failure := frameError(t, frame); string(frame["id"]) != "null" || failure.Code != tt.code {
			t.Fatalf("%s was answered with %s", tt.frame, frame)
		}
	}
	// Blank lines, responses nobody waits for and a notification that could
	// only be answered are skipped without a word.
	peer.write(``)
	peer.write(`   `)
	peer.write(`{"jsonrpc":"2.0","id":5,"result":"unexpected"}`)
	peer.write(`{"jsonrpc":"2.0","method":"initialize","params":{}}`)
	if handled.Load() != 0 {
		t.Fatal("a rejected frame reached the handler")
	}
	peer.write(`  {"jsonrpc":"2.0","id":"after","method":"m"}  `)
	if frame := peer.read(); string(frame["id"]) != `"after"` || string(frame["result"]) != `"ok"` || handled.Load() != 1 {
		t.Fatalf("the connection did not recover: %s", frame)
	}
}

func TestConnectionEncodesHandlerErrors(t *testing.T) {
	_, peer := newRawPeer(t, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "plain":
			return nil, errors.New("  disk full\n")
		case "blank":
			return nil, errors.New(" ")
		case "typed":
			return nil, &RequestError{Code: 4711, Message: "quota", Data: json.RawMessage(`{"left":9007199254740993}`)}
		case "wrapped":
			return nil, fmt.Errorf("layer: %w", NewInvalidParams(map[string]string{"field": "cwd"}))
		case "bad data":
			return nil, &RequestError{Code: 4711, Message: "quota", Data: json.RawMessage(`{"left":`)}
		case "bad result":
			return make(chan int), nil
		case "nothing":
			return nil, nil
		}
		return nil, NewMethodNotFound(method)
	})
	for _, tt := range []struct {
		method, message, data string
		code                  int
	}{
		{"plain", "disk full", "", CodeInternalError},
		{"blank", "Internal error", "", CodeInternalError},
		{"typed", "quota", `{"left":9007199254740993}`, 4711},
		{"wrapped", "Invalid params", `{"field":"cwd"}`, CodeInvalidParams},
		{"bad data", "Internal error", `"the error data of bad data is not valid JSON"`, CodeInternalError},
		{"bad result", "Internal error", `"json: unsupported type: chan int"`, CodeInternalError},
		{"unknown", "Method not found", `{"method":"unknown"}`, CodeMethodNotFound},
	} {
		peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q}`, tt.method))
		frame := peer.read()
		if failure := frameError(t, frame); failure.Code != tt.code || failure.Message != tt.message || string(failure.Data) != tt.data {
			t.Fatalf("%s: %s", tt.method, frame["error"])
		}
	}
	peer.write(`{"jsonrpc":"2.0","id":1,"method":"nothing"}`)
	if frame := peer.read(); string(frame["result"]) != "null" || frame["error"] != nil {
		t.Fatalf("empty result = %s", frame)
	}

	// Without a handler, every method is unknown.
	_, peer = newRawPeer(t, nil)
	peer.write(`{"jsonrpc":"2.0","method":"ignored"}`)
	peer.write(`{"jsonrpc":"2.0","id":1,"method":"anything"}`)
	if failure := frameError(t, peer.read()); failure.Code != CodeMethodNotFound || string(failure.Data) != `{"method":"anything"}` {
		t.Fatalf("no handler: %+v", failure)
	}
}

func TestSendRequestDecodesResultsAndErrors(t *testing.T) {
	conn, peer := newRawPeer(t, nil)
	answer := func(reply string) {
		t.Helper()
		request := peer.read()
		peer.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, request["id"], reply))
	}
	type result struct {
		Name  string          `json:"name"`
		Count json.RawMessage `json:"count"`
	}

	go answer(`"result":{"name":"n","count":9007199254740993,"later":"field"}`)
	got, err := SendRequest[result](conn, t.Context(), "full", nil)
	if err != nil || got.Name != "n" || string(got.Count) != "9007199254740993" {
		t.Fatalf("result = %+v, %v", got, err)
	}
	for _, reply := range []string{`"result":null`, `"result":{}`, `"error":null,"result":null`} {
		go answer(reply)
		if got, err := SendRequest[*result](conn, t.Context(), "empty", nil); err != nil || (got != nil && (got.Name != "" || got.Count != nil)) {
			t.Fatalf("%s decoded to %+v, %v", reply, got, err)
		}
	}

	go answer(`"result":"text"`)
	_, err = SendRequest[result](conn, t.Context(), "mismatch", nil)
	var failure *RequestError
	if !errors.As(err, &failure) || failure.Code != CodeInternalError || !strings.Contains(string(failure.Data), "mismatch") {
		t.Fatalf("mismatched result = %v", err)
	}

	go answer(`"error":{"code":-32002,"message":"Resource not found","data":{"sessionId":"s","seq":9007199254740993}}`)
	_, err = SendRequest[result](conn, t.Context(), "missing", nil)
	if !errors.As(err, &failure) || failure.Code != CodeResourceNotFound || failure.Message != "Resource not found" || string(failure.Data) != `{"sessionId":"s","seq":9007199254740993}` {
		t.Fatalf("error response = %v", err)
	}
	if text := failure.Error(); !strings.Contains(text, "-32002") || !strings.Contains(text, "9007199254740993") {
		t.Fatalf("error text = %s", text)
	}

	go answer(`"error":"broken"`)
	_, err = SendRequest[result](conn, t.Context(), "malformed", nil)
	if !errors.As(err, &failure) || failure.Code != CodeInternalError {
		t.Fatalf("malformed error response = %v", err)
	}

	// Params that cannot be encoded never reach the wire.
	if _, err := SendRequest[result](conn, t.Context(), "unsendable", make(chan int)); !errors.As(err, &failure) || failure.Code != CodeInvalidParams {
		t.Fatalf("unsendable params = %v", err)
	}
	if err := conn.SendNotification(t.Context(), "unsendable", make(chan int)); !errors.As(err, &failure) || failure.Code != CodeInvalidParams {
		t.Fatalf("unsendable params = %v", err)
	}
	sent := make(chan error, 1)
	go func() {
		sent <- conn.SendNotification(t.Context(), "note", map[string]any{"n": json.RawMessage("9007199254740993")})
	}()
	if frame := peer.read(); string(frame["method"]) != `"note"` || string(frame["params"]) != `{"n":9007199254740993}` || frame["id"] != nil {
		t.Fatalf("notification = %s", frame)
	}
	if err := receive(t, sent); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionSignalsWhenAResponseIsSent(t *testing.T) {
	if Arrival(t.Context()) != 0 {
		t.Fatal("a context outside a handler has an arrival")
	}
	select {
	case <-ResponseSent(t.Context()):
	default:
		t.Fatal("a context outside a handler waits for a response")
	}
	release := make(chan struct{})
	observed := make(chan string, 4)
	arrivals := make(chan uint64, 4)
	_, peer := newRawPeer(t, func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		arrivals <- Arrival(ctx)
		sent := ResponseSent(ctx)
		if method == "note" {
			select {
			case <-sent:
				observed <- "a notification has nothing to send"
			default:
				observed <- "a notification waits for a response"
			}
			return nil, nil
		}
		select {
		case <-sent:
			observed <- "sent before the handler returned"
		default:
		}
		go func() {
			<-sent
			observed <- "sent"
		}()
		<-release
		return "done", nil
	})
	peer.write(`{"jsonrpc":"2.0","method":"note"}`)
	if got := receive(t, observed); got != "a notification has nothing to send" {
		t.Fatal(got)
	}
	peer.write(`{"jsonrpc":"2.0","id":1,"method":"request"}`)
	select {
	case got := <-observed:
		t.Fatal(got)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if frame := peer.read(); string(frame["result"]) != `"done"` {
		t.Fatalf("response = %s", frame)
	}
	if got := receive(t, observed); got != "sent" {
		t.Fatal(got)
	}
	// Notifications and requests are counted together, in the order they came.
	if first, second := receive(t, arrivals), receive(t, arrivals); first != 1 || second != 2 {
		t.Fatalf("arrivals = %d, %d", first, second)
	}
}

func TestConnectionCarriesLargeFrames(t *testing.T) {
	text := strings.Repeat("0123456789abcdef", 1<<16)
	near, far := net.Pipe()
	t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	NewConnection(func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var value string
		if err := json.Unmarshal(params, &value); err != nil {
			return nil, err
		}
		return value + "!", nil
	}, near, near)
	client := NewConnection(nil, far, far)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got, err := SendRequest[string](client, ctx, "echo", text)
	if err != nil || got != text+"!" {
		t.Fatalf("a %d byte frame came back as %d bytes: %v", len(text), len(got), err)
	}
}
