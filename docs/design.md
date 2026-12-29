# Design canvas

Choose **Design** in a local, writable workspace, then a type. **Design** and **Slides** start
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

The project search runs when you open the Design start screen and reuses its
results for five minutes. Choose **Refresh designs** to find new folders sooner.
If a large project takes more than five seconds to search, the list shows the
folders found so far. An open canvas checks just its folder and assets for
changes. Hiding the workspace pauses these checks.

## Edit

- Choose **Layers** or press `L` to focus the active artboard and see its HTML
  hierarchy. Switch artboards in the list at the top. You can also focus an
  artboard title and press Enter to open its layers.
- Use Up and Down to move through the tree, Left and Right to collapse or
  expand a group, and Enter to select a layer. Press Enter again to edit
  static text. Escape in the tree returns to the canvas.
- Select an element to change its text style, color, size or position. Drag it to
  move it. Choose **Edit text** in the toolbar or double-click text to rewrite
  it. Enter saves, Escape cancels and Shift+Enter starts a new line.
  Text that a script fills in, such as a total, changes with its data.
- Drop an image or paste it on the active artboard. If an imported image or
  data file has the same name as an existing file, the new file gets a suffix
  such as ` copy`. The original stays intact.
- Open **Controls and properties** to change the values in `tokens.css` that the
  agent marked with `/* tweak: Corners, 0..32 */`. Changing them needs no request.
- Press `V` to select, `H` to move around, `T` for text or `R` for a rectangle.
  Use ⌘Z or Ctrl+Z to undo an edit. Add Shift to redo it.

Every edit changes the source file. If the agent changed the same file first,
the canvas keeps the agent's version and tells you.

## Review

Select an element and press `C` to comment. The draft includes the artboard,
the element's location and size, and a short excerpt of its HTML. You can
collect comments on several elements before sending them.

To ask for feedback on a whole page, open the menu beside its title and
choose **Review artboard**. This adds the file to your draft and asks the
agent to report issues and suggest fixes while leaving the files unchanged.

A warning beside an artboard's name means that a script failed, a file is missing
or the content is too wide. Click it to ask the agent for a fix.

## Share and build

Click an artboard title to make it active. **Present** opens that page.
Use the arrow keys to go through a deck. **Export** lets you download the
active page as HTML, print all artboards or save them as PDF, or ask the agent
to build the selected design with your project's framework and components.
In the desktop app, choose **Open in browser** to print a page.

For an offline HTML download, use relative paths inside the design folder.
Link local stylesheets and classic scripts, use image and font URLs, and
load data with literal paths such as `fetch("data/orders.csv")`. The download
includes the referenced data, so check it before sharing. Remote resources,
module imports and paths built at runtime may still need the original files
or a network connection.

## Limits

Artboards are plain HTML. The canvas works only on the machine that runs Wingman,
not through a relay. Excel files, PowerPoint export and live data connections are
not supported.
