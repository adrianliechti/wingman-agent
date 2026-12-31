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
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/coder/websocket"
)

// testRelay keeps its address when it restarts.
type testRelay struct {
	mu    sync.Mutex
	relay *Relay
	url   string
	seen  *recorder
}

func (l *testRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	relay := l.relay
	l.mu.Unlock()
	relay.ServeHTTP(w, r)
}

func (l *testRelay) restart() {
	l.mu.Lock()
	previous := l.relay
	l.relay = NewRelay()
	l.mu.Unlock()
	previous.Close()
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

func startRelay(t *testing.T) *testRelay {
	t.Helper()
	l := &testRelay{relay: NewRelay()}
	server := httptest.NewUnstartedServer(l)
	l.seen = &recorder{Listener: server.Listener}
	server.Listener = l.seen
	server.Start()
	l.url = server.URL
	t.Cleanup(func() {
		l.mu.Lock()
		l.relay.Close()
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
func pair(t *testing.T) (relay *testRelay, home, office *Device, password string) {
	t.Helper()
	relay, password = startRelay(t), NewPassword()
	return relay, join(t, relay, password, "home", Control), join(t, relay, password, "office", Control), password
}

func join(t *testing.T, relay *testRelay, password, name string, role Role) *Device {
	t.Helper()
	testenv.WingmanHome(t)
	d, err := Join(t.Context(), relay.url, password, name, role)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestControlAnotherComputer(t *testing.T) {
	relay, home, office, password := pair(t)
	serve(t, home)
	c := client(t, office)
	if _, err := c.Exchange(t.Context(), home.ID); err != nil {
		t.Fatal(err)
	}
	if office.NameOf(home.ID) != "home" || home.NameOf(office.ID) != "office" {
		t.Fatalf("names: %q and %q", office.NameOf(home.ID), home.NameOf(office.ID))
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
	for _, secret := range []string{"PLAINTEXT-MARKER", "/echo", "/hello", `"office"`, `"home"`, password, strings.ReplaceAll(password, "-", "")} {
		if bytes.Contains(seen, []byte(secret)) {
			t.Errorf("the relay saw %s", secret)
		}
	}
}

func TestWorkersControlNothing(t *testing.T) {
	_, home, office, password := pair(t)
	serve(t, office)
	key, err := home.NewWorkerKey(password, "ci", time.Hour)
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
}

func TestClientOnlyComputerCannotBeUsed(t *testing.T) {
	relay, home, office, password := pair(t)
	serve(t, home)
	laptop := join(t, relay, password, "laptop", ClientOnly)
	if _, err := get(client(t, laptop), home.ID, "/hello"); err != nil {
		t.Fatalf("the laptop cannot use the home computer: %v", err)
	}
	if err := laptop.Serve(t.Context(), testHandler(), func(error) {}); err == nil {
		t.Fatal("the laptop let others in")
	}
	c := client(t, office)
	if _, err := c.Online(t.Context()); err != nil {
		t.Fatal(err)
	}
	if role, _ := office.Group.Role(laptop.ID); role != ClientOnly {
		t.Fatalf("the office sees the laptop as %q", role)
	}
	if _, err := get(c, laptop.ID, "/hello"); !errors.Is(err, ErrOffline) {
		t.Fatalf("the office reached the laptop: %v", err)
	}
}

func TestRemovalCutsLiveConnections(t *testing.T) {
	relay, home, office, password := pair(t)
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

	for _, wrong := range []string{"", password[:len(password)-1], NewPassword()} {
		if err := home.Remove(office.ID, wrong); err == nil {
			t.Fatalf("removed a device with the password %q", wrong)
		}
	}
	if err := home.Remove(office.ID, password); err != nil {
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
	relay.restart()
	eventually(t, "the relay refuses the removed device", func() bool {
		_, err := client(t, office).Online(t.Context())
		return errors.Is(err, errRejected) || errors.Is(err, ErrRemoved)
	})
}

func TestLeavingIsToldWhileTheGroupChanges(t *testing.T) {
	relay, home, office, _ := pair(t)
	c := client(t, office)
	if _, err := c.Online(t.Context()); err != nil {
		t.Fatal(err)
	}
	relay.relay.mu.Lock()
	group := relay.relay.groups[home.Group.ID()]
	relay.relay.mu.Unlock()
	// Saving takes a while, and a message about the group arrives meanwhile.
	locked, saved := make(chan struct{}), make(chan error, 1)
	go func() {
		saved <- lockState(office.path, func() error {
			close(locked)
			time.Sleep(100 * time.Millisecond)
			relay.relay.changed(group)
			time.Sleep(100 * time.Millisecond)
			return nil
		})
	}()
	<-locked
	if _, untold, err := c.Remove(t.Context(), office.ID, ""); untold != nil || err != nil {
		t.Fatalf("untold %v, %v", untold, err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	eventually(t, "the relay to know", func() bool {
		_, ok := group.members.Role(office.ID)
		return !ok
	})
}

func TestWorkersOutliveTheRelayAndNotTheirKey(t *testing.T) {
	relay, home, office, password := pair(t)
	key, err := home.NewWorkerKey(password, "ci", time.Hour)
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
	relay.restart()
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
	if err := home.Remove(first.ID, password); err == nil {
		t.Fatal("removed a single worker, which would come back")
	}
	id, err := home.Find("ci")
	if err != nil {
		t.Fatal(err)
	}
	if _, untold, err := c.Remove(t.Context(), id, password); untold != nil || err != nil {
		t.Fatal(untold, err)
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
	relay, home, office, password := pair(t)
	laptop := join(t, relay, password, "laptop", Control)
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

func TestPasswordFindsTypingMistakes(t *testing.T) {
	password := NewPassword()
	want, err := groupKey(password)
	if err != nil || len(password) != 29 {
		t.Fatal(password, err)
	}
	for _, same := range []string{strings.ToUpper(password), " " + strings.ReplaceAll(password, "-", " ") + "\n", strings.ReplaceAll(password, "-", "")} {
		if key, err := groupKey(same); err != nil || !key.Equal(want) {
			t.Errorf("%q: %v", same, err)
		}
	}
	other := byte('a')
	if password[0] == other {
		other = 'b'
	}
	for _, wrong := range []string{"", "correct horse battery staple", password[:28], password + "a", string(other) + password[1:]} {
		if _, err := groupKey(wrong); err == nil {
			t.Errorf("accepted %q", wrong)
		}
	}
}

func TestGroupsShareARelay(t *testing.T) {
	relay, home, office, _ := pair(t)
	serve(t, home)
	stranger := join(t, relay, NewPassword(), "stranger", Control)
	serve(t, stranger)
	for _, d := range []*Device{office, stranger} {
		online, err := client(t, d).Online(t.Context())
		if err != nil || len(online) != 1 || (online[0] == home.ID) != (d == office) {
			t.Fatalf("%s sees %v, %v", d.Name, online, err)
		}
	}
	// Asking the relay for a device of another group gets nowhere.
	s, err := stranger.connect(t.Context(), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.request(t.Context(), message{Type: typeDial, Device: home.ID}); err == nil {
		t.Fatal("the relay connected two groups")
	}
	if h := (&host{device: home}); h.allowed(stranger.ID) {
		t.Fatal("the host would let another group in")
	}
}

func TestRelayForgetsTheLongestIdleGroup(t *testing.T) {
	r := NewRelay()
	defer r.Close()
	start := time.Now()
	id := func(i int) ID { return ID(fmt.Sprint(i)) }
	for i := range maxGroups {
		r.groups[id(i)] = &relayGroup{members: newGroup(id(i)), sessions: map[*relaySession]struct{}{}, idle: start.Add(time.Duration(maxGroups-i) * time.Second)}
	}
	r.groups[id(maxGroups-1)].sessions[&relaySession{}] = struct{}{}
	if !r.makeRoomLocked() || r.groups[id(maxGroups-2)] != nil || len(r.groups) != maxGroups-1 {
		t.Fatal("not the group that was idle for longest")
	}
	for _, group := range r.groups {
		group.sessions[&relaySession{}] = struct{}{}
	}
	r.groups["new"] = r.groups[id(0)]
	if r.makeRoomLocked() {
		t.Fatal("forgot a group in use")
	}
}

func TestWorkersLeaveRoomForComputersAtTheRelay(t *testing.T) {
	r := NewRelay()
	defer r.Close()
	root, workers, box, home := newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	group := &relayGroup{members: newGroup(root.id), sessions: map[*relaySession]struct{}{}}
	statements := []Signed{root.add(t, root.id, workers, Enroll, 0), workers.add(t, root.id, box, Worker, 0), root.add(t, root.id, home, Control, 0)}
	register := func(device signer) error {
		return r.register(&relaySession{group: group, device: device.id, statements: statements})
	}
	for range maxGroupSessions / 2 {
		if err := register(box); err != nil {
			t.Fatal(err)
		}
	}
	if err := register(box); !errors.Is(err, errCrowded) {
		t.Fatalf("a worker took more than its share: %v", err)
	}
	if err := register(home); err != nil {
		t.Fatalf("no room for a computer: %v", err)
	}
}

func TestRequestsDoNotOutliveTheirCaller(t *testing.T) {
	_, _, office, _ := pair(t)
	c := client(t, office)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Online(ctx); !errors.Is(err, context.Canceled) || c.session != nil {
		t.Fatalf("connected for nobody: %v", err)
	}
}

// Programs of one computer take turns, so that they do not push each other out.
func TestSecondHostOfAComputerWaits(t *testing.T) {
	_, home, _, _ := pair(t)
	ctx, cancel := context.WithCancel(t.Context())
	first, online := make(chan error, 1), make(chan struct{}, 1)
	go func() {
		first <- home.Serve(ctx, testHandler(), func(err error) {
			if err == nil {
				online <- struct{}{}
			}
		})
	}()
	<-online
	heard := make(chan error, 16)
	secondCtx, stop := context.WithCancel(t.Context())
	second := make(chan error, 1)
	go func() { second <- home.Serve(secondCtx, testHandler(), func(err error) { heard <- err }) }()
	if err := <-heard; !errors.Is(err, ErrServing) {
		t.Fatalf("the second host heard %v", err)
	}
	select {
	case err := <-first:
		t.Fatalf("the first host stopped: %v", err)
	default:
	}
	cancel()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-heard:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second host did not take over")
	}
	stop()
	if err := <-second; err != nil {
		t.Fatal(err)
	}
}

func TestCopiedKeyTakesOver(t *testing.T) {
	_, home, _, _ := pair(t)
	stopped := serve(t, home)
	saved, err := readState(home.path)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := newDevice(saved, filepath.Join(t.TempDir(), StateFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := copied.write(); err != nil {
		t.Fatal(err)
	}
	serve(t, copied)
	select {
	case err := <-stopped:
		if !errors.Is(err, errReplaced) {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("both hosts kept the device")
	}
}

func TestStrangersCannotJoinAGroup(t *testing.T) {
	relay, home, _, _ := pair(t)
	other := join(t, relay, NewPassword(), "other", Control)
	other.Group = home.Group
	if _, err := other.connect(t.Context(), true, nil); !errors.Is(err, ErrRemoved) {
		t.Fatalf("a stranger got in: %v", err)
	}
	// It claims to belong, without the password's signature.
	claimed := newGroup(home.Group.ID())
	forged := Statement{Op: opAdd, Group: claimed.ID(), Device: other.ID, Role: Control, By: claimed.ID()}
	signed, err := signStatement(other.key, forged)
	if err != nil {
		t.Fatal(err)
	}
	claimed.adds[other.ID] = []member{{forged, signed}}
	other.Group, other.path = claimed, ""
	if _, err := other.connect(t.Context(), true, nil); !errors.Is(err, errRejected) {
		t.Fatalf("the relay let a stranger in: %v", err)
	}
	for _, path := range []string{circuitPath + "00"} {
		if response, err := http.Get(relay.url + path); err != nil || response.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %v, %v", path, response, err)
		}
	}
}

func TestStateIsPrivateAndRelaysNeedHTTPS(t *testing.T) {
	relay := startRelay(t)
	password := NewPassword()
	d := join(t, relay, password, "home", Control)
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
	if _, err := Join(t.Context(), relay.url, password, "twice", Control); !errors.Is(err, errInGroup) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(d.path); err != nil || bytes.Contains(data, []byte(password)) {
		t.Fatal("the password is on the disk", err)
	}
	if err := d.Remove(d.ID, ""); err != nil {
		t.Fatal(err)
	}
	if again, err := Join(t.Context(), relay.url, password, "home", Control); err != nil || again.ID == d.ID {
		t.Fatal("a removed computer could not join again", err)
	}
	for _, address := range []string{"http://relay.example.com", "relay.example.com", "https://a@relay.example.com", "https://relay.example.com/path"} {
		if _, err := parseRelay(address); err == nil {
			t.Errorf("accepted %s", address)
		}
	}
}
