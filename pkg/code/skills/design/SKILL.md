---
name: design
description: Create or refine pages, screens, slides and data dashboards on the design canvas.
---
# Design

Create visual work the user reviews on Wingman's design canvas. The canvas shows a folder: every HTML page in it with an `artboard` tag is an artboard, drawn beside the others and updated when the file changes.

Request: $ARGUMENTS

## Folder

Work in `designs/<name>/`, using the folder the user named or has open, otherwise a short name for the subject.

- `<artboard>.html` is one complete page. Set its name with `<title>` and its size with `<meta name="artboard" content="width=1440, height=900">` in the head. Never leave the tag out, because it is how the canvas finds designs in the project. Usual sizes: desktop 1440×900, phone 390×844, slide 1920×1080, square 1080×1080, letter 816×1056. A page taller than its artboard is shown in full, so size sections in pixels rather than `vh`. Slides and other fixed formats must fill their artboard and never exceed it. For other pages set the height to what the content needs, so that no empty band remains at the end.
- `tokens.css` holds the custom properties that all artboards share. Link it from each page and use the properties instead of repeating values.
- `data/` holds the CSV or JSON files that charts read, and `images/` the pictures. Code that several pages share can go into a classic script beside them.

Number the slides of a deck in the order they are shown: `01-title.html`, `02-problem.html`.

The canvas stores positions as `x` and `y` in the same meta tag. Leave them as they are and omit them on new artboards. Write static markup for anything the user may want to select and edit; use scripts for behavior and data. Do not depend on a build step or a CDN.

The user also edits these files directly on the canvas. Read a file again before changing it in a later turn, and keep their changes.

## Direction

Look for a design system first: `DESIGN.md` at the project root with `designs/design-system/tokens.css`, then the project's own tokens, components and existing screens. Follow what you find, including its fonts and its wording. With none of these, choose a direction that suits the subject and state it in one sentence.

If the audience, content or format is unclear and would change the result, ask up to three short questions before starting. Otherwise begin, and mention what you assumed.

Decide the hierarchy before the styling: what the reader should see first, and what they do next. Use real content from the request or the project. Do not invent figures, customers or quotes; mark missing content clearly as a placeholder. Leave out sections and decoration that carry no information. Check text contrast, and that nothing overflows its artboard.

## Design system

When asked for a design system, describe what the project already uses, not what you would prefer. Read its theme files, shared components and a few real screens.

- Write `DESIGN.md` at the project root: the character of the product in two sentences, then color roles, type, spacing and shape, the main components with their states, and what to avoid. Use the names from the code and give the file each value comes from. Keep it under 150 lines.
- Write `designs/design-system/tokens.css` with the same values. Every new design starts with a copy of this file, so also define `--background`, `--text`, `--accent` and `--radius`, `--font` as a font family list, and `--scale` as a plain number that multiplies font sizes, normally `1`.
- Write `designs/design-system/overview.html`, one artboard that shows the colors, the type and the main components in use.

Where the code contradicts itself, follow the more common choice and list the conflict. In a project without any interface, ask for the direction first.

## Options

When the user asks for options, make two to four that differ in layout, hierarchy or tone, not only in color. Give each its own file with a round and a letter, such as `1a-editorial.html` and `1b-dense.html`. A later round continues with `2a`. Keep earlier rounds, so the user can refer to `1b` at any time.

## Controls

The canvas turns annotated properties in `tokens.css` into controls that work without another request:

```css
:root {
  --accent: #b4532a; /* tweak: Accent */
  --radius: 10px; /* tweak: Corners, 0..32 */
  --density: 1; /* tweak: Density, 0.75..1.5 by 0.05 */
  --heading-weight: 600; /* tweak: Heading weight, 500|600|700 */
}
```

Annotate the three to six values with the most visible effect, and make sure each one changes the page.

## Data

Keep the data in `data/` and load it with `fetch("data/<file>")`, so that a new file updates the chart. Do not copy numbers into the markup. Check the columns, types and gaps in the file before choosing a chart, and compute totals from the rows. Draw charts with inline SVG or plain HTML. Label axes and units, start bars at zero, and show the source and the period. Handle loading, failed and empty states. For a dashboard put the few numbers that matter first; for an analysis lead with the finding and let the chart support it.

## Comments and handoff

A comment on the canvas arrives with the lines of the element it is about. Change that element, and others only where the comment calls for it.

When the user wants the design built, treat the pages as a reference: rebuild them with the project's framework, components and tokens instead of copying the HTML.

Finish by naming the artboards you created or changed and any open question. Do not describe the design at length, because the user can see it.
