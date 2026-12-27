package device

import (
	"crypto/ed25519"
	"encoding/json"
	"math/rand/v2"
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

func TestGroupTrustFollowsWhoAddedWhom(t *testing.T) {
	root, home, office, laptop, rogue, workers, box := newSigner(t), newSigner(t), newSigner(t), newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	list := []Signed{
		root.add(t, g, home, Control, 0),
		home.add(t, g, office, Control, 0),
		home.add(t, g, laptop, Control, 0),
		laptop.add(t, g, rogue, Control, 0),
		office.add(t, g, workers, Enroll, 0),
		workers.add(t, g, box, Worker, 0),
	}
	group := newGroup(g)
	group.Merge(list)
	wantRoles(t, group, map[ID]Role{home.id: Control, office.id: Control, laptop.id: Control, rogue.id: Control, workers.id: Enroll, box.id: Worker, root.id: ""})

	// The stolen laptop turns on everyone; only its own additions follow it.
	attack := []Signed{laptop.remove(t, g, home), laptop.remove(t, g, office), rogue.remove(t, g, laptop), rogue.remove(t, g, home)}
	group.Merge(attack)
	wantRoles(t, group, map[ID]Role{home.id: Control, office.id: Control, laptop.id: Control})

	removal := home.remove(t, g, laptop)
	late := newSigner(t)
	group.Merge([]Signed{removal, laptop.add(t, g, late, Control, 0)})
	want := map[ID]Role{home.id: Control, office.id: Control, laptop.id: "", rogue.id: "", late.id: "", workers.id: Enroll, box.id: Worker}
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

	group.Merge([]Signed{root.remove(t, g, home)})
	wantRoles(t, group, map[ID]Role{home.id: "", office.id: "", workers.id: "", box.id: ""})
}

func TestGroupRefusesForgedStatements(t *testing.T) {
	root, home, stranger, workers := newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.Merge([]Signed{root.add(t, g, home, Control, 0), home.add(t, g, workers, Enroll, 0)})

	edited := home.add(t, g, stranger, Worker, 0)
	st, _ := edited.decode()
	st.Role = Control
	edited.Statement, _ = json.Marshal(st)
	unaccepted := home.add(t, g, stranger, Control, 0)
	unaccepted.Accepted = nil
	swapped := home.add(t, g, stranger, Control, 0)
	swapped.Accepted = swapped.Signature
	unknown := home.add(t, g, stranger, Control, 0)
	unknown.Statement = append(unknown.Statement[:len(unknown.Statement)-1], []byte(`,"limit":"read"}`)...)
	unknown.Signature, unknown.Accepted = sign(home.key, signContext, unknown.Statement), sign(stranger.key, acceptContext, unknown.Statement)
	for name, s := range map[string]Signed{
		"edited":                     edited,
		"not accepted":               unaccepted,
		"swapped":                    swapped,
		"unknown field":              unknown,
		"by a stranger":              stranger.add(t, g, stranger, Control, 0),
		"other group":                home.add(t, stranger.id, stranger, Control, 0),
		"by a worker key as control": workers.add(t, g, stranger, Control, 0),
		"expired":                    home.add(t, g, stranger, Control, time.Now().Add(-time.Second).Unix()),
	} {
		fresh := newGroup(g)
		fresh.Merge(append(group.Statements(true), s))
		if role, ok := fresh.Role(stranger.id); ok {
			t.Errorf("%s: trusted as %q", name, role)
		}
	}
}

// Without its acceptance, a sibling could take over a device and then remove it.
func TestDeviceHasOneParent(t *testing.T) {
	root, home, office, laptop := newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.Merge([]Signed{root.add(t, g, home, Control, 0), home.add(t, g, office, Control, 0), home.add(t, g, laptop, Control, 0)})

	adoption := laptop.add(t, g, office, Control, 0)
	adoption.Accepted = sign(laptop.key, acceptContext, adoption.Statement)
	group.Merge([]Signed{adoption, laptop.remove(t, g, office)})
	wantRoles(t, group, map[ID]Role{office.id: Control})

	// A device that accepts twice cheats and is out, everywhere.
	group.Merge([]Signed{office.add(t, g, laptop, Control, 0)})
	wantRoles(t, group, map[ID]Role{laptop.id: "", office.id: Control, home.id: Control})
	again := newGroup(g)
	again.Merge(group.Statements(true))
	wantRoles(t, again, map[ID]Role{laptop.id: ""})
}

func TestGroupIgnoresCycles(t *testing.T) {
	root, a, b := newSigner(t), newSigner(t), newSigner(t)
	g := root.id
	group := newGroup(g)
	group.adds[a.id] = []member{{statement: Statement{Op: opAdd, Group: g, Device: a.id, Role: Control, By: b.id}}}
	group.adds[b.id] = []member{{statement: Statement{Op: opAdd, Group: g, Device: b.id, Role: Control, By: a.id}}}
	wantRoles(t, group, map[ID]Role{a.id: "", b.id: ""})
}
