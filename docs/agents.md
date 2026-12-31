# Agents, worktrees and monitoring

This page describes how the built-in Wingman agent works with the agents it
launches, how it keeps parallel work apart, and how it learns of what happens
outside its own turn.

## Messages between running agents

An agent that runs in the background can write to the agent that launched it,
and to the others beside it, while all of them work. It asks for a decision and
waits for the answer, or warns that it is about to edit a file another agent
needs too. The lead reads a message before its next step, and at once when it
is waiting for its agents. An idle session starts a turn for it.

The lead can write to a running agent as well, without stopping it. A finished
agent resumes with what it knew before.

## Worktrees

Wingman uses go-git to create and manage linked checkouts. The repository
needs at least one commit. You can use these controls without a Git executable.

### For agents

Agents that edit in parallel, or build and test while others edit, can work in
a private [Git worktree](https://git-scm.com/docs/git-worktree). Wingman decides
this per agent; you can ask for it ("use a worktree for each"), and a custom
agent in `.wingman/agents/` always gets one with `isolation: worktree` in its
front matter.

- The copy holds the working versions of your files, including staged,
  unstaged and untracked edits. The source index stays intact. Ignore
  patterns apply unless you [include a file](#ignored-files). A snapshot
  can carry up to 256 MiB of untracked files.
- Nothing changes in your project until the lead applies the agent's work.
  Files that changed on both sides are merged. A file with conflicts is left
  alone and reported, and the agent's version is kept.
- The copy is removed when the agent finishes. Work that was not applied stays
  in the repository under `refs/wingman/agents/`. It survives a restart and
  the task leaving the recent history. All checkouts of the repository share
  these references.

### Recover agent changes

Open **Changes → … → Worktrees**, or choose **Manage worktrees** in **Search**.
The list and review open directly in the Changes tab. Use its back arrow to
return to the list and then to the usual diff.
A finished agent with saved edits also has a **Review worktree changes**
button in its task tab.

1. Pick **Review** next to the agent. **Recover and review** first saves an
   interrupted checkout and removes its temporary copy. Running agents keep
   their checkout locked.
2. Review how each file would change in this workspace. For a conflict,
   the diff shows the agent's original edit. Conflicts and protected files
   are skipped. Binary and large files need an
   explicit selection.
3. Apply the selected files as uncommitted edits. Rerun your checks on the
   combined result. If a reviewed file changed, refresh and review it again.
   Unselected changes stay pending. Closing the dialog keeps them too.
4. Choose **Discard all…** only to forget the remaining saved changes. It
   asks for confirmation and leaves previously applied files alone.

You can also recover from the command line. Substitute the ID from the list.

```bash
wingman worktree list
wingman worktree diff abcde123-9876
wingman worktree apply abcde123-9876 src/login.go
wingman worktree apply abcde123-9876
```

`diff` shows the original patch. `apply` without paths selects everything
inside the current directory. It leaves conflicting files pending, reports
them and exits with a failure status. From a subdirectory, use the repository
root to see and apply changes elsewhere. Eight-character task IDs work when
they identify exactly one saved result. The lead agent can use `agent_apply`
with `preview: true` to inspect a patch before applying it.

To delete an agent's saved work from the CLI, use
`wingman worktree remove --force abcde123-9876` with the full ID. This
discards **all** its remaining files, including those outside a subdirectory.

### For a session

```bash
wingman --worktree login-fix        # or -w
wingman exec -w login-fix "Fix the login test"
```

The session works in a checkout of its own, on the branch `wingman/login-fix`
that starts at your current commit. Uncommitted edits stay in the original
workspace. The same name reopens the checkout or its retained branch.
The CLI removes a clean worktree when the session ends if its commits are
already held elsewhere. Otherwise Wingman prints where your work is and how
to continue it. Sessions of all worktrees of a
repository share one list, so you can resume them from any of them.

In a new desktop chat, open a Git project with a commit. Open the branch
menu below the message and turn on **Worktree**. The current branch is
selected by default, or the current commit if HEAD is detached. Edit
the suggested name or choose **Start from** to pick a different local branch.
Wingman creates `wingman/<name>` when you send the first message or start
a voice conversation.
Dictation only fills the draft. The original checkout keeps its branch and
uncommitted edits. If a checkout or retained branch already uses the name,
choose a different one.

Attached workspace paths refer to the files on the chosen branch. If an
attachment is missing there, Wingman opens the checkout and keeps the
first message as a draft. Add the file to that checkout or remove the
attachment, then send again.

In both apps, **Changes → … → Worktrees → New worktree** can create a
checkout immediately. Choose a starting branch, enter a name, then choose
**Create and open**. Use **Open** on an existing row to resume that checkout.

From a linked session, **Original workspace** returns to the source folder.
**Review in original workspace** takes you straight to the file preview.
You can also open **Worktrees** in the destination and choose **Review**.
The preview includes commits since the common ancestor and work in progress.
Check the files you want and choose **Apply**. Wingman skips conflicts and
checks the preview again before writing. The selected edits appear in the
destination as uncommitted changes. The linked checkout and branch stay intact.

Archiving a chat leaves its named worktree on disk. Remove it separately
from **Worktrees** when it is clean and inactive. See the
[worktree review flow](desktop-ui/README.md#worktrees) for an example.

```bash
wingman worktree list
wingman worktree remove login-fix
```

`remove` refuses a worktree that is in use or locked. The CLI also refuses
uncommitted changes or unreferenced detached commits unless you add
`--force`. The branch stays while it has commits that exist nowhere else.

### Ignored files

List ignored files that a new worktree needs, such as `.env`, in
`.worktreeinclude` at the top of the repository. It uses the syntax of
`.gitignore`. Ignored files are never part of a saved agent result, and
are deleted with the worktree. Keep important data elsewhere. Worktrees
are kept in `~/.wingman/worktrees` or under the configured `WINGMAN_HOME`.

## Changes in the repository

Wingman notices when the repository moves while a session is open: another
branch, new commits, a rebase or merge that starts or ends. Before its next
step the agent is told what moved, which commits are new and which files
differ, unless it made the change itself. The terminal shows the branch in its
footer, and the browser refreshes its changes.

## Monitor a command

Ask Wingman to watch something: "run the dev server and tell me when it logs an
error", or "watch the CI run and fix what fails". It runs a command that prints
a line per event and names the pattern of the lines that matter. The command
keeps running in the background, and a matching line starts a turn, also when
the session is idle.

Lines that follow each other arrive together. Output that keeps matching is
reported at growing intervals, from ten seconds up to five minutes. The
browser's list of background work shows what a command is watched for, and you
can stop it there.

A command lasts as long as Wingman runs. For something that must survive a
restart, ask for a schedule. `wingman exec` ends with its answer, so nothing
wakes it afterwards.

## Use another chat

Wingman can search and read the other chats of the same project. Refer to one
("what did we decide about the port?") and it looks it up.

To add a chat to a message yourself, run `/chat` in the terminal, or choose it
from **Add context** (`+`) in the browser. The model reads the conversation as
it is when you send the message. When a chat is too long, its latest turns are
kept.

In both cases it reads what you and the agent said, without the output of
tools. Approvals and instructions in another chat do not apply to the current
one.
