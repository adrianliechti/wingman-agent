package device

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

type signer struct {
	key ed25519.PrivateKey
	id  ID
}

func newSigner(t *testing.T) signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return signer{key, idOf(key)}
}

func (s signer) add(t *testing.T, group ID, device signer, role Role, expires int64) Signed {
	t.Helper()
	signed, err := signAdd(s.key, device.key, Statement{Group: group, Role: role, Expires: expires})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (s signer) remove(t *testing.T, group ID, device signer) Signed {
	t.Helper()
	signed, err := signStatement(s.key, Statement{Op: opRemove, Group: group, Device: device.id, By: s.id})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func wantRoles(t *testing.T, g *Group, want map[ID]Role) {
	t.Helper()
	for id, role := range want {
		if got, _ := g.Role(id); got != role {
			t.Errorf("%s: role %q, want %q", id.Short(), got, role)
		}
	}
}

func TestGroupTrustsWhatThePasswordSigned(t *testing.T) {
	root, home, office, laptop, workers, box := newSigner(t), newSigner(t), newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.Merge([]Signed{
		workers.add(t, g, box, Worker, 0), // before its signer
		root.add(t, g, home, Control, 0),
		root.add(t, g, office, Control, 0),
		root.add(t, g, laptop, ClientOnly, 0),
		root.add(t, g, workers, Enroll, 0),
	})
	wantRoles(t, group, map[ID]Role{home.id: Control, office.id: Control, laptop.id: ClientOnly, workers.id: Enroll, box.id: Worker, root.id: ""})

	// A stolen device can take out nobody but itself.
	group.Merge([]Signed{office.remove(t, g, home), office.remove(t, g, workers), workers.remove(t, g, home)})
	wantRoles(t, group, map[ID]Role{home.id: Control, workers.id: Enroll, box.id: Worker})

	group.Merge([]Signed{root.remove(t, g, office), laptop.remove(t, g, laptop), root.remove(t, g, workers)})
	want := map[ID]Role{home.id: Control, office.id: "", laptop.id: "", workers.id: "", box.id: ""}
	wantRoles(t, group, want)

	all := group.Statements(true)
	for range 20 {
		rand.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		again := newGroup(g)
		for _, s := range all {
			again.Merge([]Signed{s})
		}
		again.Merge(all)
		wantRoles(t, again, want)
	}
}

func TestGroupRefusesForgedStatements(t *testing.T) {
	root, home, stranger, workers := newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.Merge([]Signed{root.add(t, g, home, Control, 0), root.add(t, g, workers, Enroll, 0)})

	edited := root.add(t, g, stranger, Worker, 0)
	st, _ := edited.decode()
	st.Role = Control
	edited.Statement, _ = json.Marshal(st)
	unaccepted := root.add(t, g, stranger, Control, 0)
	unaccepted.Accepted = nil
	swapped := root.add(t, g, stranger, Control, 0)
	swapped.Accepted = swapped.Signature
	unknown := root.add(t, g, stranger, Control, 0)
	unknown.Statement = append(unknown.Statement[:len(unknown.Statement)-1], []byte(`,"limit":"read"}`)...)
	unknown.Signature, unknown.Accepted = sign(root.key, signContext, unknown.Statement), sign(stranger.key, acceptContext, unknown.Statement)
	for name, s := range map[string]Signed{
		"edited":                     edited,
		"not accepted":               unaccepted,
		"swapped":                    swapped,
		"unknown field":              unknown,
		"by a stranger":              stranger.add(t, g, stranger, Control, 0),
		"other group":                root.add(t, stranger.id, stranger, Control, 0),
		"by another computer":        home.add(t, g, stranger, Control, 0),
		"worker by a computer":       home.add(t, g, stranger, Worker, 0),
		"worker by the password":     root.add(t, g, stranger, Worker, 0),
		"by a worker key as control": workers.add(t, g, stranger, Control, 0),
		"expired":                    root.add(t, g, stranger, Control, time.Now().Add(-time.Second).Unix()),
	} {
		fresh := newGroup(g)
		fresh.Merge(append(group.Statements(true), s))
		if role, ok := fresh.Role(stranger.id); ok {
			t.Errorf("%s: trusted as %q", name, role)
		}
	}
}

// Without the device's acceptance, a worker key could spoil a computer.
func TestDeviceIsAddedOnce(t *testing.T) {
	root, home, workers, box := newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.Merge([]Signed{root.add(t, g, home, Control, 0), root.add(t, g, workers, Enroll, 0), workers.add(t, g, box, Worker, 0)})

	adoption := workers.add(t, g, home, Worker, 0)
	adoption.Accepted = sign(workers.key, acceptContext, adoption.Statement)
	group.Merge([]Signed{adoption})
	wantRoles(t, group, map[ID]Role{home.id: Control})

	// A device that accepts twice cheats and is out, everywhere.
	group.Merge([]Signed{workers.add(t, g, box, Worker, 1)})
	wantRoles(t, group, map[ID]Role{box.id: "", home.id: Control})
	again := newGroup(g)
	again.Merge(group.Statements(true))
	wantRoles(t, again, map[ID]Role{box.id: ""})
}

func TestWorkersLeaveRoomForComputers(t *testing.T) {
	root, workers, home := newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.Merge([]Signed{root.add(t, g, workers, Enroll, 0)})
	for range maxMembers/2 + 1 {
		group.Merge([]Signed{workers.add(t, g, newSigner(t), Worker, 0)})
	}
	if n := len(group.Devices()); n != maxMembers/2 {
		t.Fatalf("%d devices", n)
	}
	group.Merge([]Signed{root.add(t, g, home, Control, 0)})
	wantRoles(t, group, map[ID]Role{home.id: Control})
}

// Everyone has to read the whole set in one message.
func TestStatementsStaySmall(t *testing.T) {
	root, workers := newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.Merge([]Signed{root.add(t, g, workers, Enroll, 0)})
	removal := workers.remove(t, g, workers)
	padded := append(slices.Clone(removal.Statement), bytes.Repeat([]byte(" "), 1<<19)...)
	if group.Merge([]Signed{{Statement: padded, Signature: sign(workers.key, signContext, padded)}}) {
		t.Fatal("took a padded statement")
	}
	removal.Accepted = make([]byte, 1<<19)
	group.Merge([]Signed{removal})
	wantRoles(t, group, map[ID]Role{workers.id: ""})
	if data, err := json.Marshal(group.Statements(true)); err != nil || len(data) > 4096 {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
}

func TestRemovedComputerStaysRemovedAsAWorker(t *testing.T) {
	root, workers, laptop := newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	added := root.add(t, g, laptop, Control, 0)
	group.Merge([]Signed{root.add(t, g, workers, Enroll, 0), workers.add(t, g, laptop, Worker, 0)})
	group.Merge([]Signed{added, root.remove(t, g, laptop)})
	group.forgetEnrolled(func(ID) bool { return false })
	group.Merge([]Signed{added})
	wantRoles(t, group, map[ID]Role{laptop.id: ""})
}
