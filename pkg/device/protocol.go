package device

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"time"

	"github.com/coder/websocket"
)

// The messages on a device's connection to the relay.
const (
	typeChallenge = "challenge" // relay: Nonce
	typeHello     = "hello"     // device: Group, Device, Listen, Statements, Signature
	typePeers     = "peers"     // relay: Online, Statements
	typeLearn     = "learn"     // device: Statements
	typeDial      = "dial"      // device: Ref, Device
	typeCircuit   = "circuit"   // relay: Ref, and Circuit or Error
	typeIncoming  = "incoming"  // relay: Circuit
	typePairing   = "pairing"   // device: Circuit; the relay repeats it once it is open
)

type message struct {
	Type       string   `json:"type"`
	Nonce      []byte   `json:"nonce,omitempty"`
	Group      ID       `json:"group,omitempty"`
	Device     ID       `json:"device,omitempty"`
	Listen     bool     `json:"listen,omitempty"`
	Statements []Signed `json:"statements,omitempty"`
	Signature  []byte   `json:"signature,omitempty"`
	Online     []ID     `json:"online,omitempty"`
	Ref        string   `json:"ref,omitempty"`
	Circuit    string   `json:"circuit,omitempty"`
	Error      string   `json:"error,omitempty"`
}

const (
	connectPath = "/connect"
	circuitPath = "/circuit/"
	pairPath    = "/pair/"

	helloContext = "wingman-relay-v1\x00"

	maxMessage   = 1 << 20
	replyTimeout = 10 * time.Second
	pingInterval = 25 * time.Second
	pingTimeout  = 15 * time.Second
)

// helloData binds a login to one relay, so that another cannot replay it.
func helloData(relay string, listen bool, nonce []byte) []byte {
	mode := "dial\x00"
	if listen {
		mode = "listen\x00"
	}
	return append([]byte(relay+"\x00"+mode), nonce...)
}

func randomID() string {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return hex.EncodeToString(id)
}

// circuitConn gives a circuit's WebSocket deadlines that only interrupt.
// net/http hijacks a connection by expiring a read, which closes a NetConn.
func circuitConn(ws *websocket.Conn) net.Conn {
	ws.SetReadLimit(maxMessage)
	conn := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	inner, outer := net.Pipe()
	stop := func() {
		_ = inner.Close()
		_ = conn.Close()
	}
	go func() { _, _ = io.Copy(conn, inner); stop() }()
	go func() { _, _ = io.Copy(inner, conn); stop() }()
	return outer
}
