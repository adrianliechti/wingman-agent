package device

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"
)

const devicePath = "/device"

// Info is what two devices tell each other over their own connection, so that
// neither names nor a missing removal depend on the relay.
type Info struct {
	Name       string   `json:"name"`
	Platform   string   `json:"platform"`
	Statements []Signed `json:"statements"`
}

func (d *Device) info() Info {
	return Info{Name: d.Name, Platform: runtime.GOOS, Statements: d.Group.Statements(false)}
}

// Exchange swaps names and statements with a device.
func (c *Client) Exchange(ctx context.Context, id ID) (Info, error) {
	var info Info
	body, err := json.Marshal(c.device.info())
	if err != nil {
		return info, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, URL(id)+devicePath, bytes.NewReader(body))
	if err != nil {
		return info, err
	}
	response, err := c.transport.RoundTrip(request)
	if err != nil {
		return info, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return info, fmt.Errorf("the device answered %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxMessage)).Decode(&info); err != nil {
		return info, err
	}
	info.Name, info.Platform = cleanName(info.Name), cleanName(info.Platform)
	return info, errors.Join(c.device.learn(info.Statements), c.device.setName(id, info.Name))
}

// Serve lets the group's controlling devices use the handler until ctx ends
// or the group removes this device. status hears nil for each connection to
// the relay and the error that ended it.
func (d *Device) Serve(ctx context.Context, handler http.Handler, status func(error)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	h := &host{device: d, handler: handler, ctx: ctx, accept: make(chan net.Conn), live: map[*hostConn]ID{}}
	config, err := tlsConfig(d.key, []string{"h2", "http/1.1"}, func(peer ID, _ tls.ConnectionState) error {
		if !h.allowed(peer) {
			return errors.New("the device may not control this one")
		}
		return nil
	})
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           h,
		TLSConfig:         config,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       10 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			if secure, ok := conn.(*tls.Conn); ok {
				return context.WithValue(ctx, hostConnKey{}, secure.NetConn())
			}
			return ctx
		},
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
	}
	served := make(chan struct{})
	go func() { defer close(served); _ = server.ServeTLS(h, "", "") }()
	defer func() {
		cancel(nil)
		_ = server.Close()
		h.closeUnless(func(ID) bool { return false })
		<-served
	}()
	go h.watch(cancel)

	backoff := time.Second
	for {
		s, err := d.connect(ctx, true, h.open)
		if err == nil {
			backoff = time.Second
			status(nil)
			<-s.ctx.Done()
			err = context.Cause(s.ctx)
		}
		if ctx.Err() != nil {
			if cause := context.Cause(ctx); errors.Is(cause, ErrRemoved) {
				return cause
			}
			return nil
		}
		if errors.Is(err, ErrRemoved) || errors.Is(err, errReplaced) {
			return err
		}
		status(err)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

type hostConnKey struct{}

// host is the listener and the handler of a device that others control.
type host struct {
	device  *Device
	handler http.Handler
	ctx     context.Context
	accept  chan net.Conn

	mu   sync.Mutex
	live map[*hostConn]ID // by who uses the connection, hijacked ones included
}

type hostConn struct {
	net.Conn
	host   *host
	closed bool // guarded by host.mu
}

func (c *hostConn) Close() error {
	c.host.mu.Lock()
	c.closed = true
	delete(c.host.live, c)
	c.host.mu.Unlock()
	return c.Conn.Close()
}

func (h *host) allowed(id ID) bool {
	role, ok := h.device.Group.Role(id)
	return ok && role == Control
}

func (h *host) open(circuit string) {
	go func() {
		conn, err := h.device.openCircuit(h.ctx, circuitPath+circuit)
		if err != nil {
			slog.Debug("device: incoming circuit", "error", err)
			return
		}
		select {
		case h.accept <- &hostConn{Conn: conn, host: h}:
		case <-h.ctx.Done():
			_ = conn.Close()
		}
	}()
}

func (h *host) Accept() (net.Conn, error) {
	select {
	case conn := <-h.accept:
		return conn, nil
	case <-h.ctx.Done():
		return nil, net.ErrClosed
	}
}

func (h *host) Close() error   { return nil }
func (h *host) Addr() net.Addr { return &net.UnixAddr{Name: "device", Net: "device"} }

// watch closes the connections of devices that the group removed. A removal can
// also come from another process of this device, through the state file.
func (h *host) watch(stop context.CancelCauseFunc) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
		}
		if err := h.device.sync(false); errors.Is(err, ErrRemoved) {
			stop(err)
			return
		}
		h.closeUnless(h.allowed)
	}
}

func (h *host) closeUnless(keep func(ID) bool) {
	h.mu.Lock()
	var closing []*hostConn
	for conn, id := range h.live {
		if !keep(id) {
			closing = append(closing, conn)
		}
	}
	h.mu.Unlock()
	for _, conn := range closing {
		_ = conn.Close()
	}
}

func (h *host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	peer, err := peerID(*r.TLS)
	conn, ok := r.Context().Value(hostConnKey{}).(*hostConn)
	if err != nil || !ok {
		http.Error(w, "device identity required", http.StatusForbidden)
		return
	}
	h.mu.Lock()
	if !conn.closed {
		h.live[conn] = peer
	}
	h.mu.Unlock()
	// Check after registering, so that a removal in between closes the connection.
	if !h.allowed(peer) {
		http.Error(w, "the device may not control this one", http.StatusForbidden)
		return
	}
	if r.URL.Path != devicePath {
		h.handler.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "use POST", http.StatusMethodNotAllowed)
		return
	}
	var info Info
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMessage)).Decode(&info); err != nil {
		http.Error(w, "invalid device information", http.StatusBadRequest)
		return
	}
	if err := errors.Join(h.device.learn(info.Statements), h.device.setName(peer, info.Name)); err != nil {
		slog.Warn("device: save what another device told", "error", err)
	}
	h.closeUnless(h.allowed)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(h.device.info())
}
