# Wingman Agent

An AI coding assistant for your terminal and browser. Ask Wingman to explain a
codebase, fix bugs, write tests, or implement features. It can read and edit files,
run commands, and help you review changes.

- Work in a terminal UI or a browser with an editor, Git diffs, and terminals.
- Use an OpenAI-compatible API, OpenRouter, Ollama, or a Wingman gateway.
- Connect the installed Claude, Codex, and Pi CLIs, or an external agent that speaks ACP v2.
- Get code navigation from the language servers you have installed.
- Extend your workflow with skills, plugins, and MCP servers.

## Install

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

macOS 14 or later on Apple Silicon

```bash
brew install --cask adrianliechti/tap/wingman-app
```

Homebrew installs the self-signed app from the release ZIP. Developers
installing the cask don't need a certificate or a signing step. The app
isn't notarized by Apple. The cask removes its download quarantine attribute.

Windows (x64):

```powershell
scoop bucket add adrianliechti https://github.com/adrianliechti/scoop-bucket
scoop install wingman-app
```

## Get started

Set up a model provider, then run Wingman in your project directory:

```bash
export OPENAI_API_KEY="your-api-key"
# For another OpenAI-compatible provider, also set its endpoint:
# export OPENAI_BASE_URL="https://your-provider.example/v1"

cd your-project
wingman
```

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

Sign in through that agent's own CLI first. These agents use their own provider
settings, including inherited environment variables.

Sessions are saved automatically:

```bash
wingman --continue                 # Resume the latest session
wingman --resume <session-id>       # Resume a specific session
wingman --agent codex --continue    # Resume a native agent session
```

## Use the browser UI

```bash
wingman server
```

Opens the web UI at `http://localhost:9000`, or another available port. Use
`--port 9001` to choose a port. The UI includes chat, an agent picker, a file
editor, changes, and terminals. Select code to chat about it or preview an AI
edit.

Select **New → Browser** or **New Browser** in the command palette to open
[Scout](https://github.com/adrianliechti/scout) for the current chat. Enter an
HTTP or HTTPS address, including a local development server such as
`localhost:3000`. Scout runs in the desktop window or on the Wingman server
when using the web UI. File URLs are disabled in both.
The **Shared** button returns to the chat that can read and control this tab.
The built-in agent gets the `browser` tool on its next turn and can inspect the
page, take screenshots, navigate, scroll, click and fill forms. Closing the tab
or disconnecting ends access and discards the browser session.

The built-in agent receives a short update when Browser or Computer
opens, sharing changes or a tab closes in its chat. It can tell which
tool to use and whether a window or display is shared. The update
omits page addresses, window titles, screenshots and permission details.

The desktop app uses native file and folder pickers, a Save dialog for
downloads, and the system clipboard for copy, cut and paste. The first
window in each process can draw Scout directly and play supported media.
Other windows use the same image stream as the web UI.

The address bar allows requests to the origin you enter for the life of the
tab. A page can redirect to HTTPS or between the bare domain and its
`www` address on standard ports. Agent visits to new origins and form
interactions go through Wingman's review policy. Other origins, including
embedded resources, stay blocked until visited directly. External
agents can use their own tools but cannot drive this tab.

Use the `browser` tool's `read` action to read the current tab as Markdown
without reloading it. For independent reads, `fetch` opens the URL directly in
a fresh Scout browser. Scout handles redirects, cookies and page scripts for
that read. The page can only make same-origin GET and HEAD requests. Both
tools support `find`, `offset` and `limit` for numbered excerpts. `fetch`
also reads images, documents and plain text. Set `WINGMAN_DISABLE_WEBFETCH=1`
to disable both agent tools.

The session list shows the sessions of every agent in the folder, with what
needs you first. In the desktop app it holds the sessions of every project, and
opening a session of another project moves the window there while all agents
keep running; see [sessions and recovery](docs/sessions.md#resume-a-conversation).

Code navigation in the editor, and for the agent's `lsp` tool, comes from the
[language servers](#language-servers) on your `PATH`.

For access from a phone or another computer, see [remote web access](docs/remote-control.md).

To use Wingman in VS Code's Agents window, connect to the server's
[Agent Host Protocol endpoint](docs/ahp.md) at `ws://localhost:9000/ahp`, or run
`wingman host` for a host without the web UI that opens any project in your home
directory, at `ws://localhost:9100/ahp`.

### Computer Use

Choose **+ → Computer** or **Computer** in the command palette in the
macOS desktop app. Select the target, then give the associated chat a task.

- **Window** is the default. Choose a window in macOS, check the local
  preview, then choose **Start sharing**. For example, open a blank
  TextEdit document and ask “Click the document, type ‘Hello’ and leave
  it unsaved.” Wingman brings the selected document forward and checks
  its focus before sending input.
- **Entire Display** can include other apps, Wingman itself and notifications.
  Hide sensitive content and move Wingman away from the area you want to
  control. Check the preview and choose **Share entire display**. Wingman
  can open installed apps. Each batch of clicks and keystrokes goes to one
  visible window. Switching windows requires a new screenshot. If Wingman
  is in front, click a visible field in the target app before typing.

On macOS 15.2 and later the system picker authorizes the selected content.
The local preview starts capture, and the chat gets access only when you
confirm sharing. On macOS 14 through 15.1, select from the list in Wingman
and allow Screen Recording when asked.

Wingman checks input access before enabling sharing. For a window it
also checks that Accessibility can identify the selected document.
With global input access, starting a share briefly moves the pointer
two points and puts it back without clicking. A failed check keeps the
preview local. For a display, macOS can still require permission for
each app as you use it.

**Starting a share also allows control.** Wingman can click, type and
use shortcuts that change files without further confirmation. Each share
belongs to the chat that started it. Select the screenshot to enlarge it.

macOS also needs to allow control of the target app. If input is blocked,
choose **Open System Settings** beside the selected window or in the
Computer tab. On macOS 27.3 and later, go to **Privacy & Security →
System & App Protection Override**, add Wingman Agent and use **Choose
Apps** to allow the target app. Earlier versions use **Device Control &
Data Access** or **Accessibility**. Return to Wingman or choose **Check
again**. Pending input resumes when access is granted.

The model can request screenshots while sharing is active. Screenshots
and tool calls can remain in the chat history, so keep sensitive information
out of the shared view. **Stop**, closing the tab, or disconnecting ends
access for the chat. Your macOS settings stay in effect.

The built-in agent uses the OpenAI Responses `computer` tool with the
Wingman gateway or a compatible endpoint. No MCP server is required.
Set `WINGMAN_COMPUTER_USE=function` for endpoints that support ordinary
function tools with image results. Set it to `off` to disable Computer Use.

#### macOS signing and permissions

For builds from source, run `task install:app`. The first build with
the macOS signing tools creates **Wingman Agent Local Development** in
your login Keychain. Approve the prompt for `codesign` to use the key.
Local builds reuse the certificate fingerprint saved
in `~/Library/Application Support/Wingman Agent/local-signing-identity`.
To use an existing local certificate, set `WINGMAN_MACOS_SIGN_IDENTITY`
to its name or fingerprint. CI skips automatic key creation. Setting the
variable to `-` forces ad hoc signing for local builds and snapshots.

`task release:app` signs with the certificate pinned in
`scripts/macos-release-identity`. Only its public fingerprint is in Git.
The private key stays in the release Mac's Keychain. The release fails
if the key is missing, and the cask publisher checks the signed app
inside the ZIP before updating the tap. The generated key is
non-exportable. If you lose it, switch to a new certificate by updating
the pin and expect developers to grant access again.
See [Apple’s guide to code identity](https://developer.apple.com/documentation/technotes/tn3127-inside-code-signing-requirements).

Switching signing identities, including the first upgrade from an ad hoc
build, may require a fresh macOS grant even if the switch looks enabled.
If access stops working, quit Wingman Agent, remove its stale entry in
the affected privacy pane and add the exact copy you run.
For `task install:app` that is `/Applications/Wingman Agent.app`. Reopen
the app and select the target again.

To test native input from a graphical session that already has permission,
run `WINGMAN_TEST_MAC_INPUT=1 go test ./app -run TestMacComputerInput -count=1`.
The test launches a temporary AppKit app, clicks a field in its second
window and verifies typed text and a keypress.

## Language servers

Wingman uses language servers for the editor's code intelligence and for the
agent's `lsp` tool: definitions, references, hover, symbols, implementations,
and call hierarchies. It does not install them. A server starts the first time
a file with one of its extensions is opened in the editor, queried, or edited
by the agent, and only if its command is on your `PATH` or in a usual tool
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
| `/agent` or `/plan` | Switch to Agent or Plan mode |
| `/agents` | Watch agents and view scheduled tasks |
| `/btw <question>` | Ask a side question; the answer stays out of the conversation |
| `/diff` | Review working tree changes |
| `/mcp` | Show MCP servers, their state, and their tools |
| `/skills` | Show available skills and where each comes from |
| `/plugins` | Show installed plugins and what each adds |
| `/help` | Browse commands and skills |

See [sessions and recovery](docs/sessions.md) for queues and drafts, and
[reviewing changes](docs/reviewing-changes.md) for validation and undo.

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
| `WINGMAN_DISABLE_VOICE` | Disable dictation and voice conversations |

Provider priority is `WINGMAN_URL`, `OPENAI_API_KEY`, `OPENROUTER_API_KEY`, then
Ollama. With none set, Wingman uses `http://localhost:4242/v1`. A gateway must run
separately; `wingman server` starts the web UI.

Voice conversations use a separate speech model while the selected coding model
continues handling files and tools. With an empty message, the send button in
the web or desktop composer starts voice; in a local terminal, run `/voice`.
Speak requests and corrections normally; corrections steer running work. Escape
ends voice, and coding work continues unless you ask to cancel the task.
Status questions use a read-only tool and do not add a coding-chat turn or steer work.
While voice is connected, completed coding turns trigger a spoken summary,
including work started in chat.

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
`wingman run claude`, `wingman run codex`, or another supported target.
Run `wingman --help` for the full command list and `wingman <command> --help`
for command options.

## Customize your workflow

- **Project instructions:** add an `AGENTS.md` or `CLAUDE.md` in your project root
  with build commands, conventions, and other guidance. Wingman loads both
  filenames from the Git root through the working directory, with more specific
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
- **Custom agents:** add specialist instructions in `.wingman/agents/*.md` or
  `~/.wingman/agents/`.

Wingman lists your project, personal, and plugin skills in the model prompt.
The only built-in listed is `skill-creator`. Ask Wingman to create, improve, or
install a skill in plain language, or invoke `/skill-creator` or `$skill-creator`.
For example, `/skill-creator install the skill from ../shared/skills/checklist`
installs it in this project. Ask for a personal installation to use it across projects.
The other built-ins, `/init`, `/simplify`, and `/review`, run only when
invoked with `/` or `$`. Use `/skills` to see the full list.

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

To see which servers are connected and the tools each one offers, run `/mcp`
in the terminal UI or choose **Show connections** from the browser's command
palette. A server that failed to start is listed with its error. The browser
page also lists the installed plugins and the available skills; in the
terminal UI, `/plugins` and `/skills` show them.

The model can write a short Python script that calls its tools, MCP tools
included, and get back only the result. See [code mode](docs/code-mode.md).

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
