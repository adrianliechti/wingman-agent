# Wingman Agent

An AI coding assistant for your terminal and browser. Ask Wingman to explain a
codebase, fix bugs, write tests, or implement features. It can read and edit files,
run commands, and help you review changes.

- Work in a terminal UI or a browser with file previews, Git diffs, and terminals.
- Use an OpenAI-compatible API, OpenRouter, Ollama, or a Wingman gateway.
- Connect Claude Code, Codex, Pi, or an [external agent that speaks ACP](pkg/acp/README.md).
- Let the agent look up symbols with your installed language servers.
- Extend your workflow with skills, plugins, and MCP servers.

## Install

Wingman handles local Git operations, including linked worktrees, without a
Git executable. See [runtime dependencies](docs/runtime-dependencies.md) for
optional programs used by individual features.

### CLI

macOS and Linux, with a current Homebrew version:

```bash
brew install --cask adrianliechti/tap/wingman-cli
```

Windows (x64), with Scoop:

```powershell
scoop bucket add adrianliechti https://github.com/adrianliechti/scoop-bucket
scoop install wingman
```

To install from source with Go 1.27.5 or later, run the following command.

```bash
go install github.com/adrianliechti/wingman-agent/cmd/wingman@latest
```

### Desktop app

macOS 26 or later (Apple Silicon):

```bash
brew install --cask adrianliechti/tap/wingman-app
```

Windows (x64):

```powershell
scoop bucket add adrianliechti https://github.com/adrianliechti/scoop-bucket
scoop install wingman-app
```

### macOS signing

The app and CLI are self-signed. Each Homebrew cask checks the installed
identifier and certificate before clearing quarantine on that app or
executable. This skips Gatekeeper's first-launch check. Only install from
a tap you trust.

For local builds, run `task setup:signing` once to create a reusable
**Wingman Agent** identity in Keychain. You can also set
`WINGMAN_AGENT_MACOS_IDENTITY` to a signing certificate's 40-character
fingerprint. Run `task release -- --snapshot` to build both packages
without publishing.

`task release` requires the certificate pinned in
`scripts/macos-release-identity` and its private key on the release Mac.
Creating a new certificate with the same name gives it a different fingerprint.
To test release signing on a clean tag without uploading anything, run
`task release -- --skip=publish,announce`.

## Get started

Set up a model provider, then run Wingman in your project directory:

```bash
export OPENAI_API_KEY="your-api-key"
# For another OpenAI-compatible provider, also set its endpoint:
# export OPENAI_BASE_URL="https://your-provider.example/v1"

cd your-project
wingman
```

Without these variables, choose a provider with `/settings provider` in the
terminal UI.

Try asking: “Explain how this project works”, “Fix the failing tests”, or
“Add input validation to the signup form”. Risky actions are reviewed automatically before they run; you decide what the reviewer declines.
Use Plan mode to explore an approach before making changes.

The built-in agent runs shell commands in a sandbox with writes limited to the
workspace, project memory, and private session temporary storage. `TMPDIR`,
`TEMP`, and `TMP` point to that private directory. Tool cache settings are inherited,
including configuration in `go env -w` and `.npmrc`. Sandboxed commands run with
`GODEBUG=goindex=0`, so Go reads the host build cache it cannot write. The model
receives the actual writable roots and network policy, and redirects a cache into private
temp only when a command fails writing it (for example,
`npm ci --cache "$TMPDIR/npm-cache"`).
Private temporary files are reused within the session and removed on close.

To use an installed agent with its existing login and configuration:

```bash
wingman --agent codex
wingman --agent claude
wingman --agent pi
```

Sign in through that agent's own CLI first. The `claude` command uses Claude Code.
These agents use their own provider settings, including inherited environment
variables.

Sessions are saved automatically:

```bash
wingman --continue                 # Resume the latest session
wingman --resume <session-id>       # Resume a specific session
wingman --agent codex --continue    # Resume a native agent session
```

### Command help and completion

Run `wingman --help` to list commands and `wingman help exec resume` to
inspect a nested command. `wingman run --help` lists supported external
agents. Every argument after the agent name goes to its CLI, including
`--help`.

Load completion for your current shell with `source <(wingman completion bash)`
in Bash or `source <(wingman completion zsh)` in Zsh after `compinit`.

## Use the browser UI

```bash
wingman server
```

This opens the web UI at `http://localhost:9000` or another available port.
Use `--port 9001` to choose a port.

**Session** shows one conversation at a time. Start a new session or switch
between conversations in the list on the left. Hover over **Show sessions**
to peek at the list, or click to keep it open. Drafts and attachments stay
with their session.

Chat follows new output until you scroll up or expand a tool or thought.
Scroll back to the end or choose **Jump to latest** to resume. Sending a
message also returns to the end by default.

Consecutive tool calls share a summary that shows failures even when closed.
Open it to inspect individual commands and results. When a thought consists
of several headings, the latest one appears in the chat. Expand it to see
the earlier headings. Messages you send during a reply appear with their
attachments where they joined the conversation.

Images from your workspace appear inline in replies. Click an image to enlarge
it, or follow a file link to open it in the workspace. If an agent links a
PNG, JPEG, GIF or WebP screenshot in a temporary folder, you can view it in
the chat while the file exists. HTML files open in an interactive preview.
Links to a line of code open the source at that line. Web links open in your
browser.

Open **Settings** with the gear at the top right of the sidebar or press
`Ctrl+,` (`⌘,` on macOS). It's also in the application menu on macOS and the
**File** menu on Windows. On phones, open **Show sessions** first.
In **Appearance**, choose a theme and fonts for chat and code. Turn off
**Scroll to the bottom on send** to keep your place, or turn off **Virtualize
long chats** to make the entire transcript available to browser search and
screen readers. Your browser saves these appearance settings. Wingman saves
sidebar grouping, sorting and filters across windows on this computer.

**Usage** shows daily activity and tokens by model. **Total** counts requests
from all apps using the local Wingman gateway. It reads the daily counters in
`$WINGMAN_HOME/usage.json` without changing them. When a conversation is open,
you can switch to **Chat** for the turns and tokens reported by its agent.
One turn can include several requests.

Open **Search** with `Ctrl+K` (`⌘K` on macOS) to find sessions, files, code
and actions. Use `Ctrl+P` (`⌘P`) to search filenames or `Ctrl+Shift+F`
(`⇧⌘F`) to search file contents. Use the arrow keys to pick a result and
Enter to open it.

Use the panel button at the top right to open or hide the **Workspace**.
Choose **Files**, **Changes**, **Terminal**, **Browser**, **Design** or
**Background tasks**. The macOS app also has [Computer](#computer-use). The
**+** beside the tabs opens another view. Each terminal opens in its own tab.

On macOS, use `⇧⌘D` for Changes, `⇧⌘B` for Browser and `⌘J` to show or hide
the terminal. On Windows, use `Ctrl+Shift+D`, `Ctrl+Shift+B` and `Ctrl+Alt+T`.
When tabs run out of space, the chevron beside **+** lists the hidden tabs.
Use the arrow keys on a tab to switch views or Delete to close it.

In a terminal, double-click to select a word, triple-click to select a line
or hold Alt to select a block. Right-click to copy, paste, find or clear. Use
`Ctrl+Shift+C` and `Ctrl+Shift+V` (`⌘C` and `⌘V` on macOS, also `Ctrl+V` on
Windows) for the clipboard. On macOS, press `⌘F` to search the scrollback,
`⌘G` for the next match and `⇧⌘G` for the previous one. Press Escape in
Find to return to the shell.
**Terminal settings** controls the cursor shape, blinking, copy on select
and how many lines the terminal keeps. You can change these while a command runs.
Terminals show pictures of the kitty protocol, sixel and Powerline symbols.

Drag the divider to resize the split. With a tab open, **Enter fullscreen**
hides the conversation. **Hide workspace** keeps the tabs open. Closing the
last tab also closes the workspace panel. On phones, use **Back to session**
to return to the conversation.

On desktop, narrowing the window first hides the session list. Use **Show
sessions** to bring it up over your work. Below 560 px the workspace sits
under the chat. Use **↑ Chat** and **↓ Workspace** to switch between them,
or scroll between panes. Terminal and Browser keep their own scrolling.
See [desktop views and window sizes](docs/desktop-ui/README.md#window-sizes)
for examples at each transition.

In **Files**, type a filename in the tree filter, or start with `?` to
search file contents. For example, `? debug/elf` groups matching lines by
file. Select a filename to open its first match, or a line to jump to that
occurrence. Press Escape in the filter to return to the tree. Use `Ctrl+F`
(`⌘F`) to find text in the open file. Markdown opens as a preview.
Switch between **View** and **Code** to see rendered content or numbered
source lines. The **File view settings** menu controls word wrap, tab size,
preview tabs, indent guides, whitespace and scrolling past the end.

- PDF, Word, Excel and PowerPoint files open in Scout with page, slide or
  sheet navigation and zoom. Older DOC, XLS and PPT files need conversion.
  OpenDocument, RTF, EPUB and email files have an extracted text view.
- CSV, TSV and PSV tables detect commas, tabs, semicolons and pipes. You can
  change the separator and choose whether the first record is a header.
- JSON and JSONC have tree and graph views. Arrays and JSON Lines
  (JSONL or NDJSON) also open as tables. Large JSON Lines files use a
  sample for the tree and graph.
- The file viewer and the agent’s `read` tool support flat Parquet files
  with plain or dictionary values and uncompressed, Snappy, gzip or raw
  LZ4 pages. Unsupported encodings or codecs show a warning. Nested and
  encrypted files aren’t supported.

Tables render visible rows and a small buffer. Large delimited and JSON
Lines files are indexed on the host. Large tables load in file order,
with navigation in blocks of 500,000 rows for very long files. Sorting
is available when all rows fit in the preview. Tables show up to 100
columns and shorten long cells.

Drop files or folders on the tree to add them to the folder under the
pointer, or on the open file to add them to the project root. A name that
is already taken gets a new one, so nothing is overwritten. Drag a file
from the tree, or its name above the open file, to copy it to another app
or attach it to the chat. Images dropped on the chat are attached
directly. Other files and folders are added to the project root first.

In source files and diffs, hover over a line or select several lines and
choose **+**. Describe the change and press Enter to add a comment card to
the chat draft. You can collect several comments, remove individual cards
or add a message before sending. The agent receives each comment with its
file path, line numbers and selected code. To create a file, ask the agent
in chat and include the desired path.

After a turn edits files, select the [change summary](docs/reviewing-changes.md)
to inspect that turn in **Changes**. Select a file to jump to its diff.

Choose **Design** to create pages, slides and data dashboards on a
[canvas](docs/design.md) that you and the agent edit together. Any agent
that can edit the project files can use the canvas instructions.

### Shared tools for external agents

Wingman supplies Browser, Computer and [tools shared by a connected
client](docs/ahp.md) to Codex, Claude Code, Pi and other ACP agents that
accept MCP servers. Wingman starts a private `wingman_host` server for
the chat automatically. The agent may ask you to approve its use.
The standalone terminal UI has no browser tab or screen picker. A terminal
connected to an existing chat can use tools shared with that chat.

For automatically detected Codex, Claude Code and Copilot launches,
Wingman turns off their overlapping browser and computer integrations
where supported. For OpenCode it sets a browser deny rule and runs
each chat with shared tools in its own process. These changes apply
only to Wingman launches. Custom commands in `agents.json` and separately
installed extensions keep their own settings.

### Browser

Choose **Browser** in the workspace or **New Browser** in **Search** to open
[Scout](https://github.com/adrianliechti/scout) for the current chat. Enter an
HTTP or HTTPS address, including a local development server such as
`localhost:3000`. Scout runs in the desktop window or on the Wingman server
when using the web UI. File URLs are disabled in both.
The chat that opened the tab can read and control it. The tab shows **No agent
access** if its agent cannot. The agent gets the `browser` tool on its
next turn and can inspect the page, take screenshots, navigate, scroll, click
and fill forms. Hiding the workspace keeps the browser connected. Closing the tab or disconnecting ends access
and discards the browser session.

At the next turn the agent receives a short update when Browser or Computer
opens, sharing changes or a tab closes in its chat. It can tell which
tool to use and whether a window or display is shared. The update
omits page addresses, window titles, screenshots and permission details.

The desktop app uses native file and folder pickers, a Save dialog for
downloads, and the system clipboard for copy, cut and paste. The first
window in each process can draw Scout directly and play supported media.
Other windows use the same image stream as the web UI.

In **Browser settings**, choose **Viewport** to try a phone, tablet or fixed
desktop size. The preview scales to fit the workspace. **Responsive** follows
the pane again. The same menu can mute the tab, copy its link, save a JPEG
of the current viewport or open the address in your usual browser.

Pages can load from, link to and redirect to any site, including addresses on the
machine Scout runs on and its private network. Agent visits to new origins and
form interactions go through Wingman's review policy. For external agents
Wingman asks you to confirm these actions.

Use the `browser` tool's `read` action to read the current tab as Markdown
without reloading it. Use `find`, `offset` and `limit` for numbered excerpts.
Set `WINGMAN_BROWSER=view` to let the agent only read, scroll and take
screenshots of the tab, while you open pages, click and type. Set
`WINGMAN_BROWSER=off` to remove the browser.

The session list shows the sessions of every agent in the folder, with what
needs you first. In the desktop app it holds the sessions of every project, and
opening a session of another project moves the window there while all agents
keep running; see [sessions and recovery](docs/sessions.md#resume-a-conversation).

### Computer Use

In the desktop app for macOS or Windows, choose **Computer** in the
workspace or in **Search**, then **Choose window or display** and pick
one from the previews. Sharing starts as soon as you pick. Give the chat a task, for
example “Click the TextEdit document, type ‘Hello’ and leave it unsaved.”

**Picking a window or display allows control.** Wingman can click, type
and use shortcuts without asking again, which can send messages, delete
files or change settings. A shared display includes other apps,
notifications and Wingman itself. Screenshots go to the chat's model and
stay in the chat history. **Stop**, closing the tab or disconnecting
ends access for the chat. Hiding the workspace does not.

The tab shows the latest screenshot the agent took, with the pointer and
its numbered clicks, scrolls and drags drawn where they were aimed. The
history lists every step in this chat with its screenshot, including
keystrokes, app launches and failed steps. Select one to see what the agent
acted on. The built-in agent saves this history with the session. For
external agents, the Computer tab shows the steps recorded while the chat
is loaded. The external agent controls which results it saves to disk.
Typed text appears as a character count in the Computer tab.

Each batch of clicks and keystrokes goes to one visible window. Wingman
brings it forward and checks its focus before typing. On a display,
Wingman can open installed apps, and switching windows needs a new
screenshot.

On Windows, input moves the real pointer and goes to the window in front,
so leave the mouse and keyboard alone while the agent works. Wingman
checks the window before each step and stops if another one covers it or
takes the focus. A shared window does not include its separate dialogs;
share the display to use those. Windows blocks input to apps that run as
administrator, so the picker leaves them out, as it does Wingman itself and
minimized windows. No extra permission is needed.

On macOS, the previews need **Screen & System Audio Recording** in
**System Settings → Privacy & Security**. macOS asks the first time and may
want to reopen the app. Without that permission, **Use the macOS picker**
shares just the window or display you pick there.

macOS must also allow Wingman Agent to control the target. If it does
not, macOS asks after the pick and the Computer tab names the setting in
**System Settings → Privacy & Security**: **System & App Protection
Override** on macOS 27.3 and later, where **Choose Apps** selects the apps
to control, otherwise **Device Control & Data Access** or
**Accessibility**. Sharing starts when you return to Wingman. If macOS
later blocks an app, that action fails and the chat says why.

macOS ties these permissions to the app's signature. For builds from
source, run `task setup:signing` once so they survive a rebuild; see
[macOS signing](#macos-signing). Changing the signing identity may require
a fresh grant even if the switch looks enabled. If access stops working,
quit Wingman Agent, remove its stale entry in the affected privacy pane,
add the exact copy you run and select the target again.

The built-in agent uses the OpenAI Responses `computer` tool with the
Wingman gateway or a compatible endpoint. No MCP server is required.
Set `WINGMAN_COMPUTER_USE=function` for endpoints that support ordinary
function tools with image results. External agents use MCP and need a
model that can read images in tool results. If you configure Copilot CLI
with your own provider through environment variables, set
`COPILOT_PROVIDER_VISION=true` for a model that accepts screenshots.

Set `WINGMAN_COMPUTER=view` to let the agent take screenshots of what you
share without clicking or typing, or `WINGMAN_COMPUTER=off` to remove the tab.
View only needs no permission to control other apps. The tab shares only the
screen of the computer in front of you, not one of your other devices.

To test native input from a graphical session that already has permission,
run `WINGMAN_TEST_MAC_INPUT=1 go test ./app -run TestMacComputerInput -count=1`.
The test launches a temporary AppKit app, clicks a field in its second
window and verifies typed text and a keypress. On an unlocked Windows
desktop, set `WINGMAN_TEST_WINDOWS_INPUT=1` and run `TestWindowsComputerInput`.

To use Wingman in VS Code's Agents window, connect to the server's
[Agent Host Protocol endpoint](docs/ahp.md) at `ws://localhost:9000/ahp`, or run
`wingman host` for a host without the web UI that opens any project in your home
directory, at `ws://localhost:9100/ahp`.

To run agents on another device, such as a computer or a container, from the app
or the terminal, see [use Wingman on your other devices](docs/devices.md).

## Language servers

Wingman uses installed language servers to report diagnostics after agent
edits. A server starts when the agent first edits a file it handles, and
only if its command is on your `PATH` or in a usual tool
directory such as `~/go/bin`, `~/.cargo/bin`, or Homebrew's. After an agent
edit, the errors and warnings the server reports for the file within two
seconds are added to the edit result.

| Language | Command | Install, for example |
|----------|---------|----------------------|
| C/C++ | `clangd` | `brew install llvm` or `sudo apt install clangd` |
| C# | `csharp-ls` | `dotnet tool install --global csharp-ls` |
| Go | `gopls` | `go install golang.org/x/tools/gopls@latest` |
| Java | `jdtls` | `brew install jdtls` |
| Kotlin | `kotlin-lsp` | `brew install JetBrains/utils/kotlin-lsp` |
| Lua | `lua-language-server` | `brew install lua-language-server` |
| PHP | `intelephense` | `npm install -g intelephense` |
| Python | `pyright-langserver` | `npm install -g pyright` |
| Ruby | `ruby-lsp` | `gem install ruby-lsp` |
| Rust | `rust-analyzer` | `rustup component add rust-analyzer` |
| Swift | `sourcekit-lsp` | Included with Xcode and the Swift toolchain |
| TypeScript, JavaScript | `typescript-language-server` | `npm install -g typescript-language-server typescript` |

These definitions are those of Claude Code's code intelligence plugins. To add
or replace a server, put a plugin in `~/.wingman/plugins/` with a `.lsp.json`
file, or an `lspServers` entry in its `plugin.json` or
`.claude-plugin/plugin.json`, in Claude Code's format. A Claude Code plugin
directory works as it is:

```json
{
  "zls": {
    "command": "zls",
    "extensionToLanguage": { ".zig": "zig" }
  }
}
```

`command` and `extensionToLanguage` are required. `args`, `env`,
`initializationOptions`, `settings`, `workspaceFolder`, `startupTimeout`,
`shutdownTimeout`, `requestTimeout`, `restartOnCrash`, `maxRestarts`, and
`diagnostics` (`false` keeps them out of edit results) are optional;
`transport` is accepted and has no effect. Each
file extension has one server: a plugin's server takes it from a built-in one,
and a server with the name of a built-in one replaces it. Language servers of
a plugin inside a project are not started, so that a repository cannot choose
a command to run.

## Everyday controls

In the terminal UI, use `@` to attach files and `Ctrl+P` to find commands.

| Shortcut or command | Action |
|---------------------|--------|
| `Enter` | Send a message |
| `Shift+Enter` or `Ctrl+J` | Insert a new line |
| `Alt+Enter` | Queue a follow-up |
| `Tab` | Switch between Agent and Plan mode |
| `Shift+Tab` | Toggle unattended mode |
| `Ctrl+P` | Open or close the command picker |
| `Ctrl+O` | Open or close the transcript |
| `Ctrl+Q` | Manage queued follow-ups |
| `Ctrl+V` | Paste into the focused input |
| `Ctrl+Y` | Copy the last response |
| `Escape` | Cancel the current response or close a menu |
| `Ctrl+C` | Clear the draft, interrupt work, or close a menu |
| `Ctrl+C` twice with an empty draft | Exit |
| `/model` | Choose a model and reasoning effort |
| `/settings` | Change model, effort, mode and unattended, and set up the provider, MCP, plugins and devices |
| `/agent` or `/plan` | Switch to Agent or Plan mode |
| `/agents` | Watch agents and view scheduled tasks |
| `/chat` | Add another chat as context for the next message |
| `/btw <question>` | Ask a side question; the answer stays out of the conversation |
| `/diff` | Review working tree changes |
| `/mcp` | Show MCP servers, their state, and their tools |
| `/skills` | Show available skills and where each comes from |
| `/plugins` | Show installed plugins and what each adds |
| `/help` | Browse commands and skills |

See [sessions and recovery](docs/sessions.md) for queues and drafts, and
[reviewing changes](docs/reviewing-changes.md) for validation and undo.

Start a session in a Git worktree of its own with `wingman --worktree NAME`.
In a new desktop chat, choose **Turn on worktree** and pick **Start from**
in the branch menu. The first message creates the checkout. In the web or
desktop app, choose **Changes → … → Worktrees** or **Manage worktrees**
in **Search** to open an existing checkout or review saved agent changes.
[Agents, worktrees and monitoring](docs/agents.md) explains this, parallel
agents, and how to have Wingman watch a command.

Use `/init` to create project instructions and `/review` to review changes in the current session.

## Run a prompt from a script

```bash
wingman exec "Summarize this project"
git diff | wingman exec "Review this diff for bugs"
wingman exec "Generate release notes" > release-notes.md
```

`exec` runs unattended: it approves actions automatically and does not wait for
questions. Piped input becomes context for the prompt. The final response goes
to stdout; add `--debug` for progress and tool details on stderr.

`exec` connects your MCP servers before it starts. A server that cannot be
reached is reported on stderr and to the model, and the run goes on without
it. Servers from a project's `mcp.json` connect once you have opened the
project in `wingman` and approved them.

```bash
wingman exec --json "Extract project metadata"
wingman exec --schema ./project.schema.json "Extract project metadata"
wingman exec resume --last "Implement the first suggestion"
```

`wingman e` is a short form of `wingman exec`. Use `--` before a prompt
that starts with a dash or consists of the word `resume`, for example
`wingman exec -- resume`. Use `--ephemeral` to delete a new session after
the run. Existing sessions are kept when you use `exec resume`.

See the [non-interactive examples](examples/non-interactive/README.md) for structured output.

## Configure your provider

The built-in Wingman agent reads provider settings from environment variables:

| Variable | Purpose |
|----------|---------|
| `OPENAI_API_KEY` | API key for OpenAI or a compatible provider |
| `OPENAI_BASE_URL` | API endpoint; defaults to `https://api.openai.com/v1` |
| `OPENROUTER_API_KEY` | Use OpenRouter |
| `OLLAMA_HOST` | Use a local or remote Ollama server |
| `OLLAMA_API_KEY` | Ollama API key; uses Ollama Cloud when no host is set |
| `WINGMAN_URL` | Wingman gateway URL |
| `WINGMAN_TOKEN` | Gateway authentication token, if required |
| `WINGMAN_MODEL` | Default model; also selectable with `/model` |
| `WINGMAN_MODEL_UTILITY` | Model for short internal requests, including completion checks when the decision model is empty |
| `WINGMAN_MODEL_DECISION` | Optional deployment for the OpenAI Decisions API, for example `gpt-6-luna` |
| `WINGMAN_EFFORT` | Reasoning effort; also selectable with `/model` |
| `WINGMAN_MODEL_TRANSCRIBE` | Optional model for microphone dictation |
| `WINGMAN_MODEL_REALTIME` | Optional Realtime API model for voice conversations |
| `WINGMAN_SHELL` | `off`: do not let the built-in agent run commands |
| `WINGMAN_VOICE` | `off`: disable dictation and voice conversations |
| `WINGMAN_BROWSER` | `view`: agents see the browser tab but cannot open pages, click or type; `off`: no browser tab at all |
| `WINGMAN_COMPUTER` | `view`: agents see a shared window or display but cannot click or type; `off`: no Computer tab at all |
| `WINGMAN_RELAY` | `off`: do not let this device use [your other devices](docs/devices.md), or them use it |

Provider priority is `WINGMAN_URL`, `OPENAI_API_KEY`, `OPENROUTER_API_KEY`,
Ollama, then the provider chosen with `/settings provider` in the terminal UI. That
choice also counts for the desktop app and other commands once they start again, and
is stored with its key in `~/.wingman/provider.json`, which only you can read. With
none set, Wingman uses `http://localhost:4242/v1`. A gateway must run
separately; `wingman server` starts the web UI.

Start voice with the send button in an empty web or desktop composer, or run
`/voice` in a local terminal. A separate speech model passes tasks to the
current chat agent, with the same tools, subagents and permissions as typed
requests. Try “Ask a subagent to review my changes without editing.” With a
[Browser tab](#use-the-browser-ui) open in that chat, ask “What's the headline
on this page?” For [Computer Use](#computer-use), share a window or display
and ask “What do you see?”

Spoken corrections steer running work. Status questions use a read-only tool
without adding a chat message or steering the task. While voice is connected,
Wingman summarizes completed turns aloud, including work started in chat.
Escape ends voice, and work continues unless you ask to cancel it.

The provider must support the OpenAI Realtime API over WebSockets, including
server VAD with `create_response: false` and per-response `tool_choice` and
`instructions` overrides. Wingman
discovers models with `realtime` in their name, or you can set
`WINGMAN_MODEL_REALTIME=gpt-realtime-2.1`. GPT-Live uses a different protocol.
The web UI streams audio and supports speech interruptions and microphone mute.
Terminal playback buffers and queues spoken answers. It pauses microphone
forwarding during playback and briefly afterward to prevent speaker audio from
being treated as user input; listening resumes automatically. Use `/voice headphone`
with headphones to keep listening during playback and allow spoken interruptions.
Playback uses `afplay` on macOS, PowerShell on
Windows, or `pw-play`, `paplay`, or `aplay` on Linux. Microphone access is required;
remote SSH terminals do not capture the remote machine's microphone.

To route another coding CLI through your Wingman gateway, use
`wingman run codex`, `wingman run pi`, or another target from `wingman run --help`.
Run `wingman --help` for the full command list and `wingman <command> --help`
for command options.

## Customize your workflow

- **Project instructions** — Choose **Project instructions** in a new desktop
  session or add `AGENTS.md` to your project root. Include build commands,
  conventions, and other guidance. Wingman reads instructions from the
  Git root through the working directory, with more specific
  rules taking precedence. Outside Git it checks only the working directory.
  Put rules for subdirectories in the root file so they apply when you work
  from the root.
- **Skills:** put reusable workflows in `.wingman/skills/<name>/SKILL.md`, or in
  `~/.wingman/skills/` to use them across projects. Invoke them with `/<name>`.
  Wingman combines personal skills from `~/.wingman/skills/`, `~/.agents/skills/`,
  and `~/.claude/skills/` in that order. The first matching name wins. Skills
  synced by Claude apps under `~/.claude/skills/synced/` are excluded.
- **Plugins:** place a plugin directory in `.wingman/plugins/` or
  `~/.wingman/plugins/` to add its skills, MCP servers, and hooks. A plugin in
  `~/.wingman/plugins/` can also add [language servers](#language-servers).
  In the terminal UI, `/settings plugins` installs personal plugins from a Git
  repository and removes them.
- **Custom agents:** add specialist instructions in `.wingman/agents/*.md` or
  `~/.wingman/agents/`. With `isolation: worktree` in its front matter, an agent
  works in a [private worktree](docs/agents.md#worktrees).

Wingman lists your project, personal, and plugin skills in the model prompt.
The only built-in listed is `skill-creator`. Ask Wingman to create, improve, or
install a skill in plain language, or invoke `/skill-creator` or `$skill-creator`.
For example, `/skill-creator install the skill from ../shared/skills/checklist`
installs it in this project. Ask for a personal installation to use it across projects.
The built-ins `/init`, `/simplify` and `/review` run only when invoked with
`/` or `$`. The desktop and web apps also offer `/design` for the canvas.
Use `/skills` in the terminal UI to see the skills available there.

`/review` covers local changes, a base branch, a commit, or a specific request
such as `/review create a threat model for the login flow` or
`/review triage findings.json`. The skill asks the agent to leave code unchanged
unless you explicitly request fixes. It uses the current session’s tools and
permissions. For enforced read-only access, switch to plan mode first.

Connect an MCP server from the command line:

```bash
wingman mcp add remote https://mcp.example.com/mcp
wingman mcp list
wingman mcp remove remote
```

Add `--scope project` to save a server in the project's `mcp.json`. Personal
servers are stored in `~/.wingman/mcp.json`. Servers that require OAuth open a
browser for sign-in.

In the web and desktop UI, **Settings → MCP** adds, edits, and removes servers,
signs in to them, and switches them on or off for the current project. Changes
apply right away, without a restart. After editing `mcp.json` yourself, select
**Reload** there. These servers are for the Wingman agent; other agents use
their own MCP settings.

In the terminal UI, `/settings mcp` adds and removes personal servers, signs in to
servers, and switches them on or off for the current project.

To see which servers are connected and the tools each one offers, run `/mcp`
in the terminal UI. A server that failed to start is listed with its error.
Use `/plugins` and `/skills` to see installed plugins and available skills.

See [configuration examples](examples/README.md) for ready-to-copy skills,
plugins, custom agents, and MCP settings. Wingman stores its settings and sessions
in `~/.wingman`; set `WINGMAN_HOME` to choose another location.

## Test on Windows 11 Arm64

On an Apple Silicon Mac, install Homebrew QEMU (`brew install qemu`), Go, Task,
Python 3, and Node.js with npm. Supply an English (US) Windows 11 Arm64 ISO
containing the Pro edition and a VirtIO driver ISO containing `viostor` and `NetKVM` for Windows
11 Arm64. [Windows installation media](https://www.microsoft.com/en-us/software-download/windows11arm64) · [VirtIO driver downloads](https://github.com/virtio-win/virtio-win-pkg-scripts#downloads)

```bash
WINDOWS_ISO="$HOME/Downloads/Windows11-arm64.iso" \
VIRTIO_ISO="$HOME/Downloads/virtio-win.iso" \
task lab:windows:test
```

The first run installs Windows Pro unattended, accepts its setup license terms,
and uses Windows Update to install OpenSSH. The guest signs in its dedicated
test user at boot. The VM gets four CPUs, 8 GiB of RAM,
and an 80 GiB sparse disk. Later runs reuse the installation and rebuild Wingman
and its embedded web UI from the current checkout. The shell tests need a Windows
build with PSEC 1.0 and native denied paths. [Windows sandbox requirements](docs/sessions.md)

| Command | What it does |
| --- | --- |
| `task lab:windows` | Boot the VM and copy the Arm64 CLI and desktop app to `C:\wingman-lab`. |
| `task lab:windows:test` | Run CLI script, agent edit-and-undo, ConPTY, desktop launcher and sandboxed PowerShell tests in the guest. A failing guest test fails the task. |
| `task lab:windows:ssh` | Open a PowerShell session in the running VM. |
| `task lab:windows:stop` | Shut Windows down and keep the disk for next time. |

For a desktop check, run these commands from the repo on your Mac, then paste
the password into Screen Sharing.

```bash
pbcopy < .windows-lab/vm/vnc-password
open vnc://127.0.0.1:5916
```

If Windows asks you to sign in, use `wingman` and the password in
`.windows-lab/vm/password`. Launch `C:\wingman-lab\Wingman Agent.exe` from
Explorer. SSH and VNC listen on loopback.

The lab runs the sandbox tests in the signed-in user's desktop. On Windows build
26300.9457 the same PowerShell sandbox exits with `0xc0000142` when launched
from the SSH service session.

To try a real agent turn, open a project folder in PowerShell on the guest desktop,
configure your model provider there, and run `C:\wingman-lab\wingman.exe`.
For Ollama running on the Mac, set `$env:OLLAMA_HOST = 'http://10.0.2.2:11434'`
in that shell.
