# Devices: control Wingman on one machine from another

Design and plan. Step 1 of the [order of work](#order-of-work) is built;
[docs/devices.md](docs/devices.md) describes how to use it.

Every Wingman (desktop, CLI, container) is a **device** with its own key.
Devices you own form a **group**. They meet at a **relay**, which passes on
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
- **Group key**: Ed25519, made once. Its public half *is* the group ID. The
  private half is shown once as the recovery key, signs the first device, and
  is not stored on any machine.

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
| `control` | open connections to other devices, and add devices |
| `enroll` | add workers, and nothing else (a worker key) |
| `worker` | be controlled |

A device accepts one `add`, so it has one parent. It is trusted if the way up
leads to the group key, over signers with the role they need, and nobody on
that way (the group key, a parent, the device itself) removed it. A device that
accepts two different `add`s cheats and is out. Without the second signature a
stolen laptop could adopt someone else's device and then remove it.

What follows from this rule:

- You remove what you added, directly or indirectly. The recovery key removes anything.
- Removing a stolen laptop also voids what it added, even back-dated. You pair
  the good ones again.
- A junior device cannot evict a senior one by signing extra statements.
- Merging is set union. With no versions and no order, the relay can neither
  fork nor roll back membership. It can only withhold statements.
- Devices exchange statements on every connection, so one honest path is enough.

Names and platforms are not in statements. Devices tell each other over the
encrypted channel, so the relay never learns them.

`control` is one role on purpose. Whoever can prompt an agent and approve its
commands has a shell as that user, so finer roles would promise a boundary that
is not there. Being controllable is a local setting, off by default: a device
that did not turn it on accepts no connection, whatever the statements say.

## Protocol

### Device to relay

One WebSocket, `GET /connect`, JSON messages. It is authenticated so strangers
cannot use the relay or knock a device off it, not for secrecy.

| Direction | Message | |
| --- | --- | --- |
| relay → device | `challenge {nonce}` | |
| device → relay | `hello {group, device, listen, statements, signature}` | signs the nonce, `listen` and the relay's host, which stops replay to another relay; only a listening device can be dialled |
| relay → device | `peers {online, statements}` | verified by the device, never believed |
| device → relay | `learn {statements}` | passed on to the group |
| device → relay | `dial {device}` | answered with `circuit {id}` or an error |
| relay → device | `incoming {circuit}` | to the dialled device |
| device → relay | `pairing {id}` | opens one meeting point for a new device, while the connection lasts |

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
  device with `control`; both check in `VerifyConnection`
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

### Pairing a computer

1. `wingman devices invite` on a `control` device prints a link:
   `https://relay.example.com/#<inviter key, 128-bit secret>`. It works once,
   for ten minutes by default.
2. The new device dials the pairing point with the ALPN `wingman-pair` and
   requires the inviter's key from the link. The relay cannot get in between.
3. It sends the secret. The inviter offers an `add` for the key of this very
   connection, the new device accepts it, and the inviter returns the statements.
   The link is spent.

The secret has full entropy and is only ever sent to the pinned inviter, so no
password protocol is needed. A pairing connection reaches the pairing handler only.

### Containers and cloud

`wingman devices worker --days 90` prints one string for
`WINGMAN_DEVICE_KEY`: relay address, a private key with only the `enroll` role,
and its statements. Each container makes its own device key at start and signs
its own `add` with it. Any number can start without anyone approving. These
`add`s are kept only while the container is online.

A container can never control anything, and a leaked worker key only lets
someone show up as another worker. Removing the key removes all its containers.

### Relay

`wingman relay --group <group id>`. The group ID is public, so the relay holds
**no secret and no database**: a restart loses nothing, and a stolen relay
yields nothing but traffic metadata. It verifies statements only to refuse
strangers. Limits: circuits and bandwidth per group, message size, idle time.
TLS towards the internet comes from your gateway, as before.

## What an attacker gets

| Attacker | Gets | Does not get |
| --- | --- | --- |
| Relay, or whoever breaks into it | IP addresses, device keys, who talks to whom, when, how much; can refuse service | content, names, control, membership |
| Container with a hostile agent | what is in the container, its worker key included; can send bad data to a controller that opens it | any other device |
| Leaked invite link, within its lifetime | full control | — so it is short and single use |
| Stolen `control` device | every host it can reach, until removed | |

Risks that stay:

- **A withheld removal.** A hostile relay working with a stolen device can hide
  the removal from a host it alone connects. `devices remove` therefore lists
  which hosts confirmed it, over the encrypted channel, and which did not.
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
# home PC
wingman devices init --relay https://relay.example.com   # prints group ID and recovery key
wingman devices invite                                   # prints a link

# relay
wingman relay --group <group id>

# office PC
wingman devices join <link>
wingman host --remote                                    # accept control, on either computer
wingman devices                                          # list, with online state
wingman devices connect home                             # its AHP endpoint, on localhost
wingman --device home                                    # step 3

# container
docker run -e WINGMAN_DEVICE_KEY wingman-agent:slim host
```

## Order of work

1. **Done.** `pkg/device` (keys, statements, TLS, transport), `wingman relay`,
   `wingman devices`, `wingman host --remote` and workers.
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
- Not measured yet: latency over a real network, and gateways that close idle
  sockets. The relay pings each socket every 25 seconds against that.

## Considered and left out

- **Tailscale/tsnet**: solves the path, but adds a large dependency and an
  account or Headscale, and membership is still up to its server unless
  tailnet lock is on.
- **Noise, libp2p, own framing**: more code and dependencies for what TLS in the
  standard library does, with post-quantum key exchange included.
- **One shared secret for all devices**: simplest, but a leaked container would
  own the home PC and nothing could be removed alone.
- **The relay serving the web UI**: whoever serves the JavaScript can read
  everything, so an untrusted relay cannot offer a browser client.
