// Package device lets a user's Wingman instances reach each other through a
// relay that none of them trusts. DEVICES.md describes the design.
package device

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/adrianliechti/wingman-agent/internal/filelock"
	"github.com/adrianliechti/wingman-agent/internal/statefile"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
)

// StateFile holds the device's private key in Wingman's home directory.
const StateFile = "device.json"

var (
	ErrNoGroup = errors.New("this device belongs to no group; run 'wingman devices init' or 'wingman devices join'")
	ErrRemoved = errors.New("this device is not, or no longer, part of its group")
	errInGroup = errors.New("this device already belongs to a group; run 'wingman devices leave' first")
)

type state struct {
	Key        []byte        `json:"key"` // Ed25519 seed
	Name       string        `json:"name"`
	Relay      string        `json:"relay"`
	Group      ID            `json:"group"`
	Statements []Signed      `json:"statements"`
	Names      map[ID]string `json:"names,omitempty"`
}

// Device is this machine's identity in a group.
type Device struct {
	ID    ID
	Name  string
	Group *Group

	key   ed25519.PrivateKey
	relay *url.URL
	path  string // empty for a worker, which keeps nothing

	mu    sync.Mutex
	names map[ID]string
}

func statePath() (string, error) { return layout.WingmanPath(StateFile) }

// Open loads this machine's device.
func Open() (*Device, error) {
	path, err := statePath()
	if err != nil {
		return nil, err
	}
	saved, err := readState(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoGroup
	}
	if err != nil {
		return nil, err
	}
	return newDevice(saved, path)
}

func readState(path string) (state, error) {
	var saved state
	data, err := os.ReadFile(path)
	if err != nil {
		return saved, err
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return saved, fmt.Errorf("read %s: %w", path, err)
	}
	return saved, nil
}

func newDevice(saved state, path string) (*Device, error) {
	if len(saved.Key) != ed25519.SeedSize {
		return nil, errors.New("invalid device key")
	}
	relay, err := parseRelay(saved.Relay)
	if err != nil {
		return nil, err
	}
	key := ed25519.NewKeyFromSeed(saved.Key)
	d := &Device{ID: idOf(key), Name: cleanName(saved.Name), Group: newGroup(saved.Group), key: key, relay: relay, path: path, names: map[ID]string{}}
	d.Group.Merge(saved.Statements)
	maps.Copy(d.names, saved.Names)
	return d, nil
}

func parseRelay(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, errors.New("the relay must be an address such as https://relay.example.com")
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "localhost" || ip != nil && ip.IsLoopback())) {
		return nil, errors.New("the relay must use https")
	}
	return u, nil
}

// cleanName keeps a name another device chose from controlling the terminal.
func cleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name)
	runes := []rune(strings.TrimSpace(name))
	return string(runes[:min(len(runes), 64)])
}

// Create starts a group with this machine as its first device. The recovery
// key can add and remove any device; it is returned and kept nowhere.
func Create(relay, name string) (*Device, string, error) {
	_, root, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	signed, err := signAdd(root, key, Statement{Group: idOf(root), Role: Control})
	if err != nil {
		return nil, "", err
	}
	d, err := create(state{Key: key.Seed(), Name: name, Relay: relay, Group: idOf(root), Statements: []Signed{signed}})
	if err != nil {
		return nil, "", err
	}
	return d, strings.ToLower(encoding.EncodeToString(root.Seed())), nil
}

func create(saved state) (*Device, error) {
	path, err := statePath()
	if err != nil {
		return nil, err
	}
	d, err := newDevice(saved, path)
	if err != nil {
		return nil, err
	}
	if _, ok := d.Group.Role(d.ID); !ok {
		return nil, ErrRemoved
	}
	err = lockState(path, func() error {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return errInGroup
		}
		return d.write()
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

func signAdd(by, device ed25519.PrivateKey, st Statement) (Signed, error) {
	st.Op, st.Device, st.By = opAdd, idOf(device), idOf(by)
	signed, err := signStatement(by, st)
	signed.Accepted = sign(device, acceptContext, signed.Statement)
	return signed, err
}

func lockState(path string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	unlock, err := filelock.Lock(file, true)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func (d *Device) write() error {
	d.mu.Lock()
	names := maps.Clone(d.names)
	d.mu.Unlock()
	maps.DeleteFunc(names, func(id ID, _ string) bool { return d.Group.Enrolled(id) || len(d.Group.history(id)) == 0 })
	data, err := json.MarshalIndent(state{Key: d.key.Seed(), Name: d.Name, Relay: d.relay.String(), Group: d.Group.ID(), Statements: d.Group.Statements(false), Names: names}, "", "  ")
	if err != nil {
		return err
	}
	return statefile.Write(d.path, data)
}

// sync takes up what other processes of this device saved and, with save,
// stores what this one learned.
func (d *Device) sync(save bool) error {
	if d.path == "" {
		return nil
	}
	return lockState(d.path, func() error {
		saved, err := readState(d.path)
		if errors.Is(err, fs.ErrNotExist) {
			return ErrRemoved
		}
		if err != nil {
			return err
		}
		if saved.Group != d.Group.ID() || string(saved.Key) != string(d.key.Seed()) {
			return ErrRemoved
		}
		d.Group.Merge(saved.Statements)
		if !save {
			return nil
		}
		d.mu.Lock()
		for id, name := range saved.Names {
			if d.names[id] == "" {
				d.names[id] = name
			}
		}
		d.mu.Unlock()
		return d.write()
	})
}

// learn merges statements from another device or the relay.
func (d *Device) learn(list []Signed) error {
	if !d.Group.Merge(list) {
		return nil
	}
	return d.sync(true)
}

// NameOf returns the name a device gave itself, or a short form of its ID.
func (d *Device) NameOf(id ID) string {
	if id == d.ID {
		return d.Name
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if name := d.names[id]; name != "" {
		return name
	}
	return id.Short()
}

func (d *Device) setNames(names map[ID]string) error {
	changed := false
	d.mu.Lock()
	for id, name := range names {
		if name = cleanName(name); name != "" && d.names[id] != name {
			d.names[id] = name
			changed = changed || !d.Group.Enrolled(id)
		}
	}
	d.mu.Unlock()
	if !changed {
		return nil
	}
	return d.sync(true)
}

// Find resolves a name, or the start of an ID, to one trusted device.
func (d *Device) Find(name string) (ID, error) {
	var found []ID
	for _, id := range d.Group.Devices() {
		if strings.EqualFold(d.NameOf(id), name) || string(id) == name {
			found = append(found, id)
		}
	}
	if len(found) == 0 && len(name) >= 4 {
		for _, id := range d.Group.Devices() {
			if strings.HasPrefix(string(id), strings.ToLower(name)) {
				found = append(found, id)
			}
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no device %q (see 'wingman devices')", name)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%d devices are called %q; use the ID from 'wingman devices'", len(found), name)
}

// Remove takes a device, and everything it added, out of the group. Without
// the recovery key it only works for devices this one added.
func (d *Device) Remove(id ID, recovery string) error {
	if d.Group.Enrolled(id) {
		return fmt.Errorf("a key added this worker; remove %q to remove all of its workers", d.NameOf(d.Group.AddedBy(id)))
	}
	key := d.key
	if recovery != "" {
		seed, err := encoding.DecodeString(strings.ToUpper(strings.TrimSpace(recovery)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return errors.New("invalid recovery key")
		}
		if key = ed25519.NewKeyFromSeed(seed); idOf(key) != d.Group.ID() {
			return errors.New("the recovery key belongs to another group")
		}
	}
	if !d.Group.MayRemove(idOf(key), id) {
		return fmt.Errorf("%s was added by %s; remove it there, or pass the recovery key", d.NameOf(id), d.NameOf(d.Group.AddedBy(id)))
	}
	signed, err := signStatement(key, Statement{Op: opRemove, Group: d.Group.ID(), Device: id, By: idOf(key)})
	if err != nil {
		return err
	}
	return d.learn([]Signed{signed})
}

// Forget deletes this machine's key.
func (d *Device) Forget() error {
	return lockState(d.path, func() error { return os.Remove(d.path) })
}

// NewWorkerKey returns a value for WINGMAN_DEVICE_KEY. Whoever holds it can
// add workers to the group, and nothing else.
func (d *Device) NewWorkerKey(name string, valid time.Duration) (string, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	st := Statement{Group: d.Group.ID(), Role: Enroll}
	if valid > 0 {
		st.Expires = time.Now().Add(valid).Unix()
	}
	signed, err := signAdd(d.key, key, st)
	if err != nil {
		return "", err
	}
	if err := d.learn([]Signed{signed}); err != nil {
		return "", err
	}
	if err := d.setNames(map[ID]string{idOf(key): name}); err != nil {
		return "", err
	}
	chain := d.Group.chain(idOf(key))
	if chain == nil {
		return "", ErrRemoved
	}
	data, err := json.Marshal(state{Key: key.Seed(), Relay: d.relay.String(), Group: d.Group.ID(), Statements: chain})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

// NewWorker makes a device that lasts as long as this process.
func NewWorker(workerKey, name string) (*Device, error) {
	var saved state
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(workerKey))
	if err != nil || json.Unmarshal(data, &saved) != nil || len(saved.Key) != ed25519.SeedSize {
		return nil, errors.New("invalid worker key")
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signed, err := signAdd(ed25519.NewKeyFromSeed(saved.Key), key, Statement{Group: saved.Group, Role: Worker})
	if err != nil {
		return nil, err
	}
	saved.Key, saved.Name, saved.Statements = key.Seed(), name, append(saved.Statements, signed)
	d, err := newDevice(saved, "")
	if err != nil {
		return nil, err
	}
	if _, ok := d.Group.Role(d.ID); !ok {
		return nil, errors.New("the worker key has expired")
	}
	return d, nil
}
