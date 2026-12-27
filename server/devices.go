package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/server/ahp"
)

const (
	// devicePrefix starts the name of a project or a window instance of another
	// computer: device:<id>:<directory or instance>.
	devicePrefix    = "device:"
	maxDeviceAnswer = 4 << 20
)

var (
	errNotJoined     = errors.New("this computer has not joined the others")
	errUnknownDevice = errors.New("this computer is not one of yours")
)

// devices connects a server to the user's other computers while this one
// belongs to a relay group, whichever process joined or left it.
type devices struct {
	ctx     context.Context
	handler http.Handler // what the others may use here

	change sync.Mutex // held while the link is replaced, or used to leave

	mu   sync.Mutex
	link *deviceLink // nil while this computer has not joined
}

type deviceLink struct {
	device *device.Device
	client *device.Client
	stop   context.CancelFunc
	served sync.WaitGroup

	mu     sync.Mutex
	status error // why the others cannot use this computer now
}

func newDevices(ctx context.Context, handler http.Handler) *devices {
	return &devices{ctx: ctx, handler: handler}
}

func (d *devices) run() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	defer d.close()
	for {
		d.refresh()
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *devices) close() {
	d.mu.Lock()
	link := d.link
	d.link = nil
	d.mu.Unlock()
	if link != nil {
		link.close()
	}
}

func (l *deviceLink) close() {
	l.stop()
	l.client.Close()
	l.served.Wait()
}

func (l *deviceLink) setStatus(err error) {
	l.mu.Lock()
	l.status = err
	l.mu.Unlock()
}

// refresh follows the state file: joining and leaving can happen in any process.
func (d *devices) refresh() {
	d.change.Lock()
	defer d.change.Unlock()
	if link := d.current(); link != nil {
		if link.device.Check() == nil {
			return
		}
		d.close()
	}
	self, err := device.Open()
	if err != nil || self.Check() != nil || d.ctx.Err() != nil {
		return
	}
	ctx, stop := context.WithCancel(d.ctx)
	client, err := self.NewClient(ctx)
	if err != nil {
		stop()
		return
	}
	link := &deviceLink{device: self, client: client, stop: stop}
	if role, _ := self.Group.Role(self.ID); role == device.Control {
		link.status = errors.New("connecting")
		link.served.Go(func() {
			if err := self.Serve(ctx, d.handler, link.setStatus); err != nil {
				link.setStatus(err)
			}
		})
	}
	d.mu.Lock()
	d.link = link
	d.mu.Unlock()
}

func (d *devices) current() *deviceLink {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.link
}

// Reachable reports whether the user's other computers count on this server.
func (s *Server) Reachable() bool {
	if s.devices == nil {
		return false
	}
	link := s.devices.current()
	if link == nil {
		return false
	}
	role, _ := link.device.Group.Role(link.device.ID)
	return role == device.Control
}

type devicesResponse struct {
	Joined bool   `json:"joined"`
	Relay  string `json:"relay,omitempty"`
	Name   string `json:"name"` // of this computer, or a suggestion for it
	// Client says that the others cannot use this computer.
	Client  bool             `json:"client,omitempty"`
	Error   string           `json:"error,omitempty"` // why the others are out of reach
	Devices []deviceResponse `json:"devices"`
}

type deviceResponse struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Kind     string       `json:"kind"` // computer, client, worker or key
	This     bool         `json:"this,omitempty"`
	Online   bool         `json:"online,omitempty"`
	Platform string       `json:"platform,omitempty"`
	Agents   []AgentEntry `json:"agents"`
	Error    string       `json:"error,omitempty"`
}

func (d *devices) overview(ctx context.Context) devicesResponse {
	link := d.current()
	if link == nil {
		return devicesResponse{Name: ComputerName(), Devices: []deviceResponse{}}
	}
	self := link.device
	role, _ := self.Group.Role(self.ID)
	result := devicesResponse{Joined: true, Relay: self.Relay(), Name: self.Name, Client: role == device.ClientOnly, Devices: []deviceResponse{}}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	online, err := link.client.Online(ctx)
	if err != nil {
		result.Error = err.Error()
	}
	var calls sync.WaitGroup
	entries := make(map[device.ID]*deviceResponse)
	for _, id := range self.Group.Devices() {
		role, _ := self.Group.Role(id)
		entry := &deviceResponse{ID: string(id), Kind: deviceKind(role), This: id == self.ID, Online: slices.Contains(online, id), Agents: []AgentEntry{}}
		entries[id] = entry
		if entry.This {
			link.mu.Lock()
			if entry.Online = link.status == nil && role == device.Control; link.status != nil {
				entry.Error = link.status.Error()
			}
			link.mu.Unlock()
			entry.Agents, _ = availableAgents()
			continue
		}
		if !entry.Online {
			continue
		}
		calls.Go(func() {
			if _, err := link.client.Exchange(ctx, id); err != nil {
				entry.Error = err.Error()
				return
			}
			var computer Computer
			if err := link.call(ctx, id, http.MethodGet, "/api/computer", nil, &computer); err != nil {
				entry.Error = err.Error()
				return
			}
			entry.Platform, entry.Agents = computer.Platform, append(entry.Agents, computer.Agents...)
		})
	}
	calls.Wait()
	for id, entry := range entries {
		// The exchange tells the names.
		entry.Name = self.NameOf(id)
		result.Devices = append(result.Devices, *entry)
	}
	slices.SortFunc(result.Devices, func(a, b deviceResponse) int {
		if a.This != b.This {
			if a.This {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return result
}

func deviceKind(role device.Role) string {
	switch role {
	case device.ClientOnly:
		return "client"
	case device.Worker:
		return "worker"
	case device.Enroll:
		return "key"
	}
	return "computer"
}

// ComputerName is the name this computer suggests for itself.
func ComputerName() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	return cmp.Or(name, "computer")
}

type statusError struct {
	status  int
	message string
}

func (e *statusError) Error() string { return e.message }

// call asks a device for JSON.
func (l *deviceLink) call(ctx context.Context, id device.ID, method, path string, body, out any) error {
	if _, ok := l.device.Group.Role(id); !ok {
		return errUnknownDevice
	}
	return CallDevice(ctx, l.client.Transport(), id, method, path, body, out)
}

// CallDevice makes a request to the host of another device and decodes its answer.
func CallDevice(ctx context.Context, transport http.RoundTripper, id device.ID, method, path string, body, out any) error {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, device.URL(id)+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, maxDeviceAnswer))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		message := strings.TrimSpace(string(answer[:min(len(answer), 1000)]))
		return &statusError{status: response.StatusCode, message: cmp.Or(message, fmt.Sprintf("the device answered %d", response.StatusCode))}
	}
	return json.Unmarshal(answer, out)
}

// splitDevice takes apart the name of another computer's project or instance.
func splitDevice(name string) (id device.ID, rest string, ok bool) {
	name, ok = strings.CutPrefix(name, devicePrefix)
	if !ok {
		return "", "", false
	}
	key, rest, ok := strings.Cut(name, ":")
	return device.ID(key), rest, ok
}

// routeDevice serves what concerns other computers: their list, and the
// windows that show a project of theirs.
func (s *Server) routeDevice(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/devices" || strings.HasPrefix(r.URL.Path, "/api/devices/") {
		s.devices.ServeHTTP(w, r)
		return true
	}
	instance := requestInstance(r)
	if id, instance, ok := splitDevice(instance); ok {
		s.serveDeviceWindow(w, r, id, instance)
		return true
	}
	if project := r.URL.Query().Get("project"); instance == "" && r.Method == http.MethodGet && r.URL.Path == "/api/workspace" {
		if id, dir, ok := splitDevice(project); ok {
			s.serveDeviceWorkspace(w, r, id, "", dir)
			return true
		}
	}
	return false
}

func (s *Server) serveDeviceWindow(w http.ResponseWriter, r *http.Request, id device.ID, instance string) {
	// The other computer does not see the page's origin.
	if !ahp.OriginAllowed(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/settings/window.sidebar.position":
		// Preferences belong to the computer in front of the user.
		s.handleWindowSidebarSettings(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/workspace":
		s.serveDeviceWorkspace(w, r, id, instance, "")
	case r.URL.Path == "/ahp", r.URL.Path == "/content", strings.HasPrefix(r.URL.Path, "/api/workspace/"), strings.HasPrefix(r.URL.Path, "/api/v2/"):
		link := s.devices.current()
		if link == nil {
			http.Error(w, errNotJoined.Error(), http.StatusBadGateway)
			return
		}
		if _, ok := link.device.Group.Role(id); !ok {
			http.Error(w, errUnknownDevice.Error(), http.StatusNotFound)
			return
		}
		proxy, err := deviceProxy(device.URL(id), link.client.Transport(), func(r *http.Request) {
			query := r.URL.Query()
			if query.Has("instance") {
				query.Set("instance", instance)
				r.URL.RawQuery = query.Encode()
			}
			if r.Header.Get(instanceHeader) != "" {
				r.Header.Set(instanceHeader, instance)
			}
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		proxy.ServeHTTP(w, r)
	default:
		http.Error(w, "not available for another computer", http.StatusNotFound)
	}
}

// serveDeviceWorkspace opens a project on another computer, or describes one
// that is open. The answer names the computer, which later requests repeat.
func (s *Server) serveDeviceWorkspace(w http.ResponseWriter, r *http.Request, id device.ID, instance, dir string) {
	link := s.devices.current()
	if link == nil {
		http.Error(w, errNotJoined.Error(), http.StatusBadGateway)
		return
	}
	query := url.Values{}
	if instance != "" {
		query.Set("instance", instance)
	} else {
		query.Set("project", dir)
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	var workspace map[string]any
	if err := link.call(ctx, id, http.MethodGet, "/api/workspace?"+query.Encode(), nil, &workspace); err != nil {
		writeDeviceError(w, err)
		return
	}
	workspace["device"] = map[string]string{"id": string(id), "name": link.device.NameOf(id)}
	workspace["window.sidebar.position"] = s.windowSidebarPosition()
	writeJSON(w, workspace)
}

func writeDeviceError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	var answered *statusError
	if errors.As(err, &answered) && answered.status >= 400 && answered.status < 600 {
		status = answered.status
	}
	http.Error(w, err.Error(), status)
}

func (d *devices) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/devices", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, d.overview(r.Context())) })
	mux.HandleFunc("POST /api/devices/password", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"password": device.NewPassword()})
	})
	mux.HandleFunc("POST /api/devices/join", d.handleJoin)
	mux.HandleFunc("POST /api/devices/{id}/remove", d.handleRemove)
	mux.HandleFunc("GET /api/devices/{id}/folders", d.handleFolders)
	mux.HandleFunc("POST /api/devices/{id}/folders", d.handleFolders)
	mux.ServeHTTP(w, r)
}

func (d *devices) handleJoin(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Relay    string `json:"relay"`
		Password string `json:"password"`
		Name     string `json:"name"`
		Client   bool   `json:"client"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&request); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	role := device.Control
	if request.Client {
		role = device.ClientOnly
	}
	if _, err := device.Join(r.Context(), strings.TrimSpace(request.Relay), request.Password, cmp.Or(strings.TrimSpace(request.Name), ComputerName()), role); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	d.refresh()
	writeJSON(w, d.overview(r.Context()))
}

// handleRemove takes a device out of the group, or this computer itself.
func (d *devices) handleRemove(w http.ResponseWriter, r *http.Request) {
	link := d.current()
	if link == nil {
		http.Error(w, errNotJoined.Error(), http.StatusConflict)
		return
	}
	var request struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&request); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	id := device.ID(r.PathValue("id"))
	if _, ok := link.device.Group.Role(id); !ok {
		http.Error(w, "unknown device", http.StatusNotFound)
		return
	}
	result, err := d.remove(r.Context(), link, id, request.Password)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if id == link.device.ID {
		d.refresh()
	}
	response := d.overview(r.Context())
	if result != nil {
		response.Error = "The relay was not told, so remove it on the other computers as well: " + result.Error()
	}
	writeJSON(w, response)
}

// remove also tells the computers that are online, whatever the relay does.
// The first result is why the relay did not hear of it.
func (d *devices) remove(ctx context.Context, link *deviceLink, id device.ID, password string) (untold, err error) {
	d.change.Lock()
	defer d.change.Unlock()
	online, _ := link.client.Online(ctx)
	if err := link.device.Remove(id, password); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	untold = link.client.Publish(ctx)
	var calls sync.WaitGroup
	for _, other := range online {
		if other != id && other != link.device.ID {
			calls.Go(func() { _, _ = link.client.Exchange(ctx, other) })
		}
	}
	calls.Wait()
	if id == link.device.ID {
		err = link.device.Forget()
	}
	return untold, err
}

func (d *devices) handleFolders(w http.ResponseWriter, r *http.Request) {
	link := d.current()
	if link == nil {
		http.Error(w, errNotJoined.Error(), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	id := device.ID(r.PathValue("id"))
	const path = "/api/computer/folders"
	if r.Method == http.MethodGet {
		var folders Folders
		if err := link.call(ctx, id, http.MethodGet, path+"?"+url.Values{"path": {r.URL.Query().Get("path")}}.Encode(), nil, &folders); err != nil {
			writeDeviceError(w, err)
			return
		}
		writeJSON(w, folders)
		return
	}
	var folder struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&folder); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if err := link.call(ctx, id, http.MethodPost, path, folder, &folder); err != nil {
		writeDeviceError(w, err)
		return
	}
	writeJSON(w, map[string]string{"project": devicePrefix + string(id) + ":" + folder.Path})
}
