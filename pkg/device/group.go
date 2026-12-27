package device

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base32"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

// ID is an Ed25519 public key in lower-case base32, short enough for a DNS label.
type ID string

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func idOf(key ed25519.PrivateKey) ID { return publicID(key.Public().(ed25519.PublicKey)) }

func publicID(key ed25519.PublicKey) ID {
	return ID(strings.ToLower(encoding.EncodeToString(key)))
}

func (id ID) publicKey() (ed25519.PublicKey, error) {
	raw, err := encoding.DecodeString(strings.ToUpper(string(id)))
	if err != nil || len(raw) != ed25519.PublicKeySize || publicID(raw) != id {
		return nil, errors.New("invalid device ID")
	}
	return raw, nil
}

// Short is enough of the ID to tell devices apart in a list.
func (id ID) Short() string { return string(id[:min(len(id), 8)]) }

type Role string

const (
	// Control may open connections to other devices and add devices.
	Control Role = "control"
	// Enroll is a key that may only add workers.
	Enroll Role = "enroll"
	// Worker can only be controlled.
	Worker Role = "worker"
)

const (
	opAdd    = "add"
	opRemove = "remove"

	signContext   = "wingman-device-v1 sign\x00"
	acceptContext = "wingman-device-v1 accept\x00"

	maxMembers = 1024
	maxDepth   = 32
)

// Statement adds a device to a group or removes it.
type Statement struct {
	Op      string `json:"op"`
	Group   ID     `json:"group"`
	Device  ID     `json:"device"`
	Role    Role   `json:"role,omitempty"`
	By      ID     `json:"by"`
	Expires int64  `json:"expires,omitempty"` // Unix seconds
}

// Signed carries the exact bytes that were signed. The device accepts its own
// add, so that nobody can take over a device that another one added.
type Signed struct {
	Statement []byte `json:"statement"`
	Signature []byte `json:"signature"`
	Accepted  []byte `json:"accepted,omitempty"`
}

func sign(key ed25519.PrivateKey, context string, data []byte) []byte {
	return ed25519.Sign(key, append([]byte(context), data...))
}

func verify(id ID, context string, data, signature []byte) bool {
	key, err := id.publicKey()
	return err == nil && ed25519.Verify(key, append([]byte(context), data...), signature)
}

func signStatement(by ed25519.PrivateKey, st Statement) (Signed, error) {
	data, err := json.Marshal(st)
	if err != nil {
		return Signed{}, err
	}
	return Signed{Statement: data, Signature: sign(by, signContext, data)}, nil
}

func (s Signed) decode() (Statement, error) {
	var st Statement
	decoder := json.NewDecoder(bytes.NewReader(s.Statement))
	decoder.DisallowUnknownFields() // a field this build does not know may restrict the statement
	if err := decoder.Decode(&st); err != nil {
		return Statement{}, err
	}
	return st, nil
}

type member struct {
	statement Statement
	signed    Signed
}

// Group is a set of statements. Its ID is the key that signs the first device.
// Merging is set union, so the order in which statements arrive has no effect.
type Group struct {
	id ID

	mu sync.RWMutex
	// A device accepts one add. Two different ones prove that it cheats; both
	// are kept, so that every device learns of it.
	adds    map[ID][]member
	removes map[ID]map[ID]Signed // by device, then signer
}

func newGroup(id ID) *Group {
	return &Group{id: id, adds: map[ID][]member{}, removes: map[ID]map[ID]Signed{}}
}

func (g *Group) ID() ID { return g.id }

// Merge adds the valid statements and reports whether any was new.
func (g *Group) Merge(list []Signed) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	changed := false
	// A signer has to be known before what it signed.
	pending := slices.Clone(list)
	for range maxDepth {
		before := len(pending)
		pending = slices.DeleteFunc(pending, func(s Signed) bool {
			known, added := g.acceptLocked(s)
			changed = changed || added
			return known
		})
		if len(pending) == 0 || len(pending) == before {
			break
		}
	}
	return changed
}

// acceptLocked reports whether the statement is settled and whether it was new.
func (g *Group) acceptLocked(s Signed) (known, added bool) {
	st, err := s.decode()
	if err != nil || st.Group != g.id {
		return true, false
	}
	signer := g.adds[st.By]
	if st.By != g.id && len(signer) == 0 {
		return false, false
	}
	switch st.Op {
	case opAdd:
		if st.Role != Control && st.Role != Enroll && st.Role != Worker || st.Device == g.id {
			return true, false
		}
		current := g.adds[st.Device]
		if len(current) == 2 || slices.ContainsFunc(current, func(m member) bool { return m.statement == st }) {
			return true, false
		}
		if len(current) == 0 && len(g.adds) >= maxMembers {
			return true, false
		}
		if !verify(st.By, signContext, s.Statement, s.Signature) || !verify(st.Device, acceptContext, s.Statement, s.Accepted) {
			return true, false
		}
		g.adds[st.Device] = append(current, member{st, s})
		return true, true
	case opRemove:
		if st.Role != "" || st.Expires != 0 {
			return true, false
		}
		if len(g.adds[st.Device]) == 0 {
			return false, false
		}
		if _, ok := g.removes[st.Device][st.By]; ok || !verify(st.By, signContext, s.Statement, s.Signature) {
			return true, false
		}
		if g.removes[st.Device] == nil {
			g.removes[st.Device] = map[ID]Signed{}
		}
		g.removes[st.Device][st.By] = s
		return true, true
	}
	return true, false
}

// Role returns what a device may do now, or false if the group does not trust it.
func (g *Group) Role(id ID) (Role, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	path, ok := g.pathLocked(id)
	if !ok {
		return "", false
	}
	return g.adds[path[0]][0].statement.Role, true
}

// pathLocked walks from a device over who added it up to the group's key.
func (g *Group) pathLocked(id ID) ([]ID, bool) {
	now := time.Now().Unix()
	var path []ID
	var role Role
	for current := id; current != g.id; {
		adds := g.adds[current]
		if len(adds) != 1 || len(path) == maxDepth {
			return nil, false
		}
		st := adds[0].statement
		if st.Expires != 0 && now >= st.Expires {
			return nil, false
		}
		if len(path) == 0 {
			role = st.Role
		} else if st.Role != Control && !(st.Role == Enroll && role == Worker && len(path) == 1) {
			return nil, false
		}
		path = append(path, current)
		current = st.By
	}
	if len(path) == 0 {
		return nil, false
	}
	path = append(path, g.id)
	for i, device := range path[:len(path)-1] {
		for _, senior := range path[i:] {
			if _, removed := g.removes[device][senior]; removed {
				return nil, false
			}
		}
	}
	return path, true
}

// MayRemove reports whether a removal that by signs has an effect on the device.
func (g *Group) MayRemove(by, device ID) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	path, ok := g.pathLocked(device)
	return ok && slices.Contains(path, by)
}

// AddedBy returns the device that added a trusted one.
func (g *Group) AddedBy(id ID) ID {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if adds := g.adds[id]; len(adds) > 0 {
		return adds[0].statement.By
	}
	return ""
}

// Dependents lists the devices that lose their trust with this one.
func (g *Group) Dependents(id ID) []ID {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var ids []ID
	for other := range g.adds {
		if path, ok := g.pathLocked(other); ok && other != id && slices.Contains(path, id) {
			ids = append(ids, other)
		}
	}
	slices.Sort(ids)
	return ids
}

// Devices lists the trusted devices.
func (g *Group) Devices() []ID {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var ids []ID
	for id := range g.adds {
		if _, ok := g.pathLocked(id); ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// Statements returns the set. Without enrolled it leaves out the workers that
// a key added by itself, which only matter while they are online.
func (g *Group) Statements(enrolled bool) []Signed {
	g.mu.RLock()
	defer g.mu.RUnlock()
	list := []Signed{}
	for id, adds := range g.adds {
		if !enrolled && g.enrolledLocked(id) {
			continue
		}
		for _, m := range adds {
			list = append(list, m.signed)
		}
		for _, s := range g.removes[id] {
			list = append(list, s)
		}
	}
	return list
}

// chain returns the adds that lead to a device.
func (g *Group) chain(id ID) []Signed {
	g.mu.RLock()
	defer g.mu.RUnlock()
	path, ok := g.pathLocked(id)
	if !ok {
		return nil
	}
	var list []Signed
	for _, device := range path[:len(path)-1] {
		list = append(list, g.adds[device][0].signed)
	}
	return list
}

// history returns what decides whether a device is trusted.
func (g *Group) history(id ID) []Signed {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var list []Signed
	for range maxDepth {
		if len(g.adds[id]) == 0 {
			break
		}
		for _, m := range g.adds[id] {
			list = append(list, m.signed)
		}
		for _, s := range g.removes[id] {
			list = append(list, s)
		}
		id = g.adds[id][0].statement.By
	}
	return list
}

// Enrolled reports whether a worker key added the device.
func (g *Group) Enrolled(id ID) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.enrolledLocked(id)
}

func (g *Group) enrolledLocked(id ID) bool {
	adds := g.adds[id]
	if len(adds) == 0 {
		return false
	}
	signer := g.adds[adds[0].statement.By]
	return len(signer) > 0 && signer[0].statement.Role == Enroll
}

// forgetEnrolled drops the enrolled workers that keep does not name.
func (g *Group) forgetEnrolled(keep func(ID) bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for id := range g.adds {
		if g.enrolledLocked(id) && !keep(id) {
			delete(g.adds, id)
			delete(g.removes, id)
		}
	}
}
