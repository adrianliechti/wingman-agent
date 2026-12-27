package device

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/coder/websocket"
)

// lateRelay has an address before the group that it serves exists.
type lateRelay struct {
	mu    sync.Mutex
	relay *Relay
	url   string
	seen  *recorder
}

func (l *lateRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	relay := l.relay
	l.mu.Unlock()
	relay.ServeHTTP(w, r)
}

func (l *lateRelay) serve(t *testing.T, groups ...ID) {
	t.Helper()
	relay, err := NewRelay(groups)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	previous := l.relay
	l.relay = relay
	l.mu.Unlock()
	if previous != nil {
		previous.Close()
	}
}

// recorder keeps what each of a server's sockets receives.
type recorder struct {
	net.Listener
	mu    sync.Mutex
	conns []*recordedConn
}

func (r *recorder) Accept() (net.Conn, error) {
	conn, err := r.Listener.Accept()
	if err != nil {
		return nil, err
	}
	recorded := &recordedConn{Conn: conn}
	r.mu.Lock()
	r.conns = append(r.conns, recorded)
	r.mu.Unlock()
	return recorded, nil
}

type recordedConn struct {
	net.Conn
	mu   sync.Mutex
	data []byte
}

func (c *recordedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	c.data = append(c.data, p[:n]...)
	c.mu.Unlock()
	return n, err
}

// payloads returns what the relay could read: the unmasked WebSocket messages.
func (r *recorder) payloads() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all []byte
	for _, c := range r.conns {
		c.mu.Lock()
		_, frames, _ := bytes.Cut(c.data, []byte("\r\n\r\n"))
		for len(frames) >= 6 && frames[1]&0x80 != 0 {
			size, rest := int(frames[1]&0x7f), frames[2:]
			switch {
			case size == 126 && len(rest) >= 6:
				size, rest = int(binary.BigEndian.Uint16(rest)), rest[2:]
			case size == 127 && len(rest) >= 12:
				size, rest = int(binary.BigEndian.Uint64(rest)), rest[8:]
			}
			if len(rest) < 4+size {
				break
			}
			for i, value := range rest[4 : 4+size] {
				all = append(all, value^rest[i%4])
			}
			frames = rest[4+size:]
		}
		c.mu.Unlock()
	}
	return all
}

func startRelay(t *testing.T) *lateRelay {
	t.Helper()
	l := &lateRelay{}
	server := httptest.NewUnstartedServer(l)
	l.seen = &recorder{Listener: server.Listener}
	server.Listener = l.seen
	server.Start()
	l.url = server.URL
	t.Cleanup(func() {
		l.mu.Lock()
		if l.relay != nil {
			l.relay.Close()
		}
		l.mu.Unlock()
		server.Close()
	})
	return l
}

func testHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Proto) })
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			kind, data, err := ws.Read(r.Context())
			if err != nil || ws.Write(r.Context(), kind, data) != nil {
				return
			}
		}
	})
	return mux
}

// serve runs a device's host until the test ends and waits for the relay.
func serve(t *testing.T, d *Device) (stopped <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	online, done := make(chan struct{}, 16), make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		done <- d.Serve(ctx, testHandler(), func(err error) {
			if err == nil {
				online <- struct{}{}
			}
		})
	}()
	t.Cleanup(func() { cancel(); <-finished })
	select {
	case <-online:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("the host did not connect")
	}
	return done
}

func client(t *testing.T, d *Device) *Client {
	t.Helper()
	c, err := d.NewClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func get(c *Client, id ID, path string) (string, error) {
	response, err := (&http.Client{Transport: c.Transport(), Timeout: 20 * time.Second}).Get(URL(id) + path)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err == nil && response.StatusCode != http.StatusOK {
		err = errors.New(response.Status)
	}
	return string(data), err
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatal("timed out: " + what)
}

// pair makes a group of two computers, each with its own state directory.
func pair(t *testing.T) (relay *lateRelay, home, office *Device, recovery string) {
	t.Helper()
	relay = startRelay(t)
	testenv.WingmanHome(t)
	home, recovery, err := Create(relay.url, "home")
	if err != nil {
		t.Fatal(err)
	}
	relay.serve(t, home.Group.ID())
	return relay, home, join(t, home, "office"), recovery
}

func join(t *testing.T, inviter *Device, name string) *Device {
	t.Helper()
	invite, err := inviter.Invite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	added := make(chan ID, 1)
	go func() {
		id, err := invite.Wait()
		if err != nil {
			t.Error(err)
		}
		added <- id
	}()
	testenv.WingmanHome(t)
	d, err := Join(t.Context(), invite.Link, name)
	if err != nil {
		t.Fatal(err)
	}
	if id := <-added; id != d.ID {
		t.Fatalf("the inviter added %q, not %q", id, d.ID)
	}
	return d
}

func TestControlAnotherComputer(t *testing.T) {
	relay, home, office, _ := pair(t)
	serve(t, home)
	c := client(t, office)
	if office.NameOf(home.ID) != "home" || home.NameOf(office.ID) != "office" {
		t.Fatalf("names after pairing: %q and %q", office.NameOf(home.ID), home.NameOf(office.ID))
	}
	if got, err := get(c, home.ID, "/hello"); err != nil || got != "HTTP/2.0" {
		t.Fatalf("%q, %v", got, err)
	}

	target, _ := url.Parse(URL(home.ID))
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = c.Transport()
	local := httptest.NewServer(proxy)
	defer local.Close()
	ws, _, err := websocket.Dial(t.Context(), local.URL+"/echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	echo := func() error {
		if err := ws.Write(t.Context(), websocket.MessageText, []byte("PLAINTEXT-MARKER")); err != nil {
			return err
		}
		_, got, err := ws.Read(t.Context())
		if err == nil && string(got) != "PLAINTEXT-MARKER" {
			err = fmt.Errorf("got %q", got)
		}
		return err
	}
	if err := echo(); err != nil {
		t.Fatal(err)
	}
	seen := relay.seen.payloads()
	if !bytes.Contains(seen, []byte(`"device":"`+string(home.ID)+`"`)) {
		t.Fatal("the recording does not even show what the relay may read")
	}
	for _, secret := range []string{"PLAINTEXT-MARKER", "/echo", "/hello", `"office"`, `"home"`} {
		if bytes.Contains(seen, []byte(secret)) {
			t.Errorf("the relay saw %s", secret)
		}
	}
}

func TestOnlyControlDevicesGetIn(t *testing.T) {
	_, home, office, _ := pair(t)
	serve(t, office)
	key, err := home.NewWorkerKey("ci", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	box, err := NewWorker(key, "box")
	if err != nil {
		t.Fatal(err)
	}
	serve(t, box)
	if _, err := get(client(t, home), box.ID, "/hello"); err != nil {
		t.Fatalf("a computer cannot control its worker: %v", err)
	}
	c := client(t, box)
	eventually(t, "the worker sees the office", func() bool {
		online, err := c.Online(t.Context())
		return err == nil && len(online) == 2
	})
	if _, err := get(c, office.ID, "/hello"); err == nil || !strings.Contains(err.Error(), "may not control") {
		t.Fatalf("the relay connected a worker to a computer: %v", err)
	}
	// A relay that does so anyway changes nothing: the computer checks itself.
	h := &host{device: office}
	if h.allowed(box.ID) || !h.allowed(home.ID) {
		t.Fatal("the host would let the worker in")
	}
	if _, err := box.Invite(t.Context()); err == nil {
		t.Fatal("a worker invited a device")
	}
}

func TestRemovalCutsLiveConnections(t *testing.T) {
	relay, home, office, _ := pair(t)
	serve(t, home)
	c := client(t, office)
	target, _ := url.Parse(URL(home.ID))
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = c.Transport()
	local := httptest.NewServer(proxy)
	defer local.Close()
	ws, _, err := websocket.Dial(t.Context(), local.URL+"/echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	if err := office.Remove(home.ID, ""); err == nil {
		t.Fatal("the office removed the device that added it")
	}
	if err := home.Remove(office.ID, ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("the connection outlived the removal: %v", err)
	}
	if got, err := get(c, home.ID, "/hello"); err == nil {
		t.Fatalf("a removed device got %q", got)
	}
	// A restarted relay learns of the removal from the home computer.
	relay.serve(t, home.Group.ID())
	eventually(t, "the relay refuses the removed device", func() bool {
		_, err := client(t, office).Online(t.Context())
		return errors.Is(err, errRejected) || errors.Is(err, ErrRemoved)
	})
}

func TestRecoveryKeyRemovesAnyDevice(t *testing.T) {
	_, home, office, recovery := pair(t)
	if err := office.Remove(home.ID, recovery[:len(recovery)-1]); err == nil {
		t.Fatal("accepted a wrong recovery key")
	}
	if err := office.Remove(home.ID, recovery); err != nil {
		t.Fatal(err)
	}
	if _, ok := office.Group.Role(home.ID); ok {
		t.Fatal("the device stayed")
	}
}

func TestWorkersOutliveTheRelayAndNotTheirKey(t *testing.T) {
	relay, home, office, _ := pair(t)
	key, err := home.NewWorkerKey("ci", 0)
	if err != nil {
		t.Fatal(err)
	}
	first, err := NewWorker(key, "one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewWorker(key, "two\x1b[31m")
	if err != nil {
		t.Fatal(err)
	}
	stopped := serve(t, first)
	serve(t, second)
	c := client(t, home)
	relay.serve(t, home.Group.ID())
	for _, box := range []*Device{first, second} {
		eventually(t, "the worker is back", func() bool { _, err := get(c, box.ID, "/hello"); return err == nil })
	}
	info, err := c.Exchange(t.Context(), second.ID)
	if err != nil || info.Name != "two[31m" {
		t.Fatalf("%q, %v", info.Name, err)
	}
	// The office hears the key's name from the home computer, not from a worker.
	if err := office.hear(second.ID, Info{Name: "two", Names: map[ID]string{home.Group.AddedBy(second.ID): "spoofed"}}); err != nil {
		t.Fatal(err)
	}
	if err := office.hear(home.ID, home.info()); err != nil {
		t.Fatal(err)
	}
	if _, err := office.Find("ci"); err != nil {
		t.Fatal(err)
	}
	if err := home.Remove(first.ID, ""); err == nil {
		t.Fatal("removed a single worker, which would come back")
	}
	id, err := home.Find("ci")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Remove(id, ""), c.Publish(t.Context())); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stopped:
		if !errors.Is(err, ErrRemoved) {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the worker kept running without its key")
	}
	if n := len(home.Group.Statements(false)); n != 4 {
		t.Fatalf("%d statements are saved; the workers' own ones must not be", n)
	}
}

func TestImpostorIsNotTheDialledDevice(t *testing.T) {
	relay, home, office, _ := pair(t)
	laptop := join(t, home, "laptop")
	serve(t, laptop)
	c := client(t, office)
	s, err := c.connected(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The relay claims that the laptop is the home computer.
	s.mu.Lock()
	s.online = append(s.online, home.ID)
	s.mu.Unlock()
	relay.relay.mu.Lock()
	for session := range relay.relay.groups[home.Group.ID()].sessions {
		if session.device == laptop.ID {
			session.device = home.ID
		}
	}
	relay.relay.mu.Unlock()
	if got, err := get(c, home.ID, "/hello"); err == nil || !strings.Contains(err.Error(), "another device answered") {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestHostLimitsWhatTheRelayCanOpen(t *testing.T) {
	_, home, _, _ := pair(t)
	h := &host{device: home, ctx: t.Context(), accept: make(chan net.Conn), slots: make(chan struct{}, 1), live: map[*hostConn]ID{}}
	h.slots <- struct{}{}
	h.open("refused while full")
	conn := &hostConn{Conn: &net.TCPConn{}, host: h}
	_, _ = conn.Close(), conn.Close()
	if len(h.slots) != 0 {
		t.Fatal("closing did not free the slot once")
	}
	h.open("does not exist")
	eventually(t, "a failed circuit frees its slot", func() bool { return len(h.slots) == 0 })
}

func TestInvitationWorksOnce(t *testing.T) {
	_, home, _, _ := pair(t)
	ctx, cancel := context.WithCancel(t.Context())
	invite, err := home.Invite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wrong := *invite
	wrongKey, err := home.Invite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer wrongKey.session.cancel(nil)
	added := make(chan error, 1)
	go func() { _, err := invite.Wait(); added <- err }()

	testenv.WingmanHome(t)
	broken := strings.Replace(wrong.Link, "/#", "/#AAAA", 1)
	if _, err := Join(t.Context(), broken, "x"); err == nil {
		t.Fatal("accepted a broken link")
	}
	if _, err := Join(t.Context(), invite.Link, "tablet"); err != nil {
		t.Fatal(err)
	}
	if err := <-added; err != nil {
		t.Fatal(err)
	}
	if _, err := Join(t.Context(), wrongKey.Link, "again"); !errors.Is(err, errInGroup) {
		t.Fatalf("joined twice: %v", err)
	}
	testenv.WingmanHome(t)
	if _, err := Join(t.Context(), invite.Link, "second"); err == nil {
		t.Fatal("the link worked twice")
	}
	cancel()
}

func TestSecondHostTakesOver(t *testing.T) {
	_, home, _, _ := pair(t)
	stopped := serve(t, home)
	serve(t, home)
	select {
	case err := <-stopped:
		if !errors.Is(err, errReplaced) {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("both hosts kept the device")
	}
}

func TestStrangersCannotUseTheRelay(t *testing.T) {
	relay, home, _, _ := pair(t)
	testenv.WingmanHome(t)
	other, _, err := Create(relay.url, "other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client(t, other).Online(t.Context()); !errors.Is(err, errRejected) {
		t.Fatalf("another group got in: %v", err)
	}
	other.Group = home.Group
	if _, err := other.connect(t.Context(), true, nil); !errors.Is(err, ErrRemoved) {
		t.Fatalf("a stranger got in: %v", err)
	}
	for _, path := range []string{circuitPath + "00", pairPath + "00"} {
		if response, err := http.Get(relay.url + path); err != nil || response.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %v, %v", path, response, err)
		}
	}
}

func TestStateIsPrivateAndRelaysNeedHTTPS(t *testing.T) {
	relay := startRelay(t)
	testenv.WingmanHome(t)
	d, _, err := Create(relay.url, "home")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(d.path)
	if err != nil {
		t.Fatal(err)
	}
	if os.PathSeparator == '/' && info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	again, err := Open()
	if err != nil || again.ID != d.ID || again.Name != "home" {
		t.Fatal(again, err)
	}
	if _, _, err := Create(relay.url, "twice"); !errors.Is(err, errInGroup) {
		t.Fatal(err)
	}
	for _, address := range []string{"http://relay.example.com", "relay.example.com", "https://a@relay.example.com", "https://relay.example.com/path"} {
		if _, err := parseRelay(address); err == nil {
			t.Errorf("accepted %s", address)
		}
	}
}
