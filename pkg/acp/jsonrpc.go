package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// MethodHandler answers one request from the peer, or handles one of its
// notifications. The result of a notification is ignored.
type MethodHandler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Connection is a JSON-RPC 2.0 connection over newline-delimited JSON, the
// framing of ACP's stdio transport.
//
// Messages from the peer keep their order where the protocol depends on it:
//
//   - notifications are handled one at a time, in the order they arrived;
//   - the handler of a request starts once the notifications that arrived
//     before it have been handled, and then runs concurrently;
//   - a call returns once the notifications that arrived before its response
//     have been handled.
//
// A handler that needs the order of two requests reads it from Arrival.
//
// Notifications that wait for their turn are held in a queue. When it is full
// the connection stops reading, so a peer that sends faster than they are
// handled waits in its writes instead of losing the connection.
type Connection struct {
	out     io.Writer
	in      io.Reader
	handler MethodHandler
	// accept runs on the reading goroutine for every request and notification,
	// in arrival order, before its handler is scheduled. It must not block.
	accept func(ctx context.Context, method string) context.Context

	// ctx ends when the peer disconnects. inbound outlives it until the
	// notifications that were already read have been handled.
	ctx           context.Context
	cancel        context.CancelCauseFunc
	inbound       context.Context
	inboundCancel context.CancelCauseFunc

	writeMu sync.Mutex
	nextID  atomic.Uint64
	logger  atomic.Pointer[slog.Logger]

	mu       sync.Mutex
	pending  map[string]chan response
	inflight map[string]*delivery

	// orderMu guards the notification bookkeeping. enqueued and completed
	// count notifications; waiting counts, per running notification, the calls
	// its handler is blocked on.
	orderMu   sync.Mutex
	order     *sync.Cond
	enqueued  uint64
	completed uint64
	waiting   map[uint64]int
	queue     []*message
	// reading is false once the stream ended: no notification follows the
	// queued ones.
	reading  bool
	arrivals uint64 // only the reading goroutine touches it
	// stall is how long the reader waits for room in a full queue.
	stall time.Duration
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RequestError   `json:"error,omitempty"`

	delivery *delivery
	ctx      context.Context
}

type response struct {
	message   *message
	watermark uint64
}

// delivery describes the request or notification a handler is running for.
type delivery struct {
	conn         *Connection
	arrival      uint64
	notification uint64 // place among notifications; zero for a request
	sent         chan struct{}
	cancel       context.CancelCauseFunc
}

type deliveryKey struct{}

// Session interactions must withdraw the request before their owner sends
// the final idle or close frame. Independent callers can return immediately.
type orderedCancellationKey struct{}

const (
	maxRequestID              = 1<<53 - 1 // largest exactly interoperable JSON integer
	maxFrameSize              = 10 * 1024 * 1024
	maxQueuedNotifications    = 1024
	notificationStallTimeout  = 30 * time.Second
	notificationDrainTimeout  = 5 * time.Second
	cancelRequestMethod       = "$/cancel_request"
	cancelRequestWriteTimeout = 5 * time.Second
)

var (
	parseErrorFrame     = []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`)
	invalidRequestFrame = []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"Invalid Request"}}`)

	errPeerClosed   = errors.New("peer connection closed")
	errQueueStalled = errors.New("notification queue is full and its handler is stalled")
	closedSignal    = func() chan struct{} { c := make(chan struct{}); close(c); return c }()
)

// NewConnection starts a connection that writes to out and reads from in.
// handler may be nil for a peer that only makes calls.
func NewConnection(handler MethodHandler, out io.Writer, in io.Reader) *Connection {
	c := newConnection(out, in)
	c.handler = handler
	c.start()
	return c
}

func newConnection(out io.Writer, in io.Reader) *Connection {
	ctx, cancel := context.WithCancelCause(context.Background())
	inbound, inboundCancel := context.WithCancelCause(context.Background())
	c := &Connection{
		out: out, in: in,
		ctx: ctx, cancel: cancel,
		inbound: inbound, inboundCancel: inboundCancel,
		pending:  map[string]chan response{},
		inflight: map[string]*delivery{},
		waiting:  map[uint64]int{},
		reading:  true,
		stall:    notificationStallTimeout,
	}
	c.order = sync.NewCond(&c.orderMu)
	return c
}

func (c *Connection) start() {
	go func() {
		<-c.ctx.Done()
		c.orderMu.Lock()
		c.order.Broadcast()
		c.orderMu.Unlock()
	}()
	go c.receive()
	go c.notifications()
}

// Done is closed when the peer disconnects or the stream fails.
func (c *Connection) Done() <-chan struct{} { return c.ctx.Done() }

// Err reports why the connection ended, or nil while it is open.
func (c *Connection) Err() error { return context.Cause(c.ctx) }

// SetLogger sets where the connection reports protocol errors.
func (c *Connection) SetLogger(l *slog.Logger) { c.logger.Store(l) }

func (c *Connection) log() *slog.Logger {
	if l := c.logger.Load(); l != nil {
		return l
	}
	return slog.Default()
}

// Arrival returns the place of the request or notification that ctx's handler
// runs for among the peer's messages, or zero for any other context. A message
// with a greater number arrived later.
func Arrival(ctx context.Context) uint64 {
	if d, ok := ctx.Value(deliveryKey{}).(*delivery); ok {
		return d.arrival
	}
	return 0
}

// ResponseSent is closed once the response to the request that ctx's handler
// runs for has been written. For any other context it is already closed.
func ResponseSent(ctx context.Context) <-chan struct{} {
	if d, ok := ctx.Value(deliveryKey{}).(*delivery); ok {
		return d.sent
	}
	return closedSignal
}

func (c *Connection) receive() {
	scanner := bufio.NewScanner(c.in)
	scanner.Buffer(make([]byte, 0, 64*1024), maxFrameSize)
	for c.ctx.Err() == nil && scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if !utf8.Valid(line) || !json.Valid(line) {
			if err := c.write(parseErrorFrame, nil); err != nil {
				c.close(err)
				return
			}
			continue
		}
		msg, ok := parseMessage(line)
		if !ok {
			// A batch is an array, which this protocol does not use either.
			if err := c.write(invalidRequestFrame, nil); err != nil {
				c.close(err)
				return
			}
			continue
		}
		switch {
		case msg.Method == cancelRequestMethod && msg.ID == nil:
			// Cancellation takes effect at once, ahead of queued notifications.
			c.cancelInbound(msg.Params)
		case msg.Method != "" && msg.ID != nil:
			c.dispatchRequest(msg)
		case msg.Method != "":
			if !c.enqueue(msg) {
				c.log().Error("ACP notification handler is stalled with a full queue; closing the connection", "capacity", maxQueuedNotifications, "waited", c.stall)
				c.close(errQueueStalled)
				return
			}
		case msg.ID != nil:
			c.deliver(msg)
		}
	}
	cause := errPeerClosed
	if err := scanner.Err(); err != nil {
		cause = err
	}
	c.close(cause)
}

// parseMessage checks the JSON-RPC envelope. A request ID is a string or an
// integer; any other request cannot be answered under its own ID.
func parseMessage(line []byte) (*message, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &fields) != nil || string(fields["jsonrpc"]) != `"2.0"` {
		return nil, false
	}
	msg := &message{ID: fields["id"], Params: fields["params"], Result: fields["result"]}
	if raw, ok := fields["method"]; ok {
		if msg.Result != nil || fields["error"] != nil || json.Unmarshal(raw, &msg.Method) != nil || msg.Method == "" || !validRequestID(msg.ID) {
			return nil, false
		}
		// A notification named initialize cannot be answered.
		if msg.Method == "initialize" && msg.ID == nil {
			return &message{}, true
		}
		return msg, true
	}
	if msg.Result == nil && fields["error"] == nil {
		return nil, false
	}
	// A malformed reply must never be answered with another reply.
	if msg.ID == nil || !validRequestID(msg.ID) {
		return &message{}, true
	}
	if raw := fields["error"]; present(raw) || msg.Result == nil {
		var failure struct {
			Code    *int            `json:"code"`
			Message *string         `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if msg.Result != nil || json.Unmarshal(raw, &failure) != nil || failure.Code == nil || failure.Message == nil {
			msg.Error = NewInternalError("malformed JSON-RPC response")
		} else {
			msg.Error = &RequestError{Code: *failure.Code, Message: *failure.Message, Data: failure.Data}
		}
	}
	return msg, true
}

func validRequestID(id json.RawMessage) bool {
	if id == nil || (len(id) > 0 && id[0] == '"') {
		return true
	}
	n, err := strconv.ParseInt(string(id), 10, 64)
	return err == nil && n >= -maxRequestID && n <= maxRequestID
}

// idKey compares IDs by value: a string may be spelled with different escapes.
func idKey(id json.RawMessage) string {
	id = bytes.TrimSpace(id)
	if string(id) == "-0" {
		return "0"
	}
	if len(id) > 0 && id[0] == '"' {
		var value string
		if json.Unmarshal(id, &value) == nil {
			id, _ = json.Marshal(value)
		}
	}
	return string(id)
}

func (c *Connection) dispatchRequest(msg *message) {
	c.orderMu.Lock()
	watermark := c.enqueued
	c.orderMu.Unlock()

	c.arrivals++
	msg.delivery = &delivery{conn: c, arrival: c.arrivals, sent: make(chan struct{})}
	ctx, cancel := context.WithCancelCause(c.ctx)
	ctx = context.WithValue(ctx, deliveryKey{}, msg.delivery)
	if c.accept != nil {
		ctx = c.accept(ctx, msg.Method)
	}
	key := idKey(msg.ID)
	c.mu.Lock()
	msg.delivery.cancel = cancel
	c.inflight[key] = msg.delivery
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			// The peer can reuse this ID as soon as it reads our response.
			if c.inflight[key] == msg.delivery {
				delete(c.inflight, key)
			}
			c.mu.Unlock()
			cancel(nil)
		}()
		// After a disconnect the handler still runs, with an ended context,
		// so it can release what the request held.
		if err := c.awaitNotifications(ctx, watermark, true); err != nil && c.ctx.Err() == nil {
			c.respond(msg, nil, err)
			return
		}
		var result any
		err := error(NewMethodNotFound(msg.Method))
		if c.handler != nil {
			result, err = c.handler(ctx, msg.Method, msg.Params)
		}
		c.respond(msg, result, err)
	}()
}

func (c *Connection) respond(req *message, result any, err error) {
	res := message{JSONRPC: "2.0", ID: req.ID}
	if err != nil {
		res.Error = asRequestError(err)
		if len(res.Error.Data) > 0 && !json.Valid(res.Error.Data) {
			res.Error = NewInternalError("the error data of " + req.Method + " is not valid JSON")
		}
	} else if raw, marshalErr := json.Marshal(result); marshalErr != nil {
		res.Error = NewInternalError(marshalErr.Error())
	} else {
		res.Result = raw
	}
	data, err := json.Marshal(res)
	if err == nil {
		// The signal is part of the write, so that a writer that waits its
		// turn behind this response finds it marked as sent.
		err = c.write(data, func() { close(req.delivery.sent) })
	}
	if err != nil {
		c.log().Debug("ACP response was not written", "method", req.Method, "err", err)
	}
}

// enqueue queues a notification for its handler. With a full queue it waits
// for room, which stops the reading of the stream. It reports false when no
// room came up in time.
func (c *Connection) enqueue(msg *message) bool {
	c.arrivals++
	c.orderMu.Lock()
	defer c.orderMu.Unlock()
	if !c.awaitRoomLocked() {
		return false
	}
	msg.delivery = &delivery{conn: c, arrival: c.arrivals, notification: c.enqueued + 1, sent: closedSignal}
	msg.ctx = context.WithValue(c.inbound, deliveryKey{}, msg.delivery)
	if c.accept != nil {
		msg.ctx = c.accept(msg.ctx, msg.Method)
	}
	c.queue = append(c.queue, msg)
	c.enqueued++
	c.order.Broadcast()
	return true
}

// awaitRoomLocked waits while the queue is full. The wait ends when a handler
// takes a notification, and also while the running handler is blocked on a
// call: its answer is further down the stream, so reading has to go on.
func (c *Connection) awaitRoomLocked() bool {
	full := func() bool {
		return len(c.queue) >= maxQueuedNotifications && c.waiting[c.completed+1] == 0
	}
	if !full() {
		return true
	}
	expired := false
	timer := time.AfterFunc(c.stall, func() {
		c.orderMu.Lock()
		expired = true
		c.order.Broadcast()
		c.orderMu.Unlock()
	})
	defer timer.Stop()
	for full() && !expired {
		c.order.Wait()
	}
	return !full()
}

func (c *Connection) notifications() {
	for {
		c.orderMu.Lock()
		for len(c.queue) == 0 && c.reading {
			c.order.Wait()
		}
		if len(c.queue) == 0 {
			c.orderMu.Unlock()
			return
		}
		msg := c.queue[0]
		c.queue[0] = nil
		c.queue = c.queue[1:]
		c.order.Broadcast()
		c.orderMu.Unlock()

		if c.handler != nil {
			if _, err := c.handler(msg.ctx, msg.Method, msg.Params); err != nil {
				// A notification has no answer. One this side does not know,
				// such as an extension, is ignored.
				if re := asRequestError(err); re.Code != CodeMethodNotFound {
					c.log().Error("ACP notification failed", "method", msg.Method, "err", err)
				}
			}
		}
		c.orderMu.Lock()
		c.completed = msg.delivery.notification
		c.order.Broadcast()
		c.orderMu.Unlock()
	}
}

func (c *Connection) deliver(msg *message) {
	key := idKey(msg.ID)
	c.mu.Lock()
	waiter := c.pending[key]
	delete(c.pending, key)
	c.mu.Unlock()
	if waiter == nil {
		return
	}
	c.orderMu.Lock()
	watermark := c.enqueued
	c.orderMu.Unlock()
	waiter <- response{message: msg, watermark: watermark}
}

func (c *Connection) cancelInbound(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	c.mu.Lock()
	request := c.inflight[idKey(p.RequestID)]
	c.mu.Unlock()
	if request != nil {
		request.cancel(context.Canceled)
	}
}

func (c *Connection) close(cause error) {
	c.cancel(cause)
	c.orderMu.Lock()
	if !c.reading {
		c.orderMu.Unlock()
		return
	}
	c.reading = false
	final := c.enqueued
	c.order.Broadcast()
	c.orderMu.Unlock()
	// Notifications that were read before the disconnect still run. A handler
	// that waits for its context must not keep the connection alive forever.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), notificationDrainTimeout)
		defer cancel()
		stop := context.AfterFunc(ctx, func() {
			c.orderMu.Lock()
			c.order.Broadcast()
			c.orderMu.Unlock()
		})
		defer stop()
		c.orderMu.Lock()
		for c.completed < final && ctx.Err() == nil {
			c.order.Wait()
		}
		c.orderMu.Unlock()
		c.inboundCancel(cause)
	}()
	c.log().Debug("ACP connection closed", "cause", cause)
}

// awaitNotifications returns once the notifications up to target have been
// handled. The handler of a notification waits only for the ones before its
// own. With yield, the wait also ends while the running notification handler
// is blocked on a call: the peer may need this request answered first.
func (c *Connection) awaitNotifications(ctx context.Context, target uint64, yield bool) error {
	if target == 0 {
		return ctx.Err()
	}
	stop := context.AfterFunc(ctx, func() {
		c.orderMu.Lock()
		c.order.Broadcast()
		c.orderMu.Unlock()
	})
	defer stop()

	c.orderMu.Lock()
	defer c.orderMu.Unlock()
	if d, ok := ctx.Value(deliveryKey{}).(*delivery); ok && d.conn == c && d.notification > c.completed {
		target = min(target, d.notification-1)
	}
	for c.completed < target && !(yield && c.waiting[c.completed+1] > 0) {
		if c.ctx.Err() != nil {
			return errors.New("peer disconnected before earlier notifications were handled")
		}
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		c.order.Wait()
	}
	return nil
}

// blocked records that the running notification handler waits for the peer.
func (c *Connection) blocked(ctx context.Context) func() {
	d, ok := ctx.Value(deliveryKey{}).(*delivery)
	if !ok || d.conn != c || d.notification == 0 {
		return func() {}
	}
	c.orderMu.Lock()
	defer c.orderMu.Unlock()
	if c.completed >= d.notification {
		return func() {}
	}
	c.waiting[d.notification]++
	c.order.Broadcast()
	return func() {
		c.orderMu.Lock()
		defer c.orderMu.Unlock()
		if c.waiting[d.notification]--; c.waiting[d.notification] <= 0 {
			delete(c.waiting, d.notification)
		}
	}
}

func (c *Connection) send(msg message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return c.write(data, nil)
}

// write writes one frame. written, when set, runs once the frame is out and
// before any later frame.
func (c *Connection) write(frame []byte, written func()) error {
	line := make([]byte, 0, len(frame)+1)
	line = append(append(line, bytes.TrimSpace(frame)...), '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	n, err := c.out.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		// A partial frame corrupts the stream. A failed reply also leaves
		// handlers waiting on ResponseSent. A rejected notification that
		// wrote no bytes can be handled by the caller.
		if n != 0 || written != nil || errors.Is(err, io.ErrShortWrite) {
			c.close(err)
		}
		return err
	}
	if written != nil {
		written()
	}
	return err
}

// awaitWrite returns once the frame that is being written, if any, is out.
func (c *Connection) awaitWrite() {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
}

// SendNotification sends a notification. It does not wait for the peer.
func (c *Connection) SendNotification(ctx context.Context, method string, params any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	msg := message{JSONRPC: "2.0", Method: method}
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return NewInvalidParams(err.Error())
		}
		msg.Params = raw
	}
	return c.send(msg)
}

// SendRequest calls method on the peer and decodes its result as T. When ctx
// ends first, the peer is told to cancel the request with $/cancel_request and
// the context's error is returned.
func SendRequest[T any](c *Connection, ctx context.Context, method string, params any) (T, error) {
	var result T
	raw, err := c.call(ctx, method, params)
	if err != nil {
		return result, err
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &result); err != nil {
			return result, NewInternalError(method + ": " + err.Error())
		}
	}
	return result, nil
}

func (c *Connection) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	next := c.nextID.Add(1)
	id := strconv.FormatUint(next, 10)
	if next > maxRequestID {
		id = strconv.Quote(id)
	}
	msg := message{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method}
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return nil, NewInvalidParams(err.Error())
		}
		msg.Params = raw
	}
	waiter := make(chan response, 1)
	c.mu.Lock()
	c.pending[id] = waiter
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.send(msg); err != nil {
		forget()
		return nil, err
	}

	unblock := c.blocked(ctx)
	var res response
	select {
	case res = <-waiter:
		unblock()
	case <-ctx.Done():
		unblock()
		forget()
		if c.ctx.Err() != nil {
			return nil, io.ErrUnexpectedEOF
		}
		if ordered, _ := ctx.Value(orderedCancellationKey{}).(bool); ordered {
			c.cancelOutbound(id)
		} else {
			go c.cancelOutbound(id)
		}
		return nil, context.Cause(ctx)
	case <-c.ctx.Done():
		unblock()
		forget()
		// The response may have been read just before the stream ended.
		select {
		case res = <-waiter:
		default:
			return nil, io.ErrUnexpectedEOF
		}
	}
	if err := c.awaitNotifications(ctx, res.watermark, false); err != nil && c.ctx.Err() == nil {
		return nil, err
	}
	if res.message.Error != nil {
		return nil, res.message.Error
	}
	return res.message.Result, nil
}

func (c *Connection) cancelOutbound(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), cancelRequestWriteTimeout)
	defer cancel()
	_ = c.SendNotification(ctx, cancelRequestMethod, map[string]json.RawMessage{"requestId": json.RawMessage(id)})
}

// asRequestError gives every handler error a JSON-RPC form.
func asRequestError(err error) *RequestError {
	var re *RequestError
	if errors.As(err, &re) && re != nil {
		return re
	}
	if errors.Is(err, context.Canceled) {
		return &RequestError{Code: CodeRequestCancelled, Message: "Request cancelled"}
	}
	message := strings.TrimSpace(err.Error())
	if message == "" {
		message = "Internal error"
	}
	return &RequestError{Code: CodeInternalError, Message: message}
}
