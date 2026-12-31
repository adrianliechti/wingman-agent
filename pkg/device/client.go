package device

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

var (
	ErrOffline  = errors.New("the device is offline")
	errReplaced = errors.New("another Wingman host of this device took over")
	errRejected = errors.New("the relay refused this device")
)

const meetTimeout = 8 * time.Second

// session is one connection to the relay. Circuits do not depend on it.
type session struct {
	device *Device
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelCauseFunc
	// incoming receives the circuits other devices open to this one.
	incoming func(circuit string)

	mu      sync.Mutex
	online  []ID
	replies map[string]chan message
}

// connect logs in to the relay and returns once it knows who is online.
func (d *Device) connect(ctx context.Context, listen bool, incoming func(circuit string)) (*session, error) {
	if err := d.Check(); err != nil {
		return nil, err
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, replyTimeout)
	defer cancelDial()
	ws, _, err := websocket.Dial(dialCtx, d.relay.String()+connectPath, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to the relay: %w", err)
	}
	ws.SetReadLimit(maxMessage)
	var challenge message
	if err := wsjson.Read(dialCtx, ws, &challenge); err != nil || challenge.Type != typeChallenge {
		_ = ws.CloseNow()
		return nil, errors.New("the server is not a Wingman relay")
	}
	hello := message{Type: typeHello, Group: d.Group.ID(), Device: d.ID, Listen: listen, Statements: d.Group.Statements(false)}
	if d.path == "" {
		hello.Statements = d.Group.Statements(true)
	}
	hello.Signature = sign(d.key, helloContext, helloData(d.relay.Host, listen, challenge.Nonce))
	var peers message
	if err = wsjson.Write(dialCtx, ws, hello); err == nil {
		err = wsjson.Read(dialCtx, ws, &peers)
	}
	if err != nil {
		_ = ws.CloseNow()
		return nil, closeError(err)
	}
	s := &session{device: d, ws: ws, incoming: incoming, replies: map[string]chan message{}}
	s.ctx, s.cancel = context.WithCancelCause(ctx)
	context.AfterFunc(s.ctx, func() { _ = ws.CloseNow() })
	if err := s.handle(peers); err != nil {
		s.cancel(err)
		return nil, err
	}
	go s.read()
	go s.keepAlive()
	return s, nil
}

func closeError(err error) error {
	var closed websocket.CloseError
	if !errors.As(err, &closed) || closed.Code != websocket.StatusPolicyViolation {
		slog.Debug("device: relay connection", "error", err)
		return errors.New("the connection to the relay was lost")
	}
	if closed.Reason == errReplaced.Error() {
		return errReplaced
	}
	return fmt.Errorf("%w: %s", errRejected, cleanName(closed.Reason))
}

func (s *session) read() {
	for {
		var m message
		if err := wsjson.Read(s.ctx, s.ws, &m); err != nil {
			s.cancel(closeError(err))
			return
		}
		if err := s.handle(m); err != nil {
			s.cancel(err)
			return
		}
	}
}

func (s *session) handle(m message) error {
	switch m.Type {
	case typePeers:
		if err := s.device.learn(m.Statements); err != nil {
			return err
		}
		s.device.Group.forgetEnrolled(func(id ID) bool { return id == s.device.ID || slices.Contains(m.Online, id) })
		if _, ok := s.device.Group.Role(s.device.ID); !ok {
			return ErrRemoved
		}
		s.mu.Lock()
		s.online = slices.DeleteFunc(m.Online, func(id ID) bool {
			_, ok := s.device.Group.Role(id)
			return !ok
		})
		s.mu.Unlock()
	case typeIncoming:
		if s.incoming != nil {
			s.incoming(m.Circuit)
		}
	case typeCircuit:
		s.mu.Lock()
		reply := s.replies[m.Ref]
		delete(s.replies, m.Ref)
		s.mu.Unlock()
		if reply != nil {
			reply <- m
		}
	}
	return nil
}

func (s *session) keepAlive() {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(s.ctx, pingTimeout)
		err := s.ws.Ping(ctx)
		cancel()
		if err != nil {
			s.cancel(errors.New("the relay stopped answering"))
			return
		}
	}
}

func (s *session) send(ctx context.Context, m message) error {
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	return wsjson.Write(ctx, s.ws, m)
}

func (s *session) request(ctx context.Context, m message) (message, error) {
	reply := make(chan message, 1)
	m.Ref = randomID()
	s.mu.Lock()
	s.replies[m.Ref] = reply
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.replies, m.Ref)
		s.mu.Unlock()
	}()
	if err := s.send(ctx, m); err != nil {
		return message{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	select {
	case answer := <-reply:
		if answer.Error != "" {
			return message{}, errors.New(cleanName(answer.Error))
		}
		return answer, nil
	case <-s.ctx.Done():
		return message{}, context.Cause(s.ctx)
	case <-ctx.Done():
		return message{}, errors.New("the relay did not answer")
	}
}

// others are the devices online besides one.
func (s *session) others(id ID) []ID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.online), func(other ID) bool { return other == id })
}

func (s *session) isOnline(id ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.online, id)
}

func (d *Device) openCircuit(ctx context.Context, path string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, d.relay.String()+path, nil)
	if err != nil {
		return nil, fmt.Errorf("open a circuit: %w", err)
	}
	return circuitConn(ws), nil
}

// Client opens connections to the group's other devices. It connects to the
// relay when it first needs it, and again after losing it.
type Client struct {
	device    *Device
	transport *http.Transport
	ctx       context.Context
	cancel    context.CancelFunc

	mu      sync.Mutex
	session *session
}

func (d *Device) NewClient(ctx context.Context) (*Client, error) {
	c := &Client{device: d}
	config, err := tlsConfig(d.key, nil, func(peer ID, state tls.ConnectionState) error {
		if string(peer)+hostSuffix != state.ServerName {
			return errors.New("another device answered")
		}
		if _, ok := d.Group.Role(peer); !ok {
			return errors.New("the device is not part of the group")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.ctx, c.cancel = context.WithCancel(ctx)
	c.transport = &http.Transport{
		TLSClientConfig:     config,
		TLSHandshakeTimeout: 15 * time.Second,
		ForceAttemptHTTP2:   true,
		IdleConnTimeout:     5 * time.Minute,
		HTTP2:               &http.HTTP2Config{SendPingTimeout: 30 * time.Second, PingTimeout: 15 * time.Second},
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return c.dial(ctx, ID(strings.TrimSuffix(host, hostSuffix)))
		},
	}
	return c, nil
}

func (c *Client) Device() *Device { return c.device }

func (c *Client) Close() {
	c.cancel()
	c.transport.CloseIdleConnections()
}

func (c *Client) connected(ctx context.Context) (*session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err // it waited for others who tried
	}
	if c.session != nil && c.session.ctx.Err() == nil {
		return c.session, nil
	}
	session, err := c.device.connect(c.ctx, false, nil)
	if err != nil {
		return nil, err
	}
	c.session = session
	return session, ctx.Err()
}

func (c *Client) dial(ctx context.Context, id ID) (net.Conn, error) {
	s, err := c.connected(ctx)
	if err != nil {
		return nil, err
	}
	if !s.isOnline(id) {
		return nil, fmt.Errorf("%s: %w", c.device.NameOf(id), ErrOffline)
	}
	answer, err := s.request(ctx, message{Type: typeDial, Device: id})
	if err != nil {
		return nil, err
	}
	return c.device.openCircuit(ctx, circuitPath+answer.Circuit)
}

// Online lists the devices that can be controlled now.
func (c *Client) Online(ctx context.Context) ([]ID, error) {
	s, err := c.connected(ctx)
	if err != nil {
		return nil, err
	}
	return s.others(""), nil
}

// Meet swaps names and statements with devices and returns those that answered.
func (c *Client) Meet(ctx context.Context, ids []ID) []ID {
	ctx, cancel := context.WithTimeout(ctx, meetTimeout)
	defer cancel()
	var mu sync.Mutex
	var met []ID
	var calls sync.WaitGroup
	for _, id := range ids {
		if id == c.device.ID {
			continue
		}
		calls.Go(func() {
			if _, err := c.Exchange(ctx, id); err == nil {
				mu.Lock()
				met = append(met, id)
				mu.Unlock()
			}
		})
	}
	calls.Wait()
	return met
}

// Remove takes a device out of the group and tells the others, through the
// relay and directly. It returns the devices that confirmed it, and why the
// relay did not hear of it. This device also deletes its key.
func (c *Client) Remove(ctx context.Context, id ID, password string) (confirmed []ID, untold, err error) {
	s, untold := c.connected(ctx)
	removal, err := c.device.signRemoval(id, password)
	if err != nil {
		return nil, nil, err
	}
	var online []ID
	if untold == nil {
		online = s.others(id)
		// The relay comes first: a device that knows of its own removal ends
		// the session with the next message that it gets.
		untold = s.send(ctx, message{Type: typeLearn, Statements: append(c.device.Group.Statements(false), removal)})
	}
	if err := c.device.learn([]Signed{removal}); err != nil {
		return nil, untold, err
	}
	confirmed = c.Meet(ctx, online)
	if id == c.device.ID {
		err = c.device.Forget()
	}
	return confirmed, untold, err
}

// URL is the address of a device for requests over Transport.
func URL(id ID) string { return "https://" + string(id) + hostSuffix }

// Transport reaches each device at its URL. Its circuits end at the device
// that holds the key, whatever the relay does.
func (c *Client) Transport() http.RoundTripper { return c.transport }
