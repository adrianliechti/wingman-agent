# Use Wingman on your other computers

Reach the agents on your home computer from the office, the other way round, or
those in a container. Your devices meet at a relay. Those that share a password
see each other. The relay cannot read what they send and never gets the password.

Today this connects [Agent Host Protocol](ahp.md) clients such as VS Code, and
the sessions that `wingman host` runs. Sessions in the desktop app and the
terminal UI are not shared live yet.

## Set up

On a server, run the relay. It has no settings and stores nothing:

```bash
wingman relay
```

It serves HTTP on port 8080. Put it behind an HTTPS gateway at its own host
name. The gateway must keep the `Host` header and forward WebSockets.
[docker/README.md](../docker/README.md#relay) has an image.

Make a password, once, and keep it in your password manager:

```bash
wingman relay password
```

On each computer, join with the address and the password. It asks for the
password, or reads it from a pipe:

```bash
wingman relay join https://relay.example.com
```

Several people can use one relay. Each has a password of their own and sees only
the devices that joined with it. You cannot choose the password yourself, since
whoever runs the relay could guess at one that is not random.

## Use

A computer that joined can be used while this runs on it. If it already ran when
you joined, restart it:

```bash
wingman host
```

On another computer:

```bash
wingman relay list            # who is online
wingman relay connect home    # ws://localhost:9100/ahp ends at "home"
```

Add that address to VS Code as described in [Connect VS Code](ahp.md#connect-vs-code).
While it runs, any program on this computer can use the address; `--token TOKEN`
limits it to clients that know the token, as for [`wingman host`](ahp.md#one-host-for-every-project).
Both computers see the same running sessions and can answer the same approvals.

Using a computer means running commands as your user there. To use the others
from a computer without letting them use it, join with `--client`:

```bash
wingman relay join https://relay.example.com --client
```

## Containers and cloud machines

Do not give a container your password, since an agent in it could then use your
computers. Give it a key, which any number of containers can share:

```bash
export WINGMAN_DEVICE_KEY="$(wingman relay worker ci)"
docker run -e WINGMAN_DEVICE_KEY -e OPENAI_API_KEY wingman-agent:slim host
```

The containers appear in `wingman relay list` while they run. Your computers can
use them, and they can use nothing. The key lasts 90 days (`--days`).

## Remove a device

```bash
wingman relay remove office
```

This asks for the password, which no device stores, so a stolen computer can
neither remove the others nor join again. Removing a key such as `ci` stops its
containers. With the name of the computer you are on, it leaves, without a
password.

The command lists which devices confirmed the removal. One that was offline
still lets the removed device in until it hears of it from another device or the
relay. If a computer was stolen, also look at what it could reach before.

If someone else learned the password, make a new one: remove each computer and
join again with it.

## What the relay sees

It sees the IP addresses and public keys of your devices, which of them are
connected, when, and how much they send. It does not see names, sessions,
prompts, files or commands. Anyone who knows its address can use it for devices
of their own. [DEVICES.md](../DEVICES.md) explains the protocol.
