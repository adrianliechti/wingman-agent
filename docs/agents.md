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

### For agents

Agents that edit in parallel, or build and test while others edit, can work in
a private [Git worktree](https://git-scm.com/docs/git-worktree). Wingman decides
this per agent; you can ask for it ("use a worktree for each"), and a custom
agent in `.wingman/agents/` always gets one with `isolation: worktree` in its
front matter.

- The copy holds your files as they are, uncommitted and untracked ones
  included. Files that Git ignores are left out.
- Nothing changes in your project until the lead applies the agent's work.
  Files that changed on both sides are merged. A file with conflicts is left
  alone and reported, and the agent's version is kept.
- The copy is removed when the agent finishes. Work that was not applied stays
  in the repository under `refs/wingman/agents/`, so `git log --all` shows it.
  `wingman worktree list` lists it, and `wingman worktree remove` deletes it.

Commits, branches and pushes stay yours: applied work arrives as uncommitted
changes.

### For a session

```bash
wingman --worktree login-fix        # or -w
wingman exec -w login-fix "Fix the login test"
```

The session works in a checkout of its own, on the branch `wingman/login-fix`
that starts at your current commit. The same name opens it again. A worktree
without changes is removed when the session ends; otherwise Wingman prints
where your work is and how to continue it. Sessions of all worktrees of a
repository share one list, so you can resume them from any of them.

```bash
wingman worktree list
wingman worktree remove login-fix
```

`remove` refuses a worktree that is in use or holds uncommitted files, unless
you add `--force` for the files. The branch stays while it has commits that
exist nowhere else.

### Ignored files

List ignored files that a new worktree needs, such as `.env`, in
`.worktreeinclude` at the top of the repository. It uses the syntax of
`.gitignore`. Worktrees are kept in `~/.wingman/worktrees`.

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
