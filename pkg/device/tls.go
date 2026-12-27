package device

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"time"
)

const (
	hostSuffix  = ".device.wingman"
	pairingALPN = "wingman-pair"
)

// certificate only carries the device's key: peers compare keys and ignore the rest.
func certificate(key ed25519.PrivateKey) (tls.Certificate, error) {
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().AddDate(100, 0, 0)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// tlsConfig is for both ends of a circuit. verify must check the peer's key.
func tlsConfig(key ed25519.PrivateKey, protocols []string, verify func(peer ID, state tls.ConnectionState) error) (*tls.Config, error) {
	cert, err := certificate(key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates:           []tls.Certificate{cert},
		MinVersion:             tls.VersionTLS13,
		CurvePreferences:       []tls.CurveID{tls.X25519MLKEM768},
		NextProtos:             protocols,
		ClientAuth:             tls.RequireAnyClientCert,
		InsecureSkipVerify:     true, // VerifyConnection checks the key instead of a CA
		SessionTicketsDisabled: true, // a removed device must not resume
		VerifyConnection: func(state tls.ConnectionState) error {
			peer, err := peerID(state)
			if err != nil {
				return err
			}
			return verify(peer, state)
		},
	}, nil
}

func peerID(state tls.ConnectionState) (ID, error) {
	if len(state.PeerCertificates) != 1 {
		return "", errors.New("the peer must present one device certificate")
	}
	key, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("the peer's certificate has no device key")
	}
	return publicID(key), nil
}
