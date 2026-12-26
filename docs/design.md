# Design canvas

Choose **Design** in the workspace, then a type. **Design** and **Slides** start
with an artboard. **Data** starts with a CSV, TSV or JSON file. Describe what you
want in the chat. The canvas updates while the agent writes.

## Files

A design is a folder in your project, so Git can version it.

```text
designs/checkout/
  1a-single-page.html   one artboard
  1b-steps.html         another option
  tokens.css            shared colors, type and spacing
  data/orders.csv       data for charts
```

Each HTML file is one artboard. Its `<title>` is the name on the canvas, and
`<meta name="artboard" content="width=1440, height=900">` sets the size. The
canvas adds `x` and `y` when you move an artboard. Add a `DESIGN.md` at the
project root to describe your design system. The agent follows it.

## Edit

- Select an element to change its text style, color, size or position. Drag it to
  move it, or double-click text to rewrite it.
- Press `C` and choose an element to comment. Comments collect in the chat draft
  until you send them.
- Open **Controls and properties** to change the values in `tokens.css` that the
  agent marked with `/* tweak: Corners, 0..32 */`. Changing them needs no request.
- Use `V` select, `H` move around, `T` text, `R` rectangle, `⌘Z` undo.

Every edit changes the source file. If the agent changed the same file first,
the canvas keeps the agent's version and tells you.

## Share and build

**Present** shows a working page. **Export** downloads one self-contained HTML
file, opens the page in your browser, where you can print it to PDF, or asks the
agent to build the design with your project's framework and components.

## Limits

Artboards are plain HTML. The canvas works only on the machine that runs Wingman,
not through a relay. Excel files, PowerPoint export and live data connections are
not supported.
