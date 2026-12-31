# Desktop UI review

The [change list and review](CHANGES.md) covers the implementation,
removed controls, test results and one remaining suggestion for simplification.

These observations compare the Claude desktop app on macOS with Wingman
at `9f0c6032` and the revised desktop UI. The test project, local browser
page, Git checkouts, shell commands and slide files were real. The chat
replies were scripted.

Screenshots and the interactive comparison are stored separately from Git.
On the review machine, open `../wingman-agent-ui-review/index.html` from the
repository root. The gallery includes the reference app, previous layout
and revised views. Use the arrow keys to move between scenarios. The
adjacent `changes.tsv` lists the changes in each commit and the net
changes per file.

## Worktrees

Open the branch menu in a new chat and turn on **Worktree**. The current
branch is selected by default. Choose **Start from** to change it. Edit the
suggested checkout name if needed. Sending a message or starting voice
creates the checkout. Local edits stay in the original folder. If an attached file
is missing from the new checkout, the draft stays unsent there until you
add the file or remove the attachment.

**Changes → … → Worktrees** opens the list, inline review and immediate
creation form. Use **Review in original workspace** to bring back selected
files. Conflicts stay disabled. The preview is checked again before writing.
Archiving a conversation leaves the checkout intact.

An existing name is reserved, even if only the branch remains. Retrying
the same draft in the same window can recover a lost creation reply while
the original checkout remains open on the same branch. After a restart,
use **Worktrees → Open**. If the base branch disappears, Changes can use
the saved starting commit. See [worktree recovery and cleanup](../agents.md#for-a-session).

## Window sizes

Measurements use logical window pixels at normal zoom. The sidebar was
open at its default 240 px. Widths in the table include both panels and
their dividers, rounded to the nearest pixel. Dragging a divider changes
the available space. Manually hiding the sidebar keeps it hidden.

| Window | Sidebar | Chat | Workspace | What changes |
| --- | ---: | ---: | ---: | --- |
| 1405 × 942 | 240 | 559 | 606 | The workspace starts at about 52% of the space after the sidebar. |
| 1200 × 800 | 240 | 461 | 499 | The change list opens over the diff. |
| 1000 × 720 | 240 | 365 | 395 | The composer shortens its controls as the chat narrows. |
| 841 × 650 | 240 | 320 | 281 | Last docked width with the workspace open. |
| 840 × 650 | — | 403 | 437 | Sessions move to an overlay. |
| 701 × 554 | 240 | 461 | closed | Last docked width with chat alone. |
| 700 × 554 | — | 700 | closed | Chat uses the window width. |
| 600 × 520 | — | 320 | 280 | Below this point chat can shrink to 280 px. |
| 560 × 520 | — | 280 | 280 | Last horizontal split. |
| 559 × 520 | — | 559 | 559 | Workspace below chat. Scroll up to chat and down to the workspace. |
| 441 × 520 | — | 441 | 441 | Last single-row macOS title bar. |
| 440 × 520 | — | 440 | 440 | Workspace controls get their own row. |
| 400 × 320 | — | 400 | 400 | Minimum desktop size. The panel contents scroll. |

With a custom sidebar width, automatic collapse happens at that width plus
460 px for chat or 600 px with the workspace open. Widening restores the
docked sidebar. Windows uses a second row below 1000 px or when a split
leaves less than 280 px beside the caption buttons. The Windows checks
used Chromium with simulated caption insets. macOS was also checked in
native windows.

In the vertical layout, **↑ Chat** and **↓ Workspace** move between the
conversation and the same workspace tab. Scrolling inside a terminal or
browser stays within that view.

## Workspace views

| View | Behavior |
| --- | --- |
| Tabs | The active tab has a raised surface, border and persistent close button. Drag to reorder, right-click for actions or use the overflow menu. |
| Changes | Search edited lines and file paths, change the comparison base, wrap lines, hide whitespace or attach a file. Below 640 px the list overlays the diff. Below 480 px of diff width the side-by-side view switches to unified. |
| Selection | Worktree checkboxes keep a neutral fill with the window active or inactive. A dash indicates a partial selection. Forced colors use system checkboxes. |
| Terminal | Search the running shell, toggle cursor blinking and copy on selection. On macOS, `⌘J` hides and restores the terminal. |
| Browser | The tab shows the page title. Copy the link, open it externally, save a JPEG or change viewport size. Clicks on a scaled page map back to the original coordinates. |
| Files | The tree can sit beside the preview at 480 px. The menu controls preview tabs, word wrap and tab size. |

## Sessions

The sidebar keeps **New** and **Search** above session history. Choose a
folder or **Start from scratch** beside the harness. Use the workspace
launcher for Design and Background tasks and **Add context → Integrations**
for MCP settings.

Use the session title or sidebar for rename, read state, fork, archive and
delete actions. Reuse a prompt, copy or quote a reply, or fork from a turn.

The branch picker can switch a clean, idle checkout before the first
message. In a conversation, it offers branch copying, Changes and
Worktrees. **Show agents** opens **Background tasks** when tasks or
schedules are available. Token counts are in **Settings → Usage**.
The context meter needs a reported context limit.
See [session navigation](../sessions.md#resume-a-conversation).

## Design

Start with widescreen or classic slides. Switch between one slide and the
grid, open thumbnails and notes, or adjust rulers, fit and zoom. Insert
local media, a table, text or shapes. Present in place, full screen or with
a separate audience window. Speaker notes stay out of the audience window
and exported deck. See [slide editing and export](../design.md#slides-on-desktop).

## Remaining differences

- Wingman uses its existing projects, devices, agent connections and task system. Claude's cloud handoff, SSH chooser, remote control, import and sharing actions have no direct equivalent here.
- The reference offers separate side chat, simulator and artifact views. The Wingman launcher lists only supported views. The browser uses Scout's existing lifecycle. It has no new cookie profile or browsing-data manager.
- The reference offers video links and artifacts in the insert menu. Design supports local images and videos. Export produces HTML and supports printing to PDF. PowerPoint export is still unavailable.
- The reference can discard a worktree during archive. Wingman keeps named checkouts until explicit removal. This gives ongoing sessions and uncommitted files a separate lifetime.

## Verification

For a local check, follow the [build instructions](../../README.md) and run
`npm run build`, `npm run test:unit`, `npm run test:web` and
`npm run test:desktop` from `server/ui`. Set `E2E_BROWSER=webkit` for the
WebKit pass. The desktop scripts use test hosts. No installation is needed.
Directory drops with empty subfolders use Chromium's native drag protocol.
The WebKit tests cover file drops and dragging workspace files into chat.
Desktop tests for an agent CLI skip when that CLI is unavailable.

- [Desktop and worktree UI tests](../../server/ui/e2e/web.spec.ts) cover draft recovery, checkout boundaries, review, voice conversations, resizing, tabs, session actions, Design and speaker notes.
- [Live shell and browser checks](../../server/ui/e2e/workspaces.spec.ts) cover Find, cursor blinking, copy on select, scaled clicks, screenshots and tab switching.
- [Worktree handlers](../../server/handler_worktree_test.go) and [window restoration](../../server/web_window_test.go) check Git state, stale previews, isolation and reopening a managed checkout.
