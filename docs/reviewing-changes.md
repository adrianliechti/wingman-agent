# Reviewing changes

Use `/diff` in the terminal UI or **Changes** in the desktop or web workspace to
inspect the working tree. In a Git repository, the **…** menu in the
**Changes** toolbar holds **Pull**, **Push** and **Worktrees**, and collapses or
expands all files.

Files open expanded in one scrolling diff. The file list follows as you
scroll. Select a file to jump to it, or select an unchanged line count to
see the surrounding code. Use **Show change list** to open the list in a
narrow workspace. **Commits** below the list lets you inspect a commit in the
same view; choose **Uncommitted changes** to return to the working tree.

If a file has both staged and unstaged edits, it appears twice. **Staged
Changes** shows what the next commit will include. **Changes** shows the
edits still in your working tree.

After a built-in agent turn edits files, the conversation shows the number of
files changed and the lines added and removed. Select the summary to open
that turn in **Changes**, or select a file to open its diff directly. **Show
more** expands the list. The diff uses the versions recorded during the turn,
so later edits do not change it. Choose **All changes** to return to the
working tree.

## Desktop review

Open the scope menu at the start of the toolbar. **Uncommitted changes**
shows the index and working tree. **All changes** includes commits from
the common ancestor with a local branch. Use **Compare against** to pick
another branch without checking it out. A new [worktree](agents.md#for-a-session)
opens on **All changes** against its starting branch. If that branch has been
deleted, Wingman uses the original starting commit. Switch to **Uncommitted
changes** to stage files or commit.

- Use **Find in changes** (`⌘F` or `Ctrl+F`) to search paths and changed lines.
  Enter moves forward, Shift+Enter moves back and Escape closes Find.
- Open **…** to switch between unified and side-by-side diffs, wrap lines,
  hide whitespace changes or move the file list. The list normally sits on
  the right in a split view and the left in fullscreen. Below 640 px it opens
  over the diff. Side-by-side needs 480 px of space for the diff itself.
- Use the circle in a file header to mark it as viewed. A new revision
  clears that mark. The file menu can show the whole file, open it, copy
  its path or attach it to the conversation.
- Use **… → Worktrees** to [review and apply selected files](agents.md#recover-agent-changes)
  from another checkout. The back arrow returns to Changes.

## Ask for a change

In a diff or source view, choose **+** beside a line. To include a range,
select the code first and use **+** on a selected line. Press Enter to send
the request to the current chat, Shift+Enter for a new line or Escape to
cancel. Sending a comment leaves any draft in the main composer intact.

Right-click a line for **Attach as context**, **Add comment**, **Suggest
change** or **Copy**. Attaching adds the snippet to your draft. A suggestion
goes to the agent for application. A removed line refers to the original
version of the file.

## Check the result

Expand the validation result below a turn to see commands and their exit
codes. Checks that ran before the latest edits are marked outdated. Run the
relevant checks again after changing the code.

A validation result records a command's outcome. Review the diff and choose
checks that cover the behavior you asked to change.

For Git repositories, stage the intended changes and use the sparkle button by
the commit box to draft a commit message. Review the message before committing.

## Undo tracked edits

Choose **Undo** on the change summary to restore files to their pre-turn
contents, including uncommitted changes that existed before the turn.

Undo checks all affected files first. If a file has changed again or the edit
history is incomplete, it refuses the operation so you can resolve the conflict.
If an interrupted rollback leaves a backup, the error shows its location.

Turn review covers the built-in edit and delete tools and synchronous child agents. Shell
commands, external tools, detached tasks, and native agents can change files
outside that record. Use Git diffs to inspect the complete working tree. Older
sessions without edit records cannot offer turn undo.

## Set task limits

Limit a built-in agent turn with environment variables:

```bash
export WINGMAN_TASK_MAX_TOKENS=200000
export WINGMAN_TASK_TIMEOUT=20m
wingman
```

Zero or unset disables the corresponding limit. Token usage counts input plus
output, and an in-flight response can exceed the remaining allowance. Inline
helpers share the turn's limit; detached tasks have separate limits. Native
agents use their own limits.

See [sessions and recovery](sessions.md) for stopping work, paused queues, and
recovering unsent input.
