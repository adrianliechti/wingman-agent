# Wingman in a browser

An experiment: the coding agent runs as WebAssembly in a browser tab, with its
files and its shell in JavaScript. The page has a chat, the agent's questions
and permission requests as forms, and the files that the agent works on.

Build and start it from this directory, with Go and Node.js 22 or later:

```sh
npm ci
export WINGMAN_URL=https://your-provider.example/v1 WINGMAN_TOKEN=...
npm start
```

Then open http://127.0.0.1:8080. `npm test` runs the built agent in Node.js with
a scripted model, and the tests of the filesystem and the shell.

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
- `/home/user` and `/workspace` are kept in the browser's origin private file
  system, and with them the chats. Only one tab at a time saves.

To use another shell or other files, pass them to `startAgent` in
`ui/agent.js`. An embedder in Go sets `Options.Interpreter` and passes its
filesystem to `code.NewWorkspace`.

## What is missing

- **Programs:** no git, compilers, package managers or language runtimes, only
  the commands of just-bash. Output appears when a command ends. `curl` reaches
  only sites that allow cross-origin requests. A hook that needs a missing
  program fails, and as everywhere, a hook that fails does not block anything.
- **Git:** there is no `git` command, so the agent cannot commit. The page does
  not show which files changed since the last commit.
- **Tools:** no browser and computer use, local MCP servers or language servers.
- **Size:** the agent is about 132 MB, 26 MB as the dev server compresses it.
