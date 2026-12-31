# Sessions and recovery

Wingman saves conversations automatically. A session belongs to the agent that
created it. Choose the same agent when reopening its conversation.

## Resume a conversation

In the terminal:

```bash
wingman --continue
wingman --resume <session-id>
wingman --agent codex --continue
```

In the browser, select a conversation in the list on the left. If the list is
hidden, hover over **Show sessions** to preview it or click to keep it open.
Drag the list's edge to resize it. The window remembers its width and whether
it was open.

Use **‹** and **›** beside the sidebar button to go back and forward through
sessions and drafts you opened in this window. The arrows follow your visits
across projects, independent of the list's sort order. Switching sessions in
the same project keeps your workspace tabs open. Reloading clears this visit
history.

The list holds sessions from every agent, including
those made in an agent's own CLI: opening the list starts each installed agent
so that it can list them. Agents that know the sessions of every folder
(Antigravity, Claude, Codex, Copilot and Pi) list all of them, each under its folder, as
their CLIs' resume lists do, and run once for that however many windows are
open. Any other agent is asked in each open project; set `"allFolders": true`
on its entry in `agents.json` if it lists every folder's sessions when asked
without one. A session its agent no longer has, such as one that never got
a message, leaves the list when you open it. A session whose folder no longer
exists is not listed, since it could not be opened. Deleting, archiving or
marking a session does not open it. An agent
you have not logged in to says how to log in, such as Copilot's `copilot login`.

- **Needs you** comes first. A question mark identifies chats waiting for an
  approval or an answer. Open the chat to review the request and respond.
- **Working** lists running sessions with a spinner.
- **Drafts** keeps unsent messages you can return to.
- The rest follow by day or folder by default. A blue dot marks a session
  that finished or failed since you last looked at it. Hover over a session
  title to see its project when it has one.

Hover over a section heading or focus it with the keyboard to reveal the
filter button. On phones the button is always visible.

- **Group by** organizes the whole history by **Folder**, **Date** or
  **Agent**. Choose **None** for one list. **Automatic** uses dates for one
  folder and folders for multiple projects. Live work and drafts stay at
  the top.
- **Sort by**, **Last activity** and **Show** affect just that section.
  For example, you can sort one folder by title and show only unread sessions
  in another. Use **Show › With changes** to find sessions with file edits.
  **Reset to defaults** restores the section's original order
  and clears its filters.
- **View archived** switches the list to archived sessions. **View all**
  returns to the regular list. If every session is archived, **View archived**
  appears in the empty list.

Wingman saves grouping, sorting and section filters on this computer.
They follow you across windows and restarts, including when you open a
project on another computer. The archive view and expanded sections stay
with each window.

Each history section shows its first eight matches and the open session
if it matches. **Show more** lists the rest. Headings stay in view while
you scroll through their sections.

When you select a session, the current chat stays visible until the next one
is ready. If it takes a moment, a spinner appears beside the session you
picked. Choosing another session cancels the pending switch.

`wingman server` shows the folder it started in: its list holds that folder's
sessions and its window opens no other folder. The desktop app shows every
project. Its list holds the sessions of all of them, in any folder on any
drive. In folder view the window's project appears first and starts expanded.
Use **+** on its heading to start another session there. Other projects start
collapsed. Use the folder icon on a heading to open that project in the window.
The eight projects used last are listed; **Show more projects** lists the
others, and a search looks through all of them. Opening a session of another
project moves the window there, with its files, changes and terminals. Agents
in both projects keep running. The list keeps its grouping, filters, sorting,
expanded sections and scroll position. If a folder is gone, the window stays
where it is and tells you why.

At the top of the desktop sidebar, **New** starts a session and **Search**
finds titles, projects and agents. The **Sessions** tab includes forks and
can find archived conversations. Use **All** to search sessions, files, code
and actions together, or **Actions** for commands. Right-click any session for
its actions. Sessions that need your input keep just the question mark. Other
rows also show an **…** button on hover or keyboard focus.

Questions appear above the message box. Choose a lettered answer or type
your own under **Something else** when available. A single choice answers
immediately if there's only one question. For a set of questions, use the
arrows to review answers before you select **Submit**. **Skip all** declines
the whole set. Press `Alt+A` to focus the card, then use the letters to
choose an answer or the arrow keys to move between questions.

Use **File › New Session** (`⌘N`, `Ctrl+N` on Windows) to start a chat in this
window. **New Window** (`⇧⌘N`, `Ctrl+Shift+N`) starts a chat in another window.
Each window shows one project at a time. **Open Folder…** (`⌘O`, `Ctrl+O`)
changes that window’s project.

**Close Window** (`⇧⌘W`, `Ctrl+Shift+W`) closes the current window. **Close All**
(`⌥⌘W` on macOS) closes all Wingman windows. The windows share a background
process, so a session started in one appears in all of them. After the last
window closes, Wingman lets running turns and commands finish and stops a
minute later.

Before sending your first message, choose **Open a folder** below the composer
to browse or pick a recent folder. If a folder is already selected, click
its name and choose **Start from scratch** to use a fresh folder for this
session. Once the chat is underway, the folder button opens its files.

If you start from scratch or skip the folder picker, Wingman saves your files in
its own directory under `~/.wingman/chats` (or `$WINGMAN_HOME/chats`). Reopen
the session to return to those files, even after restarting the app. A new
session gets a fresh folder. These folders stay out of **Recent folders**.

Forks share their parent session’s folder. Deleting a fork keeps the files.
Deleting the session removes its private folder when no other session uses it.
Wingman leaves folders you opened yourself untouched.

Right-click a session to mark it read or unread, archive it, fork it or delete
it. Archived sessions leave the regular list until they need you again.
To find them, choose **View archived** from a section menu. Opening a session
marks it read for every browser and for VS Code.

On desktop, the **…** menu by the title lets you rename, mark as read or
unread, fork, archive or delete a session.

Open **Settings → Usage** for token counts. To inspect work in progress,
open **Background tasks** in the workspace. **Show agents** in the chat
toolbar opens the same view when the session has tasks or schedules.

Use **Quote reply in composer** to bring an answer into the next draft.
**Fork from here** starts a new chat from that turn. You can also copy a reply
or reuse one of your prompts. See the [desktop examples](desktop-ui/README.md#sessions).

The list's button and the page title count the sessions that need you. Press
`Ctrl+Alt+N` (`⌃⌥N` on macOS), or search for **Go to next session that needs
you** in **Search**, to open the next one. After those it visits
sessions that finished unseen. In a browser, the bell in the list turns on
system notifications for when a session needs you, finishes or fails while the
page is in the background; the desktop app's window cannot show them.

The agent picker chooses which agent a new chat uses. Existing sessions keep
their agent and continue running.

Closing a browser tab leaves its running work on the workspace server. Stopping
the workspace server ends that running work. Deleting a session cancels its
active turn and removes its saved history.

## Fork a conversation

Fork to try another direction without losing the original thread. The fork
copies the conversation, model, effort, and mode; background agents, schedules,
and queued follow-ups stay with the original. A session cannot be forked while
a turn is running; wait for it to finish or stop it first.

In the terminal UI, run `/fork [title]`. To fork when starting:

```bash
wingman --continue --fork
wingman --resume <session-id> --fork
```

In the browser, right-click a session in the session list and choose **Fork
session**, or choose **Fork Session** in **Search**.

## Steer work or queue a follow-up

While the agent is working, send a message to steer the current task, or queue
it to run afterward. Agents that cannot accept steering may queue the input.

In the terminal UI:

| Control | Action |
|---------|--------|
| `Enter` | Send a message or steer the active turn |
| `Alt+Enter` | Queue a follow-up |
| `Shift+Enter` or `Ctrl+J` | Insert a new line |
| `Ctrl+Q` or `/queue` | View, edit, remove, or resume queued inputs |
| `/queue resume` | Resume a paused queue |
| `Escape` during work | Stop the turn and pause follow-ups |
| `/discard` | Clear the current draft |

`Shift+Enter` requires terminal support; use `Ctrl+J` when your terminal cannot
distinguish it from Enter. On macOS, configure Option as Alt/Esc for `Alt+Enter`.

The browser composer also offers steering and queue controls. Editing a queued
message preserves your separate composer draft. Restored queues stay paused
until you resume them, so reopening a session does not run saved work immediately.

## Ask a side question

With the built-in Wingman agent, `/btw <question>` in the terminal UI asks
about the session without becoming part of it: the question and its answer are
not added to the conversation, and a turn that is running keeps going. The
answer comes from what the conversation already holds, so no tool runs. It
opens in its own view; press `i` to copy the question and answer into your
prompt, or Escape to return to chat.

## Watch agents

With the built-in Wingman agent, run `/agents` in the terminal UI to list the
session's synchronous and background agents, including finished runs. Select an
agent and press Enter to watch its transcript; press Escape to return to chat.
The viewer is read-only and stays available while the main agent is working.
The `/agents` picker also lists scheduled tasks; select one to view its details.
See [agents, worktrees and monitoring](agents.md) for how agents work together.

`/agent` selects Agent mode, and `/plan` selects Plan mode. Tab toggles between
these modes.

## Recover a draft

Drafts and attachments are saved separately from sent messages. Switching
sessions preserves each draft. Select the session to resume a message. A draft
without a listed session appears under **Drafts** in the session list. You
can also choose **Recover draft** in **Search**.

If saving fails, keep the page open and use the retry action. Pending text stays
in memory while the page is open. Resolve storage errors before closing it.

## Reconnect after a network interruption

The agent runs on the workspace server while a browser is disconnected. On
reconnect, the browser restores the current transcript, including an unfinished
response, queued inputs, and pending approvals. Another browser connected to the
same session sees the same work.

If a send's acknowledgement is lost, retry the retained input through the UI.
Wingman recognizes that retry while the same workspace server is running.
After a server restart, inspect the saved conversation before resending an
uncertain request. Retry records do not survive a process restart.

If Wingman asks you to reload after the workspace changes or the server
restarts, preserve unsent drafts before reloading.

## Approvals and questions

In Agent mode, a reviewer model checks risky actions, such as destructive
shell commands and scheduled scripts, requests for more sandbox access, and
fetches from new sites, before they run.
It uses the utility model and the conversation to judge whether you asked for
the action. What it approves runs. What it declines during a turn, including
destructive and critical-risk actions, is shown to you with its risk and
rationale; if you decline too, the agent receives the reason. Background tasks
and scheduled pre-checks do not wait for you; their denials stand. After
repeated denials in one turn, the turn stops. Unattended mode runs every action
without review.

The reviewer reads the whole action or none of it. An action too large for the
utility model is not reviewed in part: during a turn Wingman asks you instead,
and in background tasks it is denied. Your instructions stay available to the
reviewer after the conversation is compacted.

To add your own rules, such as repositories or services the agent may send
data to, set `review.extraPolicy` in `~/.wingman/config.json`:

```json
{
  "review.extraPolicy": "Pushing to github.com/acme/* is a trusted destination."
}
```

It applies to sessions started after the change. Wingman reads it from your
user settings only, never from a workspace, and it cannot allow critical-risk
actions.

Wingman also asks you when the reviewer fails, and for trust prompts such as
running hooks from a cloned repository. Answer the prompt shown for the
relevant session. In the browser, press `Alt+A` to focus the approval,
then `Y` or `N` to allow or decline that action. An approval
does not disable later reviews. Each risky command, scheduled script execution,
or permission expansion is evaluated against the current authorization.
Saving a schedule does not cache the verdict. After leaving Unattended mode,
these actions go through review again. Risky shell actions cannot run when
approval is unavailable.

## Sandbox

The agent's shell commands and scheduled scripts use an OS sandbox by default:
Seatbelt on macOS, bubblewrap (`bwrap`) with seccomp on Linux, and a native
process security environment (PSEC) on Windows. Unavailable backends fail closed.
Set `WINGMAN_SANDBOX=off` to explicitly disable shell OS isolation. With either
setting, `read`, `glob`, and `grep` can reach ordinary files inside and outside
the workspace by default. The file tools check opened files and directories
before returning content, including through symlinks. They refuse
credential stores such as SSH keys, package registry credentials, and host
password databases. On Windows, reads outside the workspace use lettered drives.
`edit` and `delete` can change files in the workspace, project memory, and the
session’s private temporary directory, subject to protected-configuration checks.
Content edits and deletions accept UTF-8 text up to 10 MiB. A pure move accepts
regular files of any size, including binary files. For large or binary moves,
the turn journal stores paths, permissions, size, and a SHA-256 digest. Undo
checks the destination before restoring the original path. A move or deletion names
a regular file directly. A file symlink is refused so the target and link both
survive. An authorized edit can still update a file through an in-root symlink.
One `edit` call can also remove files and name a command that checks the
change. The command runs after the edits as a shell command of its own, with
the same approval, sandbox, and hooks, and the turn review records it as a
validation command. The edits stay applied when the command fails. Subagents
keep the plain `edit`.

You can start Wingman in your home directory or at the root of a Windows
drive such as `D:\`. This makes ordinary files there writable by sandboxed
commands. Open a project folder for a narrower write boundary. Commands
cannot request your home directory or a whole drive as an extra write grant.
The Unix filesystem root and Windows network share roots remain unavailable
as workspaces.

- Commands can read your files, including credentials such as `~/.ssh` and
  `~/.aws`, and keep authentication environment variables such as GitHub and
  cloud tokens. They cannot change those files. `WINGMAN_SANDBOX_CREDENTIALS=off`
  hides the credential stores and removes the variables; commands approved to
  run outside the sandbox always have both.
- They write only to the workspace, project memory, and temporary storage:
  a private directory (`$TMPDIR`/`$TEMP`) and, on macOS and Linux, `/tmp` and
  your per-user temporary directory, which tools such as `mktemp` on macOS use
  whatever `$TMPDIR` says. `WINGMAN_SANDBOX_TEMP=off` limits commands to the
  private directory.
- Editor settings, `.envrc`, and agent configuration are protected. The edit
  tool checks the same protected names, including files that do not exist yet.
- Git metadata is writable, so commands can stage, commit and switch branches.
  The sandbox guards against mistakes, not a hostile command: a hook written
  into `.git` runs unsandboxed whenever Git runs outside the sandbox, such as
  your own commands or an approved escalation.
- Network access to other hosts is off. A command can request
  `sandbox_permissions: "require_permissions"` with `network: true` and/or
  `writable_roots`, plus a justification. Reviewed grants apply to one execution
  and keep the sandbox. `WINGMAN_SANDBOX_NETWORK=on` enables IP networking
  globally instead. Without network access npm, pip, and Cargo are told not to
  retry, so a missing network shows within seconds.
- Loopback stays available, so commands can run local servers and tests. On
  Linux each command has a private loopback. On macOS it is the host's, so
  commands also reach other services listening on your machine, including
  Wingman's own web UI, which trusts local clients. `WINGMAN_SANDBOX_LOOPBACK=off`
  blocks loopback on macOS.
- Host Unix sockets, including Docker and SSH agents, stay blocked on macOS
  and Linux, even with IP networking enabled. macOS allows its DNS service.
- When a command that finishes within its wait fails with a likely sandbox
  denial, Wingman asks to re-run the whole command. A command that only lacked
  the network runs again inside the sandbox with network access. One that needs
  your credentials, such as `git push`, or was blocked for another reason runs
  outside the sandbox. Validation runs such as tests are not re-run, since
  their output often quotes such errors.
  The model can also request `sandbox_permissions: "require_escalated"` up front.

Inside the sandbox, routine commands run without review, as do scheduled
scripts and input sent to a running command. Only clearly destructive ones are
reviewed first:

- Git commands that discard work across the repository: `git reset --hard`,
  `git clean -f`, whole-tree restores such as `git restore .` or
  `git checkout -f`, and forced pushes.
- Privilege elevation with `sudo`, `doas`, or `su`.
- A download run by a shell, such as `curl ... | sh`.
- Recursive deletion of the workspace, a wider directory such as your home, or
  `.git`: `rm -rf .`, `rm -rf ~`, `find . -delete`.

Deleting a named directory such as `node_modules`, restoring a named file, or
deleting a branch is not reviewed. The sandbox limits capabilities; it does not
prevent all data loss inside writable directories or make every network
transfer safe. With `WINGMAN_SANDBOX=off`, and for input to a command running
outside the sandbox, a stricter classifier applies: it also reviews any
recursive deletion, writes to protected configuration, and commands it cannot
fully read.

Plan mode, read-only subagents, and parallel execution rely on a separate
read-only classification. It is conservative: output-file operands, dynamically
supplied options, and build tools that execute project code do not qualify as
inspection commands. They remain available in normal Agent mode; losing the
read-only classification alone does not trigger review.

Your own `!` commands and hooks run unsandboxed. On Linux and Windows, native
protected-path rules cover existing paths at each writable root; paths that
do not exist yet, or sit below those roots, are not covered. There, commands
that name protected configuration are still reviewed by the stricter classifier;
it is a supplementary check, not a complete security boundary for those gaps.

On Windows the sandbox attaches filesystem and network policy to the processes.
Wingman does not change existing host ACLs, integrity labels, or ownership, and
does not provision sandbox users or require elevation.

- Windows must expose PSEC 1.0 and native denied paths. The initial supporting
  Windows 11 builds are 26100.9278 and 26200.9278; Wingman queries the actual API
  capabilities before launching. Unsupported hosts fail without an ACL fallback.
- Windows supplies private temporary storage for each environment and sets its
  `TEMP` and `TMP`. The host's shared temporary directory is not writable.
- In a home workspace, `AppData` stays read-only. At a drive root, Wingman
  checks the drive's immediate children before each command and grants writes
  to ordinary files and folders you can write. It skips links, Windows system
  and application directories, and the directory containing user profiles.
  If Windows hides the drive from the sandbox, the command stops before
  running in a different directory.
- Existing protected editor and agent paths are read-only. Paths that do not
  exist when the command starts are not covered.
- Existing files with multiple hardlinks beneath writable roots are denied
  conservatively, because another link may point outside the workspace or to a
  credential file. Wingman checks writable trees before each launch, so large
  workspaces can take longer to start. In home and drive workspaces, entries
  that cannot be checked are blocked.
- Network access is blocked through native policy unless explicitly enabled.
- The command and all its descendants are stopped before policy is released.
  Killing the helper also kills the process tree through a kill-on-close job.
- Filesystem write grants include security changes inside writable roots.
  A command that explicitly changes the workspace ACL can persist that change;
  native policy continues to block protected-path and outside writes. The
  sandbox itself performs no ACL or label changes.

Switching to PSEC does not undo ACLs or labels applied by earlier Wingman
versions. Those versions did not retain original descriptors, so exact automatic
restoration is unavailable.

See [reviewing changes](reviewing-changes.md) to inspect or undo a turn.
