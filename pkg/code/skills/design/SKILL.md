---
name: design
description: Create, review or refine pages, screens, slides, diagrams and dashboards on the Wingman design canvas.
---
# Design

Wingman's design canvas shows a folder of HTML artboards side by side and updates when files change. For a review alone, leave files unchanged. Report the most important findings first, with the affected artboard, element, evidence and a concrete remedy.

Request: $ARGUMENTS

## Folder

Work in `designs/<name>/`, using the folder the user named or has open, otherwise a short name for the subject.

- `<artboard>.html` is one complete page. Set its name with `<title>` and its size with `<meta name="artboard" content="width=1440, height=900">` in the head. The tag lets the canvas find the page. Common sizes are desktop 1440×900, phone 390×844, slide 1920×1080, square 1080×1080 and letter 816×1056. The canvas expands to show tall pages, so avoid sizing sections in `vh`. Fit slides and other fixed formats exactly. For other pages set the height to what the content needs.
- `tokens.css` holds the custom properties that all artboards share. Link it from each page and use the properties instead of repeating values.
- Keep images in `images/` and CSV, TSV or JSON files in `data/`. Use relative URLs within the folder. For offline export, link local CSS and classic scripts directly and use literal paths in `fetch("data/orders.csv")`. Avoid generated paths, remote dependencies and build steps. Exported HTML contains the referenced data.

The canvas stores positions as `x` and `y` in the same meta tag. Preserve existing positions and omit them on new artboards. Write static markup for anything the user may want to select and edit in Layers. Use semantic elements, descriptive headings and accessible names. Reserve scripts for behavior and data.

The user also edits these files directly on the canvas. Read a file again before changing it in a later turn, and keep their changes.

## Direction

Look for `DESIGN.md` at the project root and `designs/design-system/tokens.css`. Inspect the project's tokens, components and real screens. Reuse their type, spacing, interaction states and wording. With no existing direction, choose one that suits the audience and subject and state it in one sentence.

If the audience, content or format is unclear and would change the result, ask up to three short questions before starting. Otherwise begin, and mention what you assumed.

Decide what the reader should notice first and what they should do next. Use type scale, composition, contrast and whitespace to make that order clear. Use real content from the request or project. Mark missing content as a placeholder and never invent figures, customers or quotes.

## Design system

When asked for a design system, document what the project already uses.

- Write `DESIGN.md` at the project root. Cover the product's character, color roles, type, spacing, shape, the main components with their states, and what to avoid. Use the names from the code and give the file each value comes from. Keep it under 150 lines.
- Write `designs/design-system/tokens.css` with the same values. Every new design starts with a copy of this file, so also define `--background`, `--text`, `--accent` and `--radius`, `--font` as a font family list, and `--scale` as a plain number that multiplies font sizes, normally `1`.
- Write `designs/design-system/overview.html`, one artboard that shows the colors, the type and the main components in use.

Where the code contradicts itself, follow the more common choice and list the conflict. In a project without any interface, ask for the direction first.

## Options

When the user asks for options, vary layout, hierarchy or tone around the same content so the tradeoffs are clear. Give each its own file with a round and a letter, such as `1a-editorial.html` and `1b-dense.html`. A later round continues with `2a`. Keep earlier rounds so the user can refer to `1b` at any time.

## Controls

The canvas turns annotated properties in `tokens.css` into controls that work without another request.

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

Check the columns, types and gaps before choosing a chart. Compute totals from the rows so the chart stays current when data changes. Draw charts with inline SVG or plain HTML. Label axes and units, start bars at zero, and show the source and the period. Handle loading, failed and empty states. For dashboards put the key numbers first. For analysis lead with the finding and let the chart support it.

## Slides and diagrams

Number slides in presentation order, such as `01-title.html` and `02-problem.html`. Give each slide one point, a clear reading order and supporting evidence. Check the sequence at presentation size.

For architecture diagrams, trace the relevant code or supplied sources before drawing connections. Distinguish inferred links from verified ones. Use a sequence for interactions over time or a grouped map for ownership. Keep labels readable in a static export, label arrows with their direction and purpose, and provide a short text explanation for inline SVG.

## Feedback and verification

A canvas comment identifies an artboard and includes an element excerpt, its location and dimensions. Recheck the current source at that location. Keep edits scoped to the comment.

When a browser is available, inspect the rendered result at its declared size and any requested breakpoints. Check clipped or overlapping content, contrast, keyboard focus, missing assets and console errors. Try the main interaction and any controls you added. For editing tasks, fix issues and verify the result again. Say which checks you could only do from source.

When the user wants the design built, use the artboards as a reference and implement the result with the project's framework, components and tokens.

Keep the handoff short. Name the artboards you changed and any unresolved issues.
