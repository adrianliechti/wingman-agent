# Control Wingman on another computer

Reach the agents on your home computer from the office, the other way round, or
those in a container. Your devices meet at a relay that you run. It passes on
encrypted data and can neither read it nor add a device.

Today this connects [Agent Host Protocol](ahp.md) clients such as VS Code, and
the sessions that `wingman host` runs. Sessions in the desktop app and the
terminal UI are not shared live yet.

## Set up

On the first computer:

```bash
wingman devices init --relay https://relay.example.com
```

It prints the ID of your group and a recovery key. Keep the recovery key in your
password manager: it is shown once and can remove any device.

Start the relay with the group's ID, which is not a secret:

```bash
wingman relay --group GROUP_ID
```

The relay serves HTTP on port 8080 and stores nothing. Put it behind an HTTPS
gateway at its own host name. The gateway must keep the `Host` header and
forward WebSockets.

To add another computer, run this on the first one and open the link's command
on the new one. The link works once, for ten minutes (`--valid 2h` for longer),
while the command keeps running:

```bash
wingman devices invite
```

## Use

A computer accepts control only while this runs on it:

```bash
wingman host --remote
```

On the other computer:

```bash
wingman devices                 # who is online
wingman devices connect home    # ws://localhost:9100/ahp ends at "home"
```

Add that address to VS Code as described in [Connect VS Code](ahp.md#connect-vs-code).
While it runs, any program on this computer can use the address; `--token TOKEN`
limits it to clients that know the token, as for [`wingman host`](ahp.md#one-host-for-every-project).
Both computers see the same running sessions and can answer the same approvals.

Every computer in the group can control the others that accept it. Control means
running commands as your user there, so add only computers you trust that much.

## Containers and cloud machines

```bash
export WINGMAN_DEVICE_KEY="$(wingman devices worker --name ci)"
docker run -e WINGMAN_DEVICE_KEY -e OPENAI_API_KEY wingman-agent:slim host
```

Any number of containers can use one key, which lasts 90 days (`--days`). They
appear in `wingman devices` while they run. A container can be controlled and
controls nothing, so a leaked key only lets someone add a worker to your list.

## Remove a device

```bash
wingman devices remove office
```

This also removes every device that one had added; removing a worker key stops
its containers. A device can only remove what it added itself, or what that
added in turn. For any other, `--recovery` asks for the recovery key.

The command lists which computers confirmed the removal. One that was offline
still accepts the removed device until it hears of it from another computer or
the relay. If a device was stolen, also look at what it could reach before.

`wingman devices leave` takes the current computer out and deletes its key.

## What the relay sees

It sees the IP addresses and public keys of your devices, which of them are
connected, when, and how much they send. It does not see names, sessions,
prompts, files or commands. [DEVICES.md](../DEVICES.md) explains the protocol.
