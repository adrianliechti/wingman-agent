package device

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
)

const (
	passwordSize = 13 // 104 random bits: the relay sees the group's public key and could try guesses
	checkSize    = 2
)

var errPassword = errors.New("this is not a password from 'wingman relay password'; check for a typing mistake")

// NewPassword returns the secret that the devices of one group share. The
// group's key follows from it.
func NewPassword() string {
	secret := make([]byte, passwordSize)
	_, _ = rand.Read(secret)
	text := strings.ToLower(encoding.EncodeToString(append(secret, passwordCheck(secret)...)))
	var parts []string
	for ; text != ""; text = text[4:] {
		parts = append(parts, text[:4])
	}
	return strings.Join(parts, "-")
}

// passwordCheck finds typing mistakes, which would otherwise lead to an empty group.
func passwordCheck(secret []byte) []byte {
	sum := sha256.Sum256(append([]byte("wingman-password-check-v1\x00"), secret...))
	return sum[:checkSize]
}

func groupKey(password string) (ed25519.PrivateKey, error) {
	text := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(password)))
	data, err := encoding.DecodeString(text)
	if err != nil || len(text) != encoding.EncodedLen(passwordSize+checkSize) || !bytes.Equal(data[passwordSize:], passwordCheck(data[:passwordSize])) {
		return nil, errPassword
	}
	seed := sha256.Sum256(append([]byte("wingman-group-key-v1\x00"), data[:passwordSize]...))
	return ed25519.NewKeyFromSeed(seed[:]), nil
}

// Join adds this machine to the password's group as Control or ClientOnly.
// It keeps the password nowhere, so a stolen device cannot add others.
func Join(ctx context.Context, relay, password, name string, role Role) (*Device, error) {
	if !role.controls() {
		return nil, errors.New("a computer joins as control or client")
	}
	root, err := groupKey(password)
	if err != nil {
		return nil, err
	}
	if err := makeWay(); err != nil {
		return nil, err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signed, err := signAdd(root, key, Statement{Group: idOf(root), Role: role})
	if err != nil {
		return nil, err
	}
	saved := state{Key: key.Seed(), Name: name, Relay: relay, Group: idOf(root), Statements: []Signed{signed}}
	d, err := newDevice(saved, "")
	if err != nil {
		return nil, err
	}
	// Nothing is saved unless the relay works. It also hands out the other devices.
	s, err := d.connect(ctx, false, nil)
	if err != nil {
		return nil, err
	}
	s.cancel(nil)
	saved.Statements = d.Group.Statements(false)
	return create(saved)
}

// makeWay deletes the key of a machine that was removed, so that it can join again.
func makeWay() error {
	old, err := Open()
	if errors.Is(err, ErrNoGroup) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, ok := old.Group.Role(old.ID); ok {
		return errInGroup
	}
	return old.Forget()
}
