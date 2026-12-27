# How Wingman reaches your other computers

This is the design. [docs/devices.md](docs/devices.md) describes how to use it.

Every Wingman (desktop, terminal, container) is a **device** with its own key.
Devices that share a password form a **group**; the UI calls them environments.
They meet at a **relay**, which passes on encrypted bytes and cannot read,
change or join anything.

```
 office PC                      relay                       home PC / container
 ┌────────────────┐      ┌────────────────┐      ┌────────────────┐
 │ window, TUI    │ wss  │ splices two    │  wss │ Wingman host   │
 │ device client  ├─────►│ outbound       │◄─────┤ sessions,      │
 │                │      │ sockets        │      │ agents, files  │
 └───────┬────────┘      └────────────────┘      └───────┬────────┘
         └──────── TLS 1.3 between device keys ──────────┘
```

| Layer | What | Where | Trusted for |
| --- | --- | --- | --- |
| Session | the AHP and REST surface that a local window uses | `server` | — |
| Device | TLS 1.3, both sides pinned to device keys | `pkg/device` | secrecy, integrity, identity |
| Path | the relay | `pkg/device/relay.go` | nothing but delivery |

A session always runs on the host of the computer it belongs to. Everything else
is a client of that host, local or not, so there is one copy of the truth and
nothing to synchronize.

## Trust

### Keys

- **Device key**: Ed25519, made on the device, never leaves it. The device ID is
  the public key in base32 (52 characters, so it fits a DNS label).
- **Password**: 104 random bits and a 16-bit checksum, as six groups of four
  letters. Wingman makes it, because the relay sees the group's public key and
  could test guesses at a chosen one. The checksum finds typing mistakes, which
  would otherwise lead to an empty group.
- **Group key**: Ed25519, from a hash of the password. Its public half *is* the
  group ID. No device stores the password or this key; whatever needs them asks.

### Statements

Membership is a set of signed statements, nothing else:

```json
{"op":"add","group":"<id>","device":"<id>","role":"control","by":"<id>","expires":1790000000}
{"op":"remove","group":"<id>","device":"<id>","by":"<id>"}
```

The signature covers a fixed prefix and the exact bytes sent, so nothing
depends on canonical JSON. A statement with an unknown field is refused, since
the field may restrict it. An `add` carries two signatures: the signer's, and
the new device's own, which accepts that signer.

| Role | May |
| --- | --- |
| `control` | use other devices, and be used by them |
| `client` | use other devices, and not be used |
| `enroll` | add workers, and nothing else (the key for containers) |
| `worker` | be used |

The group key signs every `add` except those of workers, which an `enroll` key
signs. A device is trusted if it has one `add`, its signer may sign it, and
neither the group key nor the device itself removed it. A device that accepts
two different `add`s cheats and is out. Without the second signature a leaked
worker key could spoil a computer by adding it again.

What follows from this rule:

- With the password you add and remove any device. Without it a device can only
  remove itself, so a stolen computer cannot take out the others.
- A removed device needs a new key and the password to come back.
- Merging is set union. With no versions and no order, the relay can neither
  fork nor roll back membership. It can only withhold statements.
- Devices exchange statements on every connection, so one honest path is enough.

`control` is one role on purpose. Whoever can prompt an agent and approve its
commands has a shell as that user, so finer roles would promise a boundary that
is not there.

## Protocol

### Device to relay

One WebSocket, `GET /connect`, JSON messages. It is authenticated so strangers
cannot see a group or knock a device off it, not for secrecy.

| Direction | Message | |
| --- | --- | --- |
| relay → device | `challenge {nonce}` | |
| device → relay | `hello {group, device, listen, statements, signature}` | signs the nonce, `listen` and the relay's host, which stops replay to another relay; only a listening device can be dialled |
| relay → device | `peers {online, statements}` | verified by the device, never believed |
| device → relay | `learn {statements}` | passed on to the group |
| device → relay | `dial {device}` | answered with `circuit {id}` or an error |
| relay → device | `incoming {circuit}` | to the dialled device |

A device that was removed gets the signed statements that say so. It does not
stop on the relay's word alone.

Both devices then open `GET /circuit/{id}` (random 128 bits, one use, ten
seconds) and the relay copies binary frames between them. Each circuit is its
own socket, so there is no multiplexer to write, one busy stream does not stall
another, and a slow reader holds back the sender instead of filling the relay.

The relay serves any group and needs **no setting, no secret and no database**:
a restart loses nothing. It verifies statements to keep strangers out of a group
and limits groups, connections, circuits and message sizes.

### Device to device

TLS 1.3 from Go's standard library inside the circuit:

- self-signed certificates that carry only the device key; names, CAs and dates
  are ignored
- the client requires the exact key it dialled; the host requires a trusted
  `control` or `client` device
- key exchange `X25519MLKEM768` only, so traffic recorded today stays closed to
  a later quantum computer
- no session tickets, so a removal counts from the next connection; the host
  also closes connections of a device the moment it learns of its removal

HTTP runs inside: HTTP/2 puts all REST calls on one circuit, and each WebSocket
gets a circuit of its own. `https://<device id>.device.wingman/` addresses a
device, so one `http.Transport` reaches them all.

`/device` swaps statements and names, which the relay therefore never learns.
The rest is what a local window uses: `/ahp`, `/content`, `/api/workspace` and
`/api/v2/`, plus `/api/computer` with the platform, the agents and the folders to
choose from. The web UI itself, browser control and "reveal" are not served.
`LocalHostOnly` and the host's token do not apply here; the TLS identity replaces
them.

### Joining

Joining derives the group key from the password, makes a device key, signs its
own `add` with the group key and forgets both secrets. The relay passes the
`add` on, so no other device has to be online. Nothing is saved unless this
works. `~/.wingman/device.json` then holds the key and the statements. Every
Wingman process on the computer follows that file, and one of them at a time
accepts the others.

A container gets `WINGMAN_DEVICE_KEY`: relay address, a private key with only the
`enroll` role, and its statements. It makes its own device key at start and
signs its own `add`, which is kept only while it is online. It can never control
anything, and a leaked key only lets someone show up as another worker.

## The two clients

**Desktop.** The window's files come from this computer; only data comes from the
other one, through the local server. A project there is `device:<id>:<folder>`.
The proxy checks the page's origin, sends no cookies or credentials on, and lets
only a list of headers back, so that a hostile container can neither set a
cookie nor run a page on the window's origin (`CSP: sandbox`, `nosniff`).

**Terminal.** `pkg/code/remote` is a `code.Agent` whose sessions are on another
host. It mirrors the session and its chat, sends messages through the host's
queue and turns the changing state back into a stream. A lost connection is
made again; a message whose answer was lost is sent again under its ID, which the
host runs once. The files are not here, so its workspace is empty and the UI
hides what needs one.

## What an attacker gets

| Attacker | Gets | Does not get |
| --- | --- | --- |
| Relay, or whoever breaks into it | IP addresses, device keys, who talks to whom, when, how much; can refuse service | content, names, control, membership |
| Container with a hostile agent | what is in the container, its worker key included; can send bad data to a computer that opens it | any other device |
| Someone with the password | everything: join, use and remove devices | — so no device stores it; a new password is the only remedy |
| Stolen computer | every host it can reach, until removed | adding or removing others, or joining again |
| Another group on the same relay | a share of its capacity | which other groups exist |

Risks that stay:

- **A withheld removal.** A hostile relay working with a stolen device can hide
  the removal from a host it alone connects. Removing therefore names the hosts
  that confirmed it over the encrypted channel.
- **An open relay.** Anyone who knows the address can use it for a group of their
  own. That costs bandwidth, not secrecy.
- **Agents on a computer that joined.** An agent with an unrestricted shell could
  read the device key and reach your other computers. `device.json` is hidden
  from Wingman's file tools and from its sandbox when that hides credentials, and
  reading it needs approval, but external agents have their own rules.

## Left out

- **Tailscale/tsnet**: solves the path, but adds a large dependency and an
  account or Headscale, and membership is still up to its server unless
  tailnet lock is on.
- **Noise, libp2p, own framing**: more code and dependencies for what TLS in the
  standard library does, with post-quantum key exchange included.
- **Invitation links and a recovery key**: the first version. Safer in that no
  secret opens the whole group, but too much to understand and to do.
- **The password as the only key**: simpler still, but a leaked container would
  own the home PC and nothing could be removed alone.
- **The relay serving the web UI**: whoever serves the JavaScript can read
  everything, so an untrusted relay cannot offer a browser client.
- **ACP to the other computer**: a second way to run a remote agent, whose
  sessions no other window would see and that a lost connection would end.

Possible later: direct connections in a local network, the OS key store, and a
lock on session journals that works between processes. Until then a session that
the terminal runs locally is listed elsewhere as saved, not live.
