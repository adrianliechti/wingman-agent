# Use Wingman with an ACP client

Connect an editor or another client that supports Agent Client Protocol (ACP)
to Wingman over stdio. Configure the client to launch `wingman` with the
arguments `acp` and use your project directory as its working directory.

```json
{
  "command": "wingman",
  "args": ["acp"]
}
```

This is the command entry to adapt to your client's configuration format.
The built-in agent uses the [provider settings](../../README.md#configure-your-provider)
from the environment inherited by the client.

## Use an installed agent

Wingman can also bridge installed agents to ACP:

```bash
wingman acp antigravity
wingman acp claude
wingman acp codex
wingman acp pi
```

The default `native` backend uses that CLI's login and configuration. Install
and sign in through the agent's own CLI before connecting. To route it through
a Wingman gateway instead:

```bash
wingman acp codex --backend wingman
wingman acp claude --backend wingman
wingman acp pi --backend wingman
wingman acp antigravity --backend wingman
```

The gateway defaults to `http://localhost:4242`. Set `WINGMAN_URL` and, if needed,
`WINGMAN_TOKEN` in the client environment to use another gateway.

Claude and Codex also accept `--model ID` and `--effort LEVEL`. Run
`wingman acp --help` for supported options. See the [Claude](claude/README.md)
and [Codex](codex/README.md) guides for agent-specific behavior.

Antigravity runs as `agy acp`, which serves ACP v1, and Wingman translates it to
v2. Gateway launches offer the gateway's Gemini models with a separate thinking
level and use Wingman's Antigravity directory. Native launches keep your
Antigravity login and settings.

Pi launches set `PI_OFFLINE=1`, `PI_SKIP_VERSION_CHECK=1`, and `PI_TELEMETRY=0`
for both backends. These suppress startup update/package/catalog requests and
install telemetry while allowing normal model requests. Native launches keep
their existing Pi configuration directory; gateway launches use Wingman's Pi
directory.

## Compatibility and troubleshooting

All five commands speak ACP v2 over stdio. Send `initialize` with
`protocolVersion: 2` and an `info` object containing the client's name and
version. A higher offer selects v2. A v1 offer receives error `-32022` with
`supported: [2]`.

The wire tests use the [ACP v2.0.0-beta.6 preview schema](https://github.com/agentclientprotocol/agent-client-protocol/releases/tag/schema-v2.0.0-beta.6).
A prompt response acknowledges insertion. A later `state_update` reports
foreground completion or cancellation. Clients can submit another prompt during
a turn and use an `idempotencyKey` to retry after reconnecting. Wingman stores
the accepted message ID under its state directory. If the process exits during
insertion, before it can record the ID, a retry reports an unknown outcome to
avoid executing the prompt twice. Modes appear in `configOptions`.

Request `session/resume` with `replayFrom: {"type":"start"}` to replay retained
history. Wingman sends `replay_complete`, current session information, and the
foreground state before responding. When a backend needs to reload a running
session, replay or workspace reconfiguration waits for that turn to settle.
The adapters fork whole sessions. A v2 fork that supplies a `cursorId`
returns `-32602`, since the adapters do not issue session cursors.

Claude receives session MCP configuration through a private temporary file so
headers and environment values stay out of process arguments. Codex reports a
hook that blocks work or stops a turn as a live notice.

Wingman's UI requires ACP v2 when launching an external ACP agent.
Installed Copilot CLI and OpenCode are detected automatically and run as
`copilot --acp --stdio` and `opencode acp`. Their installed versions must support
v2. Custom ACP agents can be registered in `agents.json`.

In the December 10, 2026 compatibility check, the upstream Codex and Claude
adapters both selected v2. The standalone Pi adapter at v0.0.36 selected v1.
Use `wingman acp pi` for Pi over v2. Antigravity CLI 1.5.30 serves only v1;
use `wingman acp antigravity` for it. [Codex adapter](https://github.com/agentclientprotocol/codex-acp/tree/c3d7d7c40eeae74d94f41688c415f2ac1cd3818c),
[Claude adapter](https://github.com/agentclientprotocol/claude-agent-acp/tree/ab30ab98227ef607afdbd74f6269addeb534bf21),
[Pi adapter](https://github.com/svkozak/pi-acp/tree/v0.0.36).

With Wingman's built-in agent, results of background subagents, background
commands, and scheduled tasks reach the model inside a prompt. One that arrives
during a turn joins that turn. One that arrives while the session is idle is
held and delivered with your next prompt; the agent does not start a turn on
its own, so a schedule that comes due while idle runs at the next prompt.

If the client cannot launch Wingman, use an absolute executable path and check
its working directory and environment. If cancelling a stalled turn closes the
backend connection, reconnect before sending another prompt.

To use installed agents directly in Wingman's own terminal or browser UI, see
[Get started](../../README.md#get-started).

## Go package

`pkg/acp` is Wingman's own ACP v2 implementation. Its types mirror the v2
schema and encode to the wire format directly, and its JSON-RPC transport
handles framing, request ids, cancellation, and message ordering. The four
adapters, Wingman's agent host, and the in-process connections between them
all use it, so no ACP v1 path remains.

An agent implements `acp.Agent` and is served with `acp.NewAgentConnection`.
That runtime owns the protocol's bookkeeping: prompt queueing and idempotency,
cancellation, message ids, tool call state, replay ordering, and session state
updates. A client implements `acp.Client` and connects with
`acp.NewClientSideConnection`, whose `Prompt` returns when the session is idle
again.

```go
// Serve an agent on stdio.
conn := acp.NewAgentConnection(agent, os.Stdout, os.Stdin)
<-conn.Done()

// Connect a client to an agent process.
client := acp.NewClientSideConnection(handler, stdin, stdout)
```

## Protocol tests

Run the bridge and agent-host regressions with:

```bash
go test ./pkg/acp/... ./pkg/code/... ./pkg/external/... ./server
```

The [official ACP TCK](https://github.com/agentclientprotocol/acp-tck) exercises
stdio framing, negotiation, sessions, streaming, cancellation, and replay. The
runner pins the TCK revision and exercises v2 against all four bridges.

```bash
# Real bridges with deterministic backend fixtures; requires Go, uv, curl, tar.
scripts/test-acp-tck.sh

# Built wingman executable and installed CLIs, using their native settings.
# Sends real prompts and creates sessions; optional logout tests stay disabled.
scripts/test-acp-tck.sh --live

# Route every live command through a Wingman gateway.
WINGMAN_URL=http://localhost:4242 ACP_TCK_BACKEND=wingman \
  scripts/test-acp-tck.sh --live
```

Append `claude`, `codex`, `pi`, or `server` to select bridges. Set
`ACP_TCK_REPORT_DIR` to retain JSON reports and logs at a chosen path, or
`ACP_TCK_DIR` to use an existing TCK checkout. Live runs inherit model and
provider settings, including `WINGMAN_MODEL` and the `WINGMAN_*_PATH` CLI
overrides. The TCK is experimental; its reports describe the checks exercised,
not an official certification. The fixture backends simulate MCP connections.
