package device

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	circuitWait      = 10 * time.Second
	maxGroups        = 1024
	maxGroupSessions = 256
	maxGroupCircuits = 512
)

var errCrowded = errors.New("too many connections")

// Relay introduces the devices of a group and copies the encrypted bytes
// between them. It keeps nothing: devices bring the statements that show who
// belongs to which group, and any group may use it.
type Relay struct {
	ctx    context.Context
	cancel context.CancelFunc
	mux    *http.ServeMux

	mu       sync.Mutex
	groups   map[ID]*relayGroup
	circuits map[string]*relayCircuit
}

type relayGroup struct {
	members  *Group
	sessions map[*relaySession]struct{}
	circuits int
	idle     time.Time // since when no device is connected
}

type relaySession struct {
	group  *relayGroup
	device ID
	listen bool
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelCauseFunc
	out    chan message
	peers  chan struct{} // signals that the group changed

	statements []Signed // until registered
	evidence   []Signed // of its removal, set before the session ends
}

// relayCircuit joins the first two sockets that name it.
type relayCircuit struct {
	id     string
	group  *relayGroup
	joined int
	second chan *websocket.Conn
	done   chan struct{}
}

func NewRelay() *Relay {
	r := &Relay{mux: http.NewServeMux(), groups: map[ID]*relayGroup{}, circuits: map[string]*relayCircuit{}}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.mux.HandleFunc("GET "+connectPath, r.handleConnect)
	r.mux.HandleFunc("GET "+circuitPath+"{id}", r.handleCircuit)
	r.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "Wingman relay. Pass this address to 'wingman relay join' on your computers.")
	})
	return r
}

func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) { r.mux.ServeHTTP(w, req) }

func (r *Relay) Close() { r.cancel() }

func (r *Relay) handleConnect(w http.ResponseWriter, req *http.Request) {
	ws, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxMessage)
	ctx, cancel := context.WithCancelCause(req.Context())
	defer cancel(nil)
	defer context.AfterFunc(r.ctx, func() { cancel(nil) })()

	s, err := r.login(ctx, ws, req.Host)
	if err != nil {
		slog.Info("relay: refused a device", "remote", req.RemoteAddr, "reason", err)
		_ = ws.Close(websocket.StatusPolicyViolation, err.Error())
		return
	}
	s.ctx, s.cancel = ctx, cancel
	if err := r.register(s); err != nil {
		s.refuse(err)
		return
	}
	defer r.unregister(s)
	written := make(chan struct{})
	go func() { defer close(written); r.write(s) }()
	for {
		var m message
		// Not s.ctx: ending a read closes the socket before the reason is sent.
		if err := wsjson.Read(req.Context(), ws, &m); err != nil {
			cancel(err)
			break
		}
		r.handle(s, m)
	}
	<-written
}

func (r *Relay) login(ctx context.Context, ws *websocket.Conn, host string) (*relaySession, error) {
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	if err := wsjson.Write(ctx, ws, message{Type: typeChallenge, Nonce: nonce}); err != nil {
		return nil, err
	}
	var hello message
	if err := wsjson.Read(ctx, ws, &hello); err != nil || hello.Type != typeHello {
		return nil, errors.New("hello expected")
	}
	if !verify(hello.Device, helloContext, helloData(host, hello.Listen, nonce), hello.Signature) {
		return nil, errors.New("invalid signature; the gateway must keep the Host header")
	}
	r.mu.Lock()
	group := r.groups[hello.Group]
	r.mu.Unlock()
	if group == nil {
		group = &relayGroup{members: newGroup(hello.Group), sessions: map[*relaySession]struct{}{}}
	}
	// Verify signatures here, outside the relay's lock.
	group.members.Merge(hello.Statements)
	return &relaySession{group: group, device: hello.Device, listen: hello.Listen, statements: hello.Statements, ws: ws, out: make(chan message, 64), peers: make(chan struct{}, 1)}, nil
}

func (r *Relay) register(s *relaySession) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := s.group.members.ID()
	if current := r.groups[id]; current != nil {
		s.group = current
	}
	// A worker's own add is forgotten while it is not registered.
	s.group.members.Merge(s.statements)
	s.statements = nil
	role, ok := s.group.members.Role(s.device)
	if !ok || role == Enroll {
		s.evidence = s.group.members.history(s.device)
		r.changedLocked(s.group)
		return ErrRemoved
	}
	limit := maxGroupSessions
	if role == Worker {
		limit /= 2 // workers must not keep computers out
	}
	if len(s.group.sessions) >= limit || r.groups[id] == nil && !r.makeRoomLocked() {
		return errCrowded
	}
	r.groups[id] = s.group
	for other := range s.group.sessions {
		if s.listen && other.listen && other.device == s.device {
			delete(s.group.sessions, other)
			other.cancel(errReplaced)
		}
	}
	s.group.sessions[s] = struct{}{}
	r.changedLocked(s.group)
	return nil
}

func (r *Relay) unregister(s *relaySession) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(s.group.sessions, s)
	r.changedLocked(s.group)
	if len(s.group.sessions) == 0 {
		s.group.idle = time.Now()
	}
}

// makeRoomLocked forgets the group that has been idle for longest if the relay
// is full. Its devices bring their statements again.
func (r *Relay) makeRoomLocked() bool {
	if len(r.groups) < maxGroups {
		return true
	}
	var oldest *relayGroup
	for _, group := range r.groups {
		if len(group.sessions) == 0 && (oldest == nil || group.idle.Before(oldest.idle)) {
			oldest = group
		}
	}
	if oldest == nil {
		return false
	}
	delete(r.groups, oldest.members.ID())
	return true
}

func (r *Relay) changed(group *relayGroup) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changedLocked(group)
}

// changedLocked disconnects devices that were removed and tells the others.
func (r *Relay) changedLocked(group *relayGroup) {
	online := map[ID]bool{}
	for s := range group.sessions {
		if _, ok := group.members.Role(s.device); !ok {
			delete(group.sessions, s)
			s.evidence = group.members.history(s.device)
			s.cancel(ErrRemoved)
			continue
		}
		online[s.device] = true
	}
	group.members.forgetEnrolled(func(id ID) bool { return online[id] })
	for s := range group.sessions {
		select {
		case s.peers <- struct{}{}:
		default:
		}
	}
}

func (r *Relay) peersMessage(group *relayGroup) message {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := message{Type: typePeers, Statements: group.members.Statements(true)}
	for s := range group.sessions {
		if s.listen {
			m.Online = append(m.Online, s.device)
		}
	}
	return m
}

func (r *Relay) write(s *relaySession) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		var err error
		select {
		case <-s.ctx.Done():
			s.refuse(context.Cause(s.ctx))
			return
		case m := <-s.out:
			// A device must know another before it is asked to let it in.
			select {
			case <-s.peers:
				err = s.write(r.peersMessage(s.group))
			default:
			}
			if err == nil {
				err = s.write(m)
			}
		case <-s.peers:
			err = s.write(r.peersMessage(s.group))
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(s.ctx, pingTimeout)
			err = s.ws.Ping(ctx)
			cancel()
		}
		if err != nil {
			s.cancel(err)
		}
	}
}

func (s *relaySession) write(m message) error {
	ctx, cancel := context.WithTimeout(context.Background(), pingTimeout)
	defer cancel()
	return wsjson.Write(ctx, s.ws, m)
}

// refuse ends the connection. A removed device gets the signed proof, since it
// does not take the relay's word for it.
func (s *relaySession) refuse(reason error) {
	if errors.Is(reason, ErrRemoved) && len(s.evidence) > 0 {
		_ = s.write(message{Type: typePeers, Statements: s.evidence})
	}
	if errors.Is(reason, ErrRemoved) || errors.Is(reason, errReplaced) || errors.Is(reason, errCrowded) {
		_ = s.ws.Close(websocket.StatusPolicyViolation, reason.Error())
	}
	_ = s.ws.CloseNow()
}

func (s *relaySession) send(m message) {
	select {
	case s.out <- m:
	default:
		s.cancel(errors.New("the device does not read its messages"))
	}
}

func (r *Relay) handle(s *relaySession, m message) {
	switch m.Type {
	case typeLearn:
		if s.group.members.Merge(m.Statements) {
			r.changed(s.group)
		}
	case typeDial:
		circuit, err := r.dial(s, m.Device)
		answer := message{Type: typeCircuit, Ref: m.Ref, Circuit: circuit}
		if err != nil {
			answer.Error = err.Error()
		}
		s.send(answer)
	}
}

func (r *Relay) dial(from *relaySession, to ID) (string, error) {
	if role, _ := from.group.members.Role(from.device); !role.controls() {
		return "", errors.New("this device may not control others")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for s := range from.group.sessions {
		if s.listen && s.device == to {
			return r.introduceLocked(s)
		}
	}
	return "", ErrOffline
}

// introduceLocked asks a device to join a new circuit.
func (r *Relay) introduceLocked(to *relaySession) (string, error) {
	if to.group.circuits >= maxGroupCircuits {
		return "", errors.New("too many circuits")
	}
	c := &relayCircuit{id: randomID(), group: to.group, second: make(chan *websocket.Conn), done: make(chan struct{})}
	r.circuits[c.id] = c
	c.group.circuits++
	time.AfterFunc(circuitWait, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if c.joined < 2 {
			r.closeLocked(c)
		}
	})
	to.send(message{Type: typeIncoming, Circuit: c.id})
	return c.id, nil
}

func (r *Relay) closeLocked(c *relayCircuit) {
	select {
	case <-c.done:
	default:
		delete(r.circuits, c.id)
		c.group.circuits--
		close(c.done)
	}
}

func (r *Relay) handleCircuit(w http.ResponseWriter, req *http.Request) {
	r.join(w, req, req.PathValue("id"))
}

func (r *Relay) join(w http.ResponseWriter, req *http.Request, id string) {
	r.mu.Lock()
	c := r.circuits[id]
	if c == nil || c.joined == 2 {
		r.mu.Unlock()
		http.Error(w, "no such circuit", http.StatusNotFound)
		return
	}
	c.joined++
	first := c.joined == 1
	r.mu.Unlock()

	ws, err := websocket.Accept(w, req, nil)
	if err != nil {
		r.mu.Lock()
		r.closeLocked(c)
		r.mu.Unlock()
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxMessage)
	if !first {
		select {
		case c.second <- ws:
			<-c.done
		case <-c.done:
		}
		return
	}
	defer func() {
		r.mu.Lock()
		r.closeLocked(c)
		r.mu.Unlock()
	}()
	select {
	case second := <-c.second:
		ctx, cancel := context.WithCancel(r.ctx)
		defer cancel()
		splice(ctx, ws, second)
	case <-c.done:
	case <-r.ctx.Done():
	}
}

func splice(ctx context.Context, a, b *websocket.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var copies sync.WaitGroup
	for _, pair := range [][2]*websocket.Conn{{a, b}, {b, a}} {
		from, to := pair[0], pair[1]
		copies.Go(func() {
			defer cancel()
			for {
				kind, data, err := from.Read(ctx)
				if err != nil || kind != websocket.MessageBinary || to.Write(ctx, kind, data) != nil {
					return
				}
			}
		})
		// Gateways close connections that stay silent. A busy reader answers no
		// ping, so a missing answer means nothing here.
		go func() {
			ticker := time.NewTicker(pingInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				ping, stop := context.WithTimeout(ctx, pingTimeout)
				_ = from.Ping(ping)
				stop()
			}
		}()
	}
	copies.Wait()
}

// ListenAndServe runs an HTTP relay behind a gateway that terminates TLS.
func (r *Relay) ListenAndServe(ctx context.Context, port int) error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return err
	}
	defer r.Close()
	server := &http.Server{Handler: r, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	defer context.AfterFunc(ctx, func() { r.Close(); _ = server.Close() })()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
