# Wingman in a browser

An experiment: the coding agent runs as WebAssembly in a browser tab, with its
files and its shell in JavaScript. The page has a chat, the agent's questions
and permission requests as forms, and the files that the agent works on.

Build and start it from this directory, with Go and Node.js 22 or later:

```sh
npm ci
npm start
```

Then open http://127.0.0.1:8080. Run `npm test` to build the agent and test it
in Node.js with a scripted model. These tests require no provider credentials.

The dev server defaults to `WINGMAN_URL=http://localhost:4242` and
`WINGMAN_TOKEN=-`. Set either variable before running `npm start` to override
its default.

`WINGMAN_MODEL`, `WINGMAN_EFFORT`, `WINGMAN_MODEL_COMPLEX` and
`WINGMAN_MODEL_UTILITY` work as for the command-line agent. The dev server adds
the token to the page's model requests, so the page never has it. It answers
only this computer and its own page.

## How it fits together

```text
page       ui/page.js      chat, forms, file list
             │  ACP messages over postMessage
worker     agent/main.go   the agent: pkg/acp/server with an Interpreter
             │  package os               │  shell.Interpreter
           ui/gofs.js                  ui/shell.js   just-bash
             └────────── ui/files.js ──────┘         one tree in memory
                         ui/store.js                 copy in OPFS
```

- Go's js port sends every call of package `os` to a global `fs`.
  `ui/gofs.js` answers those from the tree in `ui/files.js`.
- `exec` and command hooks run in [just-bash](https://github.com/vercel-labs/just-bash),
  which works on the same tree. Add programs of your own with the `commands`
  option of `createShell`.
- `/workspace` is a Git repository, so helper agents can work in a worktree of
  their own. go-git keeps it in the same tree, through `pkg/vfs/gitfs`.
- The browser saves `/home/user`, `/workspace` and the chats in its origin
  private file system. A completed turn flushes the journal before the page
  enables the next turn. Only one tab at a time saves. A second tab or a tab
  without storage access shows a warning and keeps its changes in memory.

To use another shell or other files, pass them to `startAgent` in
`ui/agent.js`.

## Embedding the coding agent in Go

Given a configured `openai.Client`, a `shell.Interpreter` and an existing
absolute workspace directory, construct the agent with the same filesystem
the interpreter exposes. The caller owns the workspace.

```go
cfg := agent.Config{Config: *harness.NewConfig(client)}
cfg.Model = func() string { return modelID }
cfg.Interpreter = interpreter
ws, err := code.NewWorkspace(cfg.System(), workDir)
if err != nil {
    return err
}
defer ws.Close()
ws.WarmUp()
coding := agent.New(ws, cfg, ui)
defer coding.Close()
```

Use `agent.DefaultConfig()` for the native launcher's provider, model, task
limits and telemetry settings. Use `harness.NewConfig` to supply a client
directly. For ACP, `server.RunWithConfig` opens workspaces from the config.

An interpreter supplies one `vfs.System` through `System()` for its lifetime.
It handles absolute paths. The workspace uses that same system for user
settings, skills, journals and temporary files. On `vfs.NewMemory()` the
home directory is `/home/user` and the temporary directory is `/tmp`.

`ws.Root` is a `*vfs.Root` confined to the project. Pass it directly to
`io/fs` functions using slash-separated paths, even on Windows.

```go
data, err := fs.ReadFile(ws.Root, "src/main.go")
```

Use `ws.Root.OpenFile` for writes and `ws.Root.OpenRoot` to confine operations
to a subdirectory. These methods accept relative operating system paths.

Opening a virtual workspace without an interpreter disables shell commands.
Native language servers, external coding CLIs and stdio MCP servers require
native process support. An interpreter is responsible for its own isolation
and cancellation. On WebAssembly and custom filesystems, a root checks
symlinks and available directory identities before each operation. If the
original directory moves, reopen the workspace at its new location. Isolate
untrusted code that can replace directories between a check and an operation.

## What is missing

- **Programs:** no git, compilers, package managers or language runtimes, only
  the commands of just-bash. Output appears when a command ends. `curl` reaches
  only sites that allow cross-origin requests. A hook that needs a missing
  program fails, and as everywhere, a hook that fails does not block anything.
- **Git:** there is no `git` command, so the agent cannot commit. The page does
  not show which files changed since the last commit.
- **Tools:** no browser and computer use, local MCP servers or language servers.
- **Size:** the agent is about 132 MB, 26 MB as the dev server compresses it.
