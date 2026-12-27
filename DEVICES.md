# Devices: control Wingman on one machine from another

Design and plan. Step 1 of the [order of work](#order-of-work) is built;
[docs/devices.md](docs/devices.md) describes how to use it.

Every Wingman (desktop, CLI, container) is a **device** with its own key.
Devices that share a password form a **group**. They meet at a **relay**, which passes on
encrypted bytes and cannot read, change or join anything.

```
 office PC                      relay                       home PC / container
 ┌────────────────┐      ┌────────────────┐      ┌────────────────┐
 │ UI, TUI        │ wss  │ splices two    │  wss │ Wingman host   │
 │ device client  ├─────►│ outbound       │◄─────┤ AHP + REST     │
 │                │      │ sockets        │      │ agents, files  │
 └───────┬────────┘      └────────────────┘      └───────┬────────┘
         └──────── TLS 1.3 between device keys ──────────┘
```

Three layers, each replaceable without touching the others:

| Layer | What | Trusted for |
| --- | --- | --- |
| Session | the existing AHP and REST surface of `server.Host` | — |
| Device | TLS 1.3, both sides pinned to device keys | secrecy, integrity, identity |
| Path | relay today; LAN or QUIC later | nothing but delivery |

## Trust

### Keys

- **Device key**: Ed25519, made on the device, never leaves it. The device ID is
  the public key in base32 (52 characters, so it fits a DNS label).
- **Password**: 104 random bits and a 16-bit checksum, as six groups of four
  letters. Everyone who has it is in the group. Wingman makes it, because the
  relay sees the group's public key and could test guesses at a chosen one. The
  checksum finds typing mistakes, which would otherwise lead to an empty group.
- **Group key**: Ed25519, from a hash of the password. Its public half *is* the
  group ID. No device stores the password or this key; a command that needs
  them asks.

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
| `enroll` | add workers, and nothing else (a worker key) |
| `worker` | be used |

The group key signs every `add` except those of workers, which a worker key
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

Names and platforms are not in statements. Devices tell each other over the
encrypted channel, so the relay never learns them.

`control` is one role on purpose. Whoever can prompt an agent and approve its
commands has a shell as that user, so finer roles would promise a boundary that
is not there. A `client` accepts no connection, and a `control` device only while
`wingman host` runs on it.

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

### Device to device

TLS 1.3 from Go's standard library inside the circuit:

- self-signed certificates that carry only the device key; X.509 names, CAs and
  dates are ignored
- the client requires the exact key it dialled; the host requires a trusted
  `control` or `client` device; both check in `VerifyConnection`
- key exchange `X25519MLKEM768` only, so traffic recorded today stays closed to
  a later quantum computer
- no session tickets, so a removal counts from the next connection; the host
  also closes connections of a device the moment it learns of its removal

HTTP runs inside, unchanged: HTTP/2 puts all REST calls on one circuit, and each
AHP WebSocket gets a circuit of its own. A client addresses
`https://<device id>.device.wingman/`, so one `http.Transport` reaches every device.

The host serves `/device` (names and statements) and `/ahp`; `/api/`, `/content`
and `/preview` follow with step 2. It does not serve the web UI, `/__wingman/`
or browser control. `LocalHostOnly` does not apply here; the TLS identity
replaces it, and the loopback listener keeps it.

### Joining

`wingman relay join URL` asks for the password, derives the group key, makes a
device key, signs its own `add` with the group key and forgets both password and
group key. It then connects to the relay, which passes the `add` on to the
group. No other device has to be online. Nothing is saved unless this works.

### Containers and cloud

`wingman relay worker ci` asks for the password and prints one string for
`WINGMAN_DEVICE_KEY`: relay address, a private key with only the `enroll` role,
and its statements. Each container makes its own device key at start and signs
its own `add` with it. Any number can start without anyone approving. These
`add`s are kept only while the container is online.

A container can never control anything, and a leaked worker key only lets
someone show up as another worker. Removing the key removes all its containers.

### Relay

`wingman relay`. It serves any group, needs **no setting, no secret and no
database**: a restart loses nothing, and a stolen relay yields nothing but
traffic metadata. A group exists there from its first device on, and is
forgotten when 1024 newer ones need the room and nobody of it is connected. It
verifies statements to keep strangers out of a group. Limits: groups, and
connections and circuits per group, message size, idle time. TLS towards the
internet comes from your gateway, as before.

## What an attacker gets

| Attacker | Gets | Does not get |
| --- | --- | --- |
| Relay, or whoever breaks into it | IP addresses, device keys, who talks to whom, when, how much; can refuse service | content, names, control, membership |
| Container with a hostile agent | what is in the container, its worker key included; can send bad data to a controller that opens it | any other device |
| Someone with the password | everything: join, use and remove devices | — so no device stores it; a new password is the only remedy |
| Stolen computer | every host it can reach, until removed | adding or removing others, or joining again |
| Another group on the same relay | nothing but a share of its capacity | which other groups exist |

Risks that stay:

- **A withheld removal.** A hostile relay working with a stolen device can hide
  the removal from a host it alone connects. `relay remove` therefore lists
  which hosts confirmed it, over the encrypted channel, and which did not.
- **An open relay.** Anyone who knows the address can use it for a group of their
  own. That costs bandwidth, not secrecy. There are limits per group on
  connections and circuits, and none yet on bandwidth.
- **Agents on a `control` device.** An agent with an unrestricted shell could
  read the device key and reach your other hosts. `device.json` is hidden from
  Wingman's file tools and from its sandbox when that hides credentials, and
  reading it needs approval, but external agents have their own rules. The OS
  key store comes later.
- **A hostile host attacks the controller's UI.** See the next section.

## What changes in Wingman

1. **One host per user and machine.** Today the desktop app has one
   (`app/host.go`), `wingman host` and `wingman server` are others, and the TUI
   runs its agent in its own process. Move the state file, lock and version
   check out of `app` so the CLI finds or starts the same host. While it accepts
   control it does not stop after its idle minute, and it starts at login.
2. **Windows for remote devices.** The UI files come from the local build; only
   data comes from the device, through the `ReverseProxy` the desktop already
   uses, with the device transport.
   - Each device gets a loopback port of its own. On the window's origin, HTML
     from a hostile container could call `/app/*` and the local host.
   - Only the routes above are forwarded. The proxy drops `Set-Cookie` and
     forces `nosniff` and `Content-Security-Policy: sandbox` on `/content`.
   - Browser control stays off for remote sessions. It would let a container
     drive a browser inside your office network.
   - Previews need a proxied origin, folders are picked with `resourceList`, and
     "reveal in file manager" is hidden.
   - A different `protocol` number shows "update this device", since UI and host
     can now be different builds.
3. **One session list.** One AHP connection per online device, merged by device
   and session URI. "Needs you" then covers all machines, approvals included.
4. **TUI as a client of the host.** An AHP-backed `code.Agent`, plus the skills,
   MCP, plugin and diff calls the TUI now makes on `Workspace`. This makes CLI
   sessions visible and controllable, and gives `wingman --device home` for free.
   Until then a terminal session is listed elsewhere as saved, not live.
   `pkg/session` locks a journal only within one process, so opening a session
   that a TUI still runs already risks two writers. That needs a lock first.

## Commands

```bash
wingman relay                                    # the server
wingman relay password                           # make a password, once

wingman relay join https://relay.example.com     # on every computer
wingman relay join URL --client                  # use others, do not be used
wingman host                                     # be used while this runs

wingman relay list                               # devices, with online state
wingman relay connect home                       # its AHP endpoint, on localhost
wingman relay remove office
wingman --device home                            # step 3

wingman relay worker ci                          # a key for containers
docker run -e WINGMAN_DEVICE_KEY wingman-agent:slim host
```

## Order of work

1. **Done.** `pkg/device` (keys, statements, TLS, transport), `wingman relay`,
   `wingman host` on computers that joined, and workers.
2. Desktop and web UI: device list, merged sessions, remote windows.
3. TUI on the shared host.
4. Later: direct LAN connections, OS key store, phone app, push notifications.

## Notes from building it

- No new dependency: the standard library and `coder/websocket`.
- `websocket.NetConn` closes the connection when a deadline expires, and
  `net/http` expires a read to hijack it, so AHP sockets died at once.
  `circuitConn` bridges it through `net.Pipe`.
- Circuits do not depend on a device's connection to the relay, but they do run
  through the relay process: restarting it cuts them, and clients reconnect.
- In a prototype, an unread 64 MiB response stopped after about 4 MiB.
- Behind Caddy on a remote server, a new AHP connection takes about
  120 ms, and a host stays reachable after 70 idle seconds. The relay pings each
  socket every 25 seconds against gateways that close idle ones. Longer idle
  times and large transfers are not measured yet.

## Considered and left out

- **Tailscale/tsnet**: solves the path, but adds a large dependency and an
  account or Headscale, and membership is still up to its server unless
  tailnet lock is on.
- **Noise, libp2p, own framing**: more code and dependencies for what TLS in the
  standard library does, with post-quantum key exchange included.
- **Invitation links and a recovery key**: the first version. Safer in that no
  secret opens the whole group, but too much to understand and to do.
- **The password as the only key**: simpler still, but a leaked container would
  own the home PC and nothing could be removed alone. So the password only signs
  device keys, and containers get a worker key.
- **The relay serving the web UI**: whoever serves the JavaScript can read
  everything, so an untrusted relay cannot offer a browser client.
