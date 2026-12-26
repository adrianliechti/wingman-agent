# Runtime dependencies

The built-in agent handles file reads, edits, globbing, search, diffs, staging,
commits and linked worktrees in process. In particular, worktree creation,
snapshotting, patch review, three-way merge, recovery and cleanup do not
require the Git executable. Wingman uses go-git v6 (currently a beta) and
Go filesystem APIs. There is no fallback to a Git command. A file search
does not require ripgrep. The packaged web UI includes its assets, and
the built-in browser uses Scout.

The following integrations can start other programs. The table excludes
commands requested through the agent's shell tool, which depend on the
commands and environment you choose.

| Feature | What may run |
| --- | --- |
| Desktop startup | The app starts its own executable as a local host. On Unix it also tries an interactive login shell (`$SHELL`, default `/bin/zsh`) to recover the user's `PATH`. Failure is nonfatal, with a five-second timeout. |
| Git remote authentication | HTTPS can use a configured helper or the platform's credential helper, such as `git-credential-osxkeychain`, `git-credential-manager` or `git-credential-libsecret`. Wingman runs a named helper directly. An explicitly configured `!` helper script needs `sh`. SSH uses go-git's transport and may need a running SSH agent. Local repository operations need none of these. |
| External agents | The selected executable, such as Claude Code, Codex, Pi, Antigravity or a configured ACP command, and its own runtime. The Claude Desktop integration can use `pgrep`, `open` and `osascript` on macOS or PowerShell on Windows. |
| Language navigation | An installed language server for the language in use, such as `gopls`. |
| MCP and hooks | Configured stdio server commands and approved command hooks, including their interpreters. HTTP integrations do not need a local server executable in Wingman. |
| Integrated terminals and terminal shortcuts | The chosen shell or command. This is separate from the model's shell tool. |
| Open a URL or reveal a file | `open` on macOS, `xdg-open` on Linux, `rundll32` or `explorer.exe` on Windows. A web server can also be used by opening its URL manually. |
| Terminal clipboard | macOS uses `pbcopy`, `pbpaste` and `osascript`. Linux can use Wayland's `wl-copy` and `wl-paste`, or X11's `xclip` or `xsel`. Windows uses PowerShell. WSL paths can use `wslpath`, and tmux sessions can use `tmux`. |
| Terminal audio | Playback uses `afplay` on macOS or PowerShell on Windows. Linux supports PipeWire (`pw-play`, `pw-record`), PulseAudio (`paplay`, `parecord`) and ALSA (`aplay`, `arecord`). |

User-configured commands, external agents and their scripts can have their
own dependencies, including Git. OS libraries, a browser or desktop webview,
and a model endpoint are separate from the command-line tools above.

## Development and verification

The Go tests below clear `PATH` inside the test process. Setup and all linked
checkout operations use the embedded implementation.

```sh
go test -count=1 -run 'Test(WorktreesWithoutExecutables|WorktreeCleanupChecksContents|WorktreeLargeReview|WorktreeReviewLinks|CheckoutObjectFormats|NamedWorktreeLineEndings|ReviewIgnoresUnrelatedFiles|AgentApply|WorktreeCommands|RecoverAgentByWorktreeID|WorktreeWindow|WorktreeReviewAPI|WorktreeDesktopRestoresWindow|LauncherWorktrees|RepairSetupWithoutExecutables)' \
  ./pkg/worktree ./pkg/code/agent ./cmd/wingman ./server ./app ./bench/acpflow
```

Other interoperability tests intentionally compare the result with installed
Git and skip if it is unavailable. Building the UI and running browser tests
use Node, npm and Playwright. The [coding benchmark](../bench/acpflow/README.md)
uses Go for its external verifier and an installed CLI when measuring an
external agent. Its repository fixtures and index checks use go-git.
