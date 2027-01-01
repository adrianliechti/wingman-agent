# Desktop refinement change list

This review summarizes the changes on `feature/refinement` since
`main` at `9f0c6032`, including the follow-up fixes and removals.

See [window measurements and workspace behavior](README.md) for the
breakpoints and [review results](#review-results) for the fixes and checks.
The local comparison gallery and its archive live outside Git.

## Changes by area

### Sessions and composer

- Simplified the desktop sidebar to **New**, **Search** and session history.
  The list can be docked, previewed or opened as an overlay. Its width,
  scroll position, grouping and filters survive navigation where applicable.
- Reworked the new-session greeting, Wingman mark, composer spacing and
  compact controls. The harness comes first, followed by folder and branch.
  The default Agent suffix is hidden. Other modes remain visible when space allows.
- Renamed the session-folder option **Start from scratch**. The folder menu
  offers recent folders, Files, Terminal, path copying and local folder reveal.
  The native reveal action resolves the open local workspace from its instance ID.
- Grouped uploads, local folders, file and chat search, commands, permission
  controls and MCP settings under **Add context**. A typed message switches
  voice to Send. Selecting a worktree alone leaves voice available.
- Shared session actions between the title and sidebar. Added rename and
  kept read state, fork, archive, unarchive and **Delete** where supported.
  Prompt actions show the time, copy the prompt or put it back in the composer.
  Replies can be copied, quoted or forked.
- Added a context meter to the desktop composer for providers that report
  the context limit. **Settings → Usage** shows token counts. **Show agents**
  opens the Background tasks workspace for tasks and schedules.
- Design attachments in the transcript can reopen the local canvas.
  Project setup, examples and review prompts use `AGENTS.md`.

### Worktrees and Git

- Replaced the worktree dialog with the branch picker and an inline
  [worktree review](../agents.md#for-a-session) inside Changes. Search also
  opens the worktree list.
- A new chat can switch a clean, idle checkout or choose a new worktree.
  Switching from the composer is available only before a conversation starts.
  **Copy branch name**, **View changes** and **Worktrees** stay out of
  the new-chat branch menu until a conversation starts.
- Worktree setup remembers an editable name and a local starting branch.
  The composer starts on the current branch or detached HEAD. It creates
  `wingman/<name>` on first send or voice start. The inline form can
  create and open a checkout immediately.
- Added a separate creation API, local-branch validation, protection against
  name collisions and recovery of a lost creation reply for the same attempt.
  The destination instance is checked before a session starts. A different
  draft cannot silently reuse the checkout.
- Preserved agent settings, file references, images and attachments on
  handoff. If a referenced file is missing, the first message remains an
  editable draft in the destination. The original folder keeps its edits.
- Voice waits for microphone permission, transfers the live capture only
  to the chosen checkout and supports cancellation. Reopening a chat leaves
  the microphone off.
- Saved the starting branch and commit in Git's worktree metadata. Changes
  can fall back to the original commit after branch deletion. Linked
  session labels identify the checkout. The original workspace can be
  reopened directly or with the worktree review selected.
- Named checkouts and saved agent edits share inline inspection. Preview
  selected files, skip conflicts, apply to the destination, reopen work
  or confirm removal or discard. Stale previews are checked before writing.
  Archiving a session leaves its named checkout intact.

### Workspace layout and tabs

- Reordered the launcher and **+** menu around the supported views.
  Added shortcuts for Changes, Browser and Terminal.
  Enlarged the active tab icon and label and added a raised surface, border
  and persistent close button.
- Added a hidden-tab menu and keyboard navigation. Kept drag reordering,
  preview tabs, tab actions and closing available in narrow windows.
- Automatic sidebar collapse follows the saved width and whether the
  workspace is open. The split turns into two scrollable pages below
  560 px, with explicit **↑ Chat** and **↓ Workspace** controls. Browser
  and Terminal keep their own scrolling. Native surfaces yield to overlays.
- The title bar moves workspace controls to a second row when necessary.
  The minimum outer window is 400 × 320. Windows caption space is included
  in the layout calculation.

### Changes and Files

- Added **All changes**, **Uncommitted changes** and **Compare against**.
  The comparison includes committed and pending work since the merge base.
  Staging and committing stay in the uncommitted view.
- Added unified and aligned side-by-side layouts, whole-file expansion,
  whitespace filtering, word wrap, refresh and file-list positioning.
  The list becomes an overlay below 640 px. A split diff needs 480 px.
- Find searches paths and added and removed lines across files. It skips
  hidden whitespace edits, highlights matches and supports next and previous.
  File actions include opening, copying a relative path and attaching context.
- Gave worktree checkboxes a neutral checked and mixed state in active and
  inactive windows. Conflicts are disabled. Focus rings and forced colors
  remain available.
- Files can show a tree and preview together at 480 px. Promoted preview
  tabs in desktop settings and shared menu controls for wrap and tab size.

### Terminal and Browser

- Terminal settings offer Find, Clear, Blink cursor and Copy on select.
  Live settings preserve the running shell. The desktop uses a block
  cursor, the web view a bar and both retain 10,000 lines of history.
  On macOS, `⌘J` hides and restores a terminal.
- Browser tabs display page titles. Copy the address, open it in the system
  browser, save a JPEG or choose Responsive, Mobile, Tablet, Standard or
  Widescreen. Fixed-size previews scale mouse input to the page.
- Inline rendering accommodates fixed viewports, overlays and stacked
  layouts. Switching tabs preserves the running session.

### Design

- Added numbered starter slides in **Widescreen** and **Classic** formats,
  one-slide and grid views, thumbnail navigation, a hover rail, rulers,
  fit and zoom. The toolbar adapts to narrow panes.
- Added drawing and insertion controls for shapes, tables, images and local
  videos. Media files stay with the design. The text controls wrap in
  small workspaces.
- Added per-slide speaker notes and drafts that survive moving between
  slides. Saved notes are part of the project's slide HTML.
- Added in-window, full-screen and separate audience presentation modes,
  slide navigation and presenter notes. The audience window receives the
  current slide without opening the project or receiving the speaker notes.
- Added downloadable HTML decks with keyboard navigation and Print / PDF.
  Single-page downloads, handouts and audience slides exclude speaker notes.
- Design starts with format choices and existing designs. Shared project
  tokens still apply to new designs. Both the canvas inspector and the
  [`/design` command](../design.md) can request a design system.

### Removed during refinement

- Sidebar shortcuts for Projects, Design, Integrations and Tasks. Folder
  selection, Design, Background tasks and MCP settings remain available.
- New-chat hints, the local checkout label, the project instruction editor,
  pins, chapters, Copy session ID and the longer Delete session label.
- The standalone worktree window, file read or viewed state in Changes,
  Browser mute, Terminal cursor style and scrollback configuration.
  Session read state and voice microphone mute serve separate functions.
- The Session activity panel, toolbar button and keyboard shortcut, the
  expanded task list in chat and the in-conversation branch switch prompt.
- Design's introductory slogan, numeric aspect-ratio hints and the start
  screen links for creating or opening a design system.
- Screenshots and the HTML comparison viewer moved out of the repository.
  The original and current galleries are preserved separately. The review
  directory ignores PNGs to avoid reintroducing them by accident.

## Review results

| Finding | Resolution |
| --- | --- |
| A worktree choice vanished on reload if no text had been typed. | Worktree-only drafts now restore and appear in draft recovery. |
| A completed voice start or Search command could leave a used checkout name behind. | Successful starts retire just that choice. Draft text and any newer selection survive. |
| Opening a worktree on a release branch could select `main` depending on when the branch list arrived. | Both entry points start on the current branch. The composer loads branches only when needed. |
| Refresh could request a preview for the current checkout or a running agent. | The same availability check gates initial load, refresh and display. |
| After automatic collapse and restoration, resizing the sidebar with arrow keys raised an error. | The divider stays ordered between its panels. Keyboard, drag and custom collapse thresholds are covered. |
| Review search could return a file-name match for an empty query. | Empty searches return immediately. Only edited text enters the line search. |
| Print and deck paths stripped notes at different layers. | The shared handout renderer removes all note tags, including duplicates. |

Other cleanup removed an unused public type, simplified comparison fallback
to a saved commit and removed an unnecessary branch request from new chats.
Worktree tests cover a detached start, a changed branch during retry and
a retained branch name.

## Candidate for simplification

**Uncommitted changes** in the Changes overflow menu duplicates the adjacent
scope picker while reviewing all changes. Consider removing that menu entry
and keeping the picker and the empty-state shortcut to staging.

## Verification and remaining limits

- Go tests and vet passed. Race checks passed for the app, server and
  worktree packages. The UI build, lint, formatting and 267 unit tests passed.
- All 251 chat and web workflows passed in Chromium. WebKit passed 250
  and skipped the directory drop that needs Chromium's native drag protocol.
  Earlier WebKit runs had intermittent failures in chat scrolling, sidebar
  toggling and keyboard search. All passed in the final full run.
- Desktop tests passed in both engines for Codex, Claude, Antigravity,
  Copilot, Pi, Terminal and Browser. The Pi test used a
  temporary copy of the [Pi CLI](https://pi.dev/download) against the local
  test gateway. Terminal UI end-to-end tests passed as well.
- Checked 13 window sizes from 1405 × 942 through 400 × 320. The Windows
  caption checks use simulated insets. No native Windows run was performed.
- Accessibility scans passed for new chat, Changes, Files and the Design
  start screen in the sampled layouts. The open branch menu still flags
  the focus guards inserted by Floating UI. Tab, Shift+Tab, arrows and
  Escape worked in both engines. Native screen-reader behavior is unverified.
- The separate macOS preview served the rebuilt assets and recovered a
  checkout across a restart. The installed applications were left unchanged.
- The local test server received the design-system instructions via both
  the inspector and `/design`. It returned a scripted reply, so the check
  stopped before file generation.
- Rebuilt the embedded UI and updated the user guides, unit tests, desktop
  and web workflows, Git handler tests and native launcher checks. See the
  [verification guide](README.md#verification) for the test commands.
