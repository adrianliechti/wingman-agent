package device

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"time"
)

const secretSize = 16

// pairMessage is one step of adding a device: the new device proves that it
// has the link, the inviter offers an add, the new device accepts it, and the
// inviter answers with the group.
type pairMessage struct {
	Secret     []byte   `json:"secret,omitempty"`
	Name       string   `json:"name,omitempty"`
	Group      ID       `json:"group,omitempty"`
	Statement  []byte   `json:"statement,omitempty"`
	Accepted   []byte   `json:"accepted,omitempty"`
	Statements []Signed `json:"statements,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// Invite waits for one new device.
type Invite struct {
	Link string

	device   *Device
	secret   []byte
	circuits chan string
	session  *session
}

// pairingPoint is where both sides meet at the relay, which never sees the secret.
func pairingPoint(secret []byte) string {
	sum := sha256.Sum256(append([]byte("wingman-pair-v1\x00"), secret...))
	return hex.EncodeToString(sum[:16])
}

// Invite opens a pairing point at the relay until ctx ends.
func (d *Device) Invite(ctx context.Context) (*Invite, error) {
	if role, _ := d.Group.Role(d.ID); role != Control {
		return nil, errors.New("this device may not add others")
	}
	secret := make([]byte, secretSize)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	i := &Invite{device: d, secret: secret, circuits: make(chan string, 8)}
	s, err := d.connect(ctx, false, func(circuit string) {
		select {
		case i.circuits <- circuit:
		default:
		}
	})
	if err != nil {
		return nil, err
	}
	if _, err := s.request(ctx, message{Type: typePairing, Circuit: pairingPoint(secret)}); err != nil {
		s.cancel(nil)
		return nil, err
	}
	i.session = s
	key := d.key.Public().(ed25519.PublicKey)
	i.Link = d.relay.String() + "/#" + base64.RawURLEncoding.EncodeToString(slices.Concat(key, secret))
	return i, nil
}

// Wait returns the device that used the invitation, which is then spent.
func (i *Invite) Wait() (ID, error) {
	defer i.session.cancel(nil)
	for {
		select {
		case <-i.session.ctx.Done():
			return "", context.Cause(i.session.ctx)
		case circuit := <-i.circuits:
			id, err := i.admit(circuit)
			if err == nil {
				return id, i.session.send(i.session.ctx, message{Type: typeLearn, Statements: i.device.Group.Statements(false)})
			}
		}
	}
}

func (i *Invite) admit(circuit string) (ID, error) {
	d := i.device
	conn, err := d.openCircuit(i.session.ctx, circuitPath+circuit)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	var peer ID
	config, err := tlsConfig(d.key, []string{pairingALPN}, func(id ID, state tls.ConnectionState) error {
		if state.NegotiatedProtocol != pairingALPN {
			return errors.New("not a pairing connection")
		}
		peer = id
		return nil
	})
	if err != nil {
		return "", err
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	secure := tls.Server(conn, config)
	receive, send := pairStream(secure)
	hello, err := receive()
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare(hello.Secret, i.secret) != 1 {
		return "", send(pairMessage{Error: "the link is not valid"})
	}
	signed, err := signStatement(d.key, Statement{Op: opAdd, Group: d.Group.ID(), Device: peer, Role: Control, By: d.ID})
	if err != nil {
		return "", err
	}
	if err := send(pairMessage{Group: d.Group.ID(), Name: d.Name, Statement: signed.Statement}); err != nil {
		return "", err
	}
	answer, err := receive()
	if err != nil {
		return "", err
	}
	signed.Accepted = answer.Accepted
	if err := d.learn([]Signed{signed}); err != nil {
		return "", err
	}
	if role, _ := d.Group.Role(peer); role != Control {
		return "", errors.New("the device did not accept")
	}
	if err := d.setNames(map[ID]string{peer: hello.Name}); err != nil {
		return "", err
	}
	// The device is added from here on, also if the last message gets lost.
	_ = send(pairMessage{Statements: d.Group.Statements(false)})
	_ = secure.CloseWrite()
	_, _ = receive()
	return peer, nil
}

func pairStream(conn net.Conn) (receive func() (pairMessage, error), send func(pairMessage) error) {
	decoder, encoder := json.NewDecoder(io.LimitReader(conn, 2*maxMessage)), json.NewEncoder(conn)
	return func() (pairMessage, error) {
		var m pairMessage
		err := decoder.Decode(&m)
		if err == nil && m.Error != "" {
			err = errors.New(cleanName(m.Error))
		}
		return m, err
	}, func(m pairMessage) error { return encoder.Encode(m) }
}

// Join adds this machine to the group of the device that made the link.
func Join(ctx context.Context, link, name string) (*Device, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, errors.New("invalid invitation link")
	}
	data, err := base64.RawURLEncoding.DecodeString(u.Fragment)
	if err != nil || len(data) != ed25519.PublicKeySize+secretSize {
		return nil, errors.New("invalid invitation link")
	}
	u.Fragment = ""
	if _, err := Open(); !errors.Is(err, ErrNoGroup) {
		return nil, errInGroup
	}
	inviter, secret := publicID(data[:ed25519.PublicKeySize]), data[ed25519.PublicKeySize:]
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	d, err := newDevice(state{Key: key.Seed(), Name: name, Relay: u.String()}, "")
	if err != nil {
		return nil, err
	}
	conn, err := d.openCircuit(ctx, pairPath+pairingPoint(secret))
	if err != nil {
		return nil, fmt.Errorf("the invitation has expired, was used, or its device is offline: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	config, err := tlsConfig(key, []string{pairingALPN}, func(peer ID, state tls.ConnectionState) error {
		if peer != inviter || state.NegotiatedProtocol != pairingALPN {
			return errors.New("the link's device did not answer")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	secure := tls.Client(conn, config)
	if err := secure.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	receive, send := pairStream(secure)
	if err := send(pairMessage{Secret: secret, Name: name}); err != nil {
		return nil, err
	}
	offer, err := receive()
	if err != nil {
		return nil, err
	}
	want := Statement{Op: opAdd, Group: offer.Group, Device: d.ID, Role: Control, By: inviter}
	if st, err := (Signed{Statement: offer.Statement}).decode(); err != nil || st != want {
		return nil, errors.New("the inviting device offered something else")
	}
	if err := send(pairMessage{Accepted: sign(key, acceptContext, offer.Statement)}); err != nil {
		return nil, err
	}
	answer, err := receive()
	if err != nil {
		return nil, err
	}
	return create(state{Key: key.Seed(), Name: name, Relay: u.String(), Group: offer.Group, Statements: answer.Statements, Names: map[ID]string{inviter: cleanName(offer.Name)}})
}
