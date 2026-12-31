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
wingman acp agy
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
wingman acp agy --backend wingman
```

The gateway defaults to `http://localhost:4242`. Set `WINGMAN_URL` and, if needed,
`WINGMAN_TOKEN` in the client environment to use another gateway.

Claude Code and Codex also accept `--model ID` and `--effort LEVEL`. Run
`wingman acp --help` for supported options. See the [Claude Code](claude/README.md)
and [Codex](codex/README.md) guides for agent-specific behavior.

Antigravity runs as `agy acp`, which serves ACP v1, and Wingman translates it to
v2. Gateway launches offer the gateway's Gemini models with a separate thinking
level and use Wingman's Antigravity directory. Native launches keep your
Antigravity login and settings.

Pi launches set `PI_OFFLINE=1`, `PI_SKIP_VERSION_CHECK=1`, and `PI_TELEMETRY=0`
for both backends. These suppress startup update/package/catalog requests and
install telemetry while allowing normal model requests. Native launches keep
their existing Pi configuration directory. Gateway launches use Wingman's Pi
directory. Pi extension dialogs use ACP forms when the client supports them.
Requests for credentials are cancelled. Check startup notices if a configured
MCP server is missing.

## Compatibility and troubleshooting

All five commands speak ACP v2 over stdio. Send `initialize` with
`protocolVersion: 2` and an `info` object containing the client's name and
version. A higher offer selects v2. A v1 offer receives error `-32022` with
`supported: [2]`.

The wire tests track [ACP v2.0.0-beta.9](https://github.com/agentclientprotocol/agent-client-protocol/releases/tag/schema-v2.0.0-beta.9)
plus the [request ID bounds](https://github.com/agentclientprotocol/agent-client-protocol/tree/507bb6e52d209f2e923ac27493478d4661b2fb1b/schema/v2).
Use strings or integers between `-9007199254740991` and `9007199254740991` for
JSON-RPC IDs. Check the capabilities returned by `initialize` before using
optional methods.

### Configuring and naming sessions

Codex, Claude Code and Pi support [session options](https://agentclientprotocol.com/protocol/v2/session-config-options#options-before-a-session-exists)
and [titles](https://agentclientprotocol.com/protocol/v2/session-titles).

- Call `session/options` with an absolute `cwd` to preview settings and commands.
  Include `sessionId` to inspect a saved session without activating it.
- Pass `configOptions` to `session/new`, `session/resume` or `session/fork`.
  Choose a model before its effort or speed. The bridge applies values in order
  and skips unavailable choices. The response contains the effective settings.
  A malformed entry, repeated `configId` or unsupported value type fails setup.
- Call `session/set_title` with `sessionId` and `title` to rename an active or
  saved conversation. Use the stored title in the response. An empty draft
  can be named before its first prompt. Its persistence depends on when
  the CLI saves the session.

Look for the [`speed` category](https://agentclientprotocol.com/announcements/speed-config-category-stabilized)
in the returned options. Use the advertised `configId` and values. For example,
these entries enable faster responses when the selected model supports them.

| Bridge | Control | Entry in the setup request's `configOptions` array |
| --- | --- | --- |
| Codex | Speed selector | `{"configId":"fast-mode","type":"id","value":"fast"}` |
| Claude Code | Fast mode switch | `{"configId":"fast","type":"boolean","value":true}` |

Faster responses may cost more. Pi exposes thinking level separately and has
no speed control. When changing models, refresh the controls from the response.

### Prompts and history

A prompt response acknowledges insertion. A later `state_update` reports
foreground completion or cancellation. Clients can submit another prompt during
a turn and use an `idempotencyKey` to retry after reconnecting. Wingman stores
the accepted message ID under its state directory. If the process exits during
insertion, before it can record the ID, a retry reports an unknown outcome to
avoid executing the prompt twice. Modes appear in `configOptions`.

When token counts are available, `token_usage` reports new usage during live
turns. Cached input and reasoning output are already included in the input
and output totals. Treat `usage_update.cumulativeUsage` as a snapshot. It can
reset on reconnect. Adding it to the live events would count tokens twice.

Request `session/resume` with `replayFrom: {"type":"start"}` to replay retained
history. Wingman sends `replay_complete`, current session information, and the
foreground state before responding. When a backend needs to reload a running
session, replay or workspace reconfiguration waits for that turn to settle.

Omit `cursorId` in `session/fork` to copy the current history. To fork at a
specific position, use a `cursor_update` with the `fork` capability from that
session. Codex and Claude Code can resolve earlier positions across reconnects
when their CLIs retain the saved turn or message ID. Pi offers the current tip
and retires that cursor when the next prompt is accepted. An unknown or
expired cursor returns `-32602`. Cursors and token reporting are preview
features.

Claude receives session MCP configuration through a private temporary file so
headers and environment values stay out of process arguments. Codex reports a
hook that blocks work or stops a turn as a live notice.

Wingman's UI launches external agents that speak ACP v2 or v1. An agent that
answers with v1 is started again behind a bridge (`pkg/acp/v1`) that translates
it to v2. Installed Antigravity, Copilot CLI and OpenCode are detected
automatically and run as `agy acp`, `copilot --acp --stdio` and `opencode acp`.
Custom ACP agents can be registered in `agents.json`. `pkg/acp/copilot` adds a
sign-in that runs `copilot login`. Copilot offers no model choice over ACP; it
uses the one set in its own settings.

In the desktop app, press **Enter** during a reply to steer the current
turn, or **Alt+Enter** to queue a separate follow-up. The built-in Codex
adapter sends the correction to the active Codex turn. For external ACP v2
agents, Wingman checks for the advertised `_session/steering` extension and
asks to handle idle prompts itself. This requires version 2.4 or later
for `@agentclientprotocol/codex-acp`. If steering is unavailable or the
turn explicitly rejects the input, Wingman queues it as a follow-up.

`wingman acp codex` advertises this extension in the `initialize` response
under `_meta["com.adrianliechti.wingman-agent/steering"].supported`. Call
`_session/steering` with the same `sessionId` and `prompt` blocks as
`session/prompt`. The response has `outcome: "injected"` if Codex took the
correction. If the turn cannot take it, the response has
`outcome: "promptRequired"`. The client can then send a separate
`session/prompt` in queue order. On a timeout or an ambiguous reply,
Wingman reports the error without resending the correction.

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
all use it. `pkg/acp/v1` bridges agents that speak v1.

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

The shared contract suite checks queue order, cancellation, duplicate
prompt keys and concurrent sessions. It also verifies how each adapter
handles corrections during a running turn. The Codex tests exercise both
the in-process adapter and ACP requests, including late corrections,
pending permissions and mismatched turn IDs. To repeat these cases with
the race detector, run

```bash
go test -race -count=3 -run 'Steer|TestACPContract/(steering|retry_during_turn|concurrent_sessions)' ./pkg/acp/... ./pkg/code/acp ./pkg/code
```

The [desktop tests](../../server/ui/README.md#checks) exercise the full
path from the composer to the installed Codex, Claude, Antigravity,
Copilot and Pi CLIs.

The gateway smoke test runs the three installed CLIs in temporary profiles
and workspaces. It uses the same `WINGMAN_URL`, `WINGMAN_TOKEN` and CLI path
overrides as the command. Setup checks discovery, initial settings, naming,
listing and closing. Prompt mode also sends one short prompt per CLI and
checks the saved reply on replay, then forks at its cursor. It prefers a small
model when available and can incur provider charges.

```bash
WINGMAN_ACP_GATEWAY_LIVE=setup go test -count=1 -v -run '^TestLiveACPGateway$' ./cmd/wingman
WINGMAN_ACP_GATEWAY_LIVE=prompt go test -count=1 -v -run '^TestLiveACPGateway$/^codex$' ./cmd/wingman
```

Use `/^pi$` or `/^claude$` to select another CLI, or omit the suffix for all three.

The [official ACP TCK](https://github.com/agentclientprotocol/acp-tck) exercises
stdio framing, negotiation, sessions, streaming, cancellation, and replay. The
runner tests the Codex, Claude Code and Pi bridges and the built-in server.
The pinned TCK ships the beta.7 schema. By default the runner refreshes its
v2 schema, metadata and event names in a temporary checkout, verifies the
registry against the schema, then runs the original tests. Use `--upstream`
to compare with the unmodified kit, which flags `token_usage` as unknown.

```bash
# Real bridges with deterministic backend fixtures. Requires Go, uv, curl and tar.
scripts/test-acp-tck.sh
scripts/test-acp-tck.sh --upstream codex

# Built wingman executable and installed CLIs, using their native settings.
# Sends real prompts and creates sessions. Optional logout tests stay disabled.
scripts/test-acp-tck.sh --live

# Route every live command through a Wingman gateway.
WINGMAN_URL=http://localhost:4242 ACP_TCK_BACKEND=wingman \
  scripts/test-acp-tck.sh --live
```

Append `claude`, `codex`, `pi`, or `server` to select bridges. Set
`ACP_TCK_REPORT_DIR` to retain JSON reports and logs at a chosen path, or
`ACP_TCK_DIR` to run an existing TCK checkout unchanged. Live runs inherit model and
provider settings, including `WINGMAN_MODEL` and the `WINGMAN_*_PATH` CLI
overrides. The TCK is experimental; its reports describe the checks exercised,
not an official certification. The fixture backends simulate MCP connections.
