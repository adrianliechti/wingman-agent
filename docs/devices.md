# Use Wingman on your other computers

Work on your home computer from the office, the other way round, or in a
container, with any agent that is installed there. Your computers meet at a
relay. Those that share a password see each other as environments. The relay
cannot read what they send and never gets the password.

## Set up

On a server, run the relay. It has no settings and stores nothing:

```bash
wingman relay
```

It serves HTTP on port 8080. Put it behind an HTTPS gateway at its own host
name. The gateway must keep the `Host` header and forward WebSockets.
[docker/README.md](../docker/README.md#relay) has an image.

Then join on each computer, with the address and one password for all of them:

- **Desktop app:** Settings → Environments. It can make the password, too.
- **Terminal:**

  ```bash
  wingman relay password                         # once; keep it in your password manager
  wingman relay join https://relay.example.com   # asks for it
  ```

Joining lasts until you remove the computer, and counts for the app and the
terminal alike. You cannot choose the password yourself, since whoever runs the
relay could guess at one that is not random. Several people can use one relay,
each with a password of their own.

A computer can be used while the desktop app or `wingman host` runs on it. If
both do, one of them answers and the other takes over when it ends.

Using a computer means running commands as your user there. To use the others
from a computer without letting them use it, choose that in the settings, or
join with `--client`.

## Work there

**In the desktop app,** the agent selection lists the agents of every
environment that is online. Choose one and a folder there. The window then shows
that computer's sessions, files, changes and terminals.

**In the terminal,** `/harness` switches to another agent, here or elsewhere. You
can also start with one:

```bash
wingman --agent claude@home                   # the same place in your home directory there
wingman --agent codex@home:~/Projects/shop    # another folder
wingman --agent claude@home --continue        # its latest session in that folder
wingman exec --agent wingman@home "Is the backup done?"
```

If the folder you are in does not exist there, the agent gets a new one.

Everyone who opens a session sees the same one. You can answer an approval, add
to a running turn or stop it from any of your computers. A turn goes on when you
close the window or quit the terminal, and when the connection is lost.

Some things need the computer itself: HTML previews, the embedded browser and
showing a file in the file manager. In the terminal, `!command`, `@` files,
`/diff`, `/skills` and `/fork` are for local agents.

**Other programs** that speak the [Agent Host Protocol](ahp.md), such as VS Code,
get an address on this computer that ends at the other one:

```bash
wingman relay connect home    # ws://localhost:9100/ahp
```

Any program here can use it while it runs; `--token TOKEN` limits it to clients
that know the token.

## Containers and cloud machines

Do not give a container your password, since an agent in it could then use your
computers. Give it a key, which any number of containers can share:

```bash
export WINGMAN_DEVICE_KEY="$(wingman relay worker ci)"
docker run -e WINGMAN_DEVICE_KEY -e WINGMAN_SANDBOX=off -e OPENAI_API_KEY \
  wingman-agent:slim host
```

The container is the sandbox here, since Docker does not let Wingman set up its
own.

The containers are listed while they run. Your computers can use them, and they
can use nothing. The key lasts 90 days (`--days`).

## Remove one

Use Settings → Environments, or:

```bash
wingman relay list
wingman relay remove office
```

This asks for the password, which is stored nowhere, so a stolen computer can
neither remove the others nor join again. Removing a key such as `ci` stops its
containers. The computer you are on leaves without a password.

One that was offline still lets the removed computer in until it hears of the
removal from another one or the relay; the command names those that confirmed
it. If a computer was stolen, also look at what it could reach before. If someone
else learned the password, join again everywhere with a new one.

## What the relay sees

It sees the IP addresses and public keys of your computers, which of them are
connected, when, and how much they send. It does not see names, sessions,
prompts, files or commands. Anyone who knows its address can use it for
computers of their own. [DEVICES.md](../DEVICES.md) explains the protocol.
