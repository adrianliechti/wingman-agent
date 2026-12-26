# Design canvas

Choose **Design** in the workspace, then a type. **Design** and **Slides** start
with an artboard. **Data** starts with a CSV, TSV or JSON file. Describe what you
want in the chat. The canvas updates while the agent writes.

**Create a design system** has the agent describe the look your project already
has. It writes `DESIGN.md` at the project root and `designs/design-system/` with
an overview. New designs start with those colors and fonts.

## Files

A design is a folder in your project, so Git can version it. New designs go into
`designs/` at the project root.

```text
designs/checkout/
  1a-single-page.html   one artboard
  1b-steps.html         another option
  tokens.css            shared colors, type and spacing
  data/orders.csv       data for charts
  images/hero.png       pictures
```

Each HTML file is one artboard. Its `<title>` is the name on the canvas, and
`<meta name="artboard" content="width=1440, height=900">` sets the size. The
canvas adds `x` and `y` when you move an artboard. Slides are shown in the order
of their file names, such as `01-title.html`.

The start screen lists the folders in `designs/` that contain pages or data. It
also searches the rest of the project for pages with the `artboard` tag, so
mockups in a folder such as `docs/mockups/` show up too. There, the canvas shows
only the pages with the tag. The search skips hidden and ignored files, build
output and pages directly in the project root.

## Edit

- Select an element to change its text style, color, size or position. Drag it to
  move it, or double-click text to rewrite it. Shift+Enter starts a new line.
  Text that a script fills in, such as a total, changes with its data.
- Drop or paste an image to add it.
- Press `C` and choose an element to comment. Comments collect in the chat draft
  until you send them.
- Open **Controls and properties** to change the values in `tokens.css` that the
  agent marked with `/* tweak: Corners, 0..32 */`. Changing them needs no request.
- Use `V` select, `H` move around, `T` text, `R` rectangle, `⌘Z` undo.

A warning beside an artboard's name means that a script failed, a file is missing
or the content is too wide. Click it to ask the agent for a fix.

Every edit changes the source file. If the agent changed the same file first,
the canvas keeps the agent's version and tells you.

## Share and build

**Present** shows a working page. Use the arrow keys to go through a deck.
**Export** downloads one self-contained HTML file, prints all artboards or saves
them as PDF, or asks the agent to build the design with your project's framework
and components. In the desktop app, choose **Open in browser** to print a page.

## Limits

Artboards are plain HTML. The canvas works only on the machine that runs Wingman,
not through a relay. Excel files, PowerPoint export and live data connections are
not supported.
