# Design canvas

Choose **Design** in a local, writable workspace, then a type. **Design** and **Slides** start
with an artboard. **Data** starts with a CSV, TSV or JSON file. Describe what you
want in the chat. The canvas updates while the agent writes.

To create a design system from a project, open its folder in Wingman and
send `/design Create a design system from this project.` in desktop or web
chat. The [design skill](../pkg/code/skills/design/SKILL.md#design-system)
asks the agent to write `DESIGN.md` at the project root and `tokens.css` and
`overview.html` in `designs/design-system/`. New designs and slide decks copy
those tokens. Existing designs keep their own styles.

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

The start screen lists folders in `designs/` that contain pages or data,
excluding the shared `design-system/` folder. It also searches the rest
of the project for pages with the `artboard` tag, so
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
- On desktop, use **Insert media** for an image or video, **Insert table**
  for a table, or the shape menu to draw a shape, line or arrow.
- Open **Controls and properties** to change the values in `tokens.css` that the
  agent marked with `/* tweak: Corners, 0..32 */`. Changing them needs no request.
- With no element selected, open **Controls and properties → Design system**.
  Choose **Create from this project** to prepare the request in chat, or
  open `DESIGN.md` if the project already has one.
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

## Slides on desktop

Choose **Slides**, then **Widescreen** or **Classic**.
**Add slide** creates another page in the deck. Under **View**, choose **One
slide** to focus on the current page or **Grid** to compare slides. Hover
over the rail to preview the slides or turn on **Slide thumbnails**
to keep the list open. **View** also controls rulers and zoom.

Turn on **Speaker notes**, write a note and choose **Save notes**. Notes
live in the slide's HTML as `<meta name="speaker-notes">`. Anyone who can
read the project can read them. The exported deck and audience view omit
these notes.

Use the menu beside **Present** to start from the beginning, present in
this window, enter full screen or open an audience window. Enable speaker
notes in that menu to see them while presenting. Move the audience window
to the second display and keep the presenter on your own display. Use the
arrow keys to change slides and Escape to exit.

Under **Export**, choose **Download slide deck** for one HTML file with
navigation. Open that file in a browser and choose **Print / PDF** to print
one slide per page. **Download this slide** saves just the current page.
See the [desktop slide controls](desktop-ui/README.md#design).

## Share and build

Click an artboard title to make it active. **Present** opens that page.
Use the arrow keys to move between pages. Under **Export**, download
the active page as HTML or choose **Build in this project** to ask the
agent to implement the design using your project's framework and components.

On desktop, choose **Open in browser** to print the active page. To print
an entire slide deck, use the downloaded deck's **Print / PDF** control.
In the web app, **Print or save as PDF** prints all artboards directly.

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
