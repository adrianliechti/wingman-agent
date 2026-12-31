# Wingman web UI

To use the browser UI, run `wingman server` in your project directory. See the
[main README](../../README.md#use-the-browser-ui) for setup.

## Build from source

Use Node.js 22.12+ (or a newer supported release). From this directory:

```bash
npm install
npm run build
```

The build writes assets to `../static`, which the Go server embeds. Rebuild
those assets before rebuilding the server or running browser tests.

From the repository root, `task run:web` builds the UI and starts the server.

Vite uses Oxc for React transforms, including automatic memoization through
`oxc-transform-react`. This native React Compiler integration is experimental;
keep its version compatible with `@vitejs/plugin-react` when updating dependencies.

File previews and chat use TanStack Markdown. TanStack Highlight colors
code fences, source files and unified diffs. Mermaid diagrams display as
source. Files and diffs share virtualized line rendering. Line comments
join the current chat draft as cards with a snapshot of the selected code.

Search and the file tree's `?` filter stream workspace matches from the same
endpoint. The file viewer runs regular expressions and large searches in a
worker so they can be cancelled without blocking the UI.

## Frontend development

Run a workspace server on port 4242 and start Vite from this directory:

```bash
# In a separate terminal at the repository root:
go run ./cmd/wingman server --port 4242 --no-browser

# In this directory:
npm run dev
```

Open the URL printed by Vite. It proxies `/api` requests and WebSocket
connections to the workspace server on port 4242. Configure the model provider
in the workspace server's environment. If you use a model gateway, run it on
a different port and set `WINGMAN_URL` to its address.

## Checks

```bash
npm run test:unit
npm run lint
npm run fmt:check
npm run build
```

For browser tests, install Chromium with `npx playwright install chromium`,
then run `npm run test:web` after building the assets. The browser fixture uses
a local fake model and needs no model account.
`E2E_GREP` selects tests by name.

To run the chat scrolling and settings regressions in isolation, use

```bash
E2E_GREP='chat scroll:|chat settings:|preserves the visible reply|long transcripts render|reveals scrollbars|expanded tool output renders|runs a coding tool|steers an active turn|renders read and fetch image|restores Codex screenshots' npm run test:web
```

For WebKit, install it with `npx playwright install webkit` and prefix
the same command with `E2E_BROWSER=webkit`.

After building the assets, run `E2E_BROWSER=webkit npm run test:desktop`
to drive the desktop UI through the launcher and workspace host. The
tests use installed CLIs with temporary profiles and local model fixtures.
Each test skips if its CLI is missing. Codex runs twice, once through
the built-in adapter and once through a fresh build of `wingman acp codex`.

The tests hold the first response open while **Alt+Enter** queues a
follow-up and **Enter** sends a correction. Codex must take the correction
in its active turn. The Claude, Antigravity, Copilot and Pi adapters queue
it behind the follow-up. The tests check model inputs, turn counts and the
transcript after a page reload and a workspace host restart.

The scrolling tests check the last visible entry as well as the browser's
scroll limit. Checking the limit alone would miss empty space after the last
message. One test streams text between real tool calls without any user
input. Others exercise scrolling in the workspace browser and terminal,
opening disclosures, and resuming follow. The long-chat tests also track
changes in scroll range and position as the browser measures turns of
different heights.
