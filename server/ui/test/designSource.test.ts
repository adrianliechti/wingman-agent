import assert from "node:assert/strict";
import test from "node:test";
import {
	annotate,
	elementLines,
	hasArtboard,
	insertElement,
	layers,
	parseElements,
	readArtboard,
	readTweaks,
	removeElement,
	setArtboard,
	setStyle,
	setContent,
	setTitle,
	structure,
	printable,
	setTweak,
	setSpeakerNotes,
	speakerNotes,
	slideDeck,
} from "../src/state/designSource.ts";

import {
	isSlideDeck,
	shapeMarkup,
	slideFormats,
	starterSlide,
	tableMarkup,
} from "../src/state/designTemplates.ts";

const page = `<!doctype html>
<html>
<head>
	<title>Home &amp; more</title>
	<meta name="artboard" content="width=390, height=844">
	<style>a > b { content: "<p>" }</style>
</head>
<body>
	<!-- <h1>Old</h1> -->
	<h1 class="a > b">Hello</h1>
	<ul><li>One<li>Two</ul>
	<p>First<p>Second <b>bold</b></p>
	<svg><path d="M0 0"/></svg>
	<script>if (1 < 2) document.write("<h2>x</h2>")</script>
</body>
</html>
`;
const find = (html: string, tag: string, nth = 0) =>
	parseElements(html).filter((element) => element.tag === tag)[nth];
const inner = (html: string, tag: string, nth = 0) => {
	const { open, close } = find(html, tag, nth);
	return html.slice(open, close);
};

test("elements keep their source range, also with optional end tags", () => {
	assert.equal(inner(page, "h1"), "Hello");
	assert.equal(inner(page, "li", 0), "One");
	assert.equal(inner(page, "li", 1), "Two");
	assert.equal(inner(page, "p", 0), "First");
	assert.equal(inner(page, "p", 1), "Second <b>bold</b>");
	assert.equal(find(page, "h2"), undefined, "script text is not markup");
	const elements = parseElements(page);
	const path = elements.find((element) => element.tag === "path")!;
	assert.equal(elements[path.parent].tag, "svg");
});

test("a text edit keeps source attributes of nested layers", () => {
	const html = `<h1>Hello <span id='year'><b class=big>2027!</b></span></h1>`;
	assert.equal(
		setContent(
			html,
			find(html, "h1"),
			'Welcome <span id="year" style=""><b class="big">2027!</b></span>',
		),
		html.replace("Hello", "Welcome"),
	);
	assert.equal(
		setContent(html, find(html, "h1"), "First<br>Second"),
		"<h1>First<br>Second</h1>",
	);
});

test("annotating only adds ids", () => {
	const annotated = annotate(page);
	assert.equal(annotated.replace(/ data-w="\d+"/g, ""), page);
	const id = parseElements(page).findIndex(({ tag }) => tag === "h1");
	assert.match(annotated, new RegExp(`<h1 data-w="${id}" class`));
	assert.doesNotMatch(annotated, /<(script|style|title) data-w/);
});

test("layers keep source ids and hierarchy without template or SVG internals", () => {
	assert.equal(
		layers("<p>Altdorf&nbsp;&middot;&#160;Linthal &#x2192;</p>")[0].label,
		"Altdorf · Linthal →",
	);
	const html = `<head><title>Page</title></head><body><main aria-label="Hero">
	<h1>Title &amp; story</h1><img alt="Forest"><div hidden><p>Not shown</p></div>
	<svg id="graph"><path/><title>Graphic</title></svg></main>
	<template><section>Template</section></template><button>Save</button></body>`;
	const list = layers(html);
	assert.deepEqual(
		list.map(({ label, depth }) => [label, depth]),
		[
			["Hero", 0],
			["Title & story", 1],
			["Forest", 1],
			["graph", 1],
			["Save", 0],
		],
	);
	assert.equal(list[0].children, true);
	assert.equal(list[1].parent, list[0].id);
	assert.equal(list[3].children, false);
	for (const item of list)
		assert.equal(parseElements(html)[item.id].tag, item.tag);
});

test("a style change touches one attribute and leaves the rest alone", () => {
	const added = setStyle(page, find(page, "h1"), { color: "red" });
	assert.equal(added, page.replace("<h1 ", '<h1 style="color: red" '));
	const html = `<p style='background: url("a;b.png"); color: red' id=x>Hi</p>`;
	assert.equal(
		setStyle(html, find(html, "p"), { color: null, "font-size": "20px" }),
		`<p style="background: url(&quot;a;b.png&quot;); font-size: 20px" id=x>Hi</p>`,
	);
	const only = `<p style="color: red">Hi</p>`;
	assert.equal(setStyle(only, find(only, "p"), { color: null }), "<p >Hi</p>");
});

test("text is escaped and keeps its indentation", () => {
	const html = "<p>\n\tOld\n</p>";
	assert.equal(
		setContent(html, find(html, "p"), "a &lt; b &amp; c"),
		"<p>\n\ta &lt; b &amp; c\n</p>",
	);
});

test("inserting returns the new element and removing it restores the page", () => {
	const { source, id } = insertElement(page, "<div>New</div>");
	const element = parseElements(source)[id];
	assert.equal(source.slice(element.start, element.end), "<div>New</div>");
	assert.equal(removeElement(source, element).includes("New"), false);
	assert.deepEqual(elementLines(page, find(page, "h1")), {
		start: 10,
		end: 10,
		text: '<h1 class="a > b">Hello</h1>',
	});
});

test("a comment on a minified page includes only the selected element", () => {
	const html = "<main>\n<p>One</p><p>Two</p><p>Three</p></main>";
	assert.deepEqual(elementLines(html, find(html, "p", 1)), {
		start: 2,
		end: 2,
		text: "<p>Two</p>",
	});
});

test("artboard size and position live in the page", () => {
	assert.deepEqual(readArtboard(page, "home"), {
		title: "Home & more",
		width: 390,
		height: 844,
		x: undefined,
		y: undefined,
	});
	const moved = setArtboard(page, { width: 390, height: 844, x: 10.4, y: -5 });
	assert.match(moved, /content="width=390, height=844, x=10, y=-5"/);
	assert.equal(readArtboard("<h1>Bare</h1>", "bare").width, 1440);
	assert.equal(
		readArtboard(setArtboard("<h1>Bare</h1>", { width: 100, height: 50 }), "")
			.width,
		100,
	);
});

test("only actual artboard metadata identifies a page", () => {
	for (const html of [
		'<input name="artboard">',
		'<!-- <meta name="artboard"> -->',
		"<script>const tag = '<meta name=\"artboard\">'</script>",
		'<template><meta name="artboard"></template>',
		'<body><meta name="artboard">',
		'<meta data-name="artboard">',
		'<meta name="artboard-old">',
	])
		assert.equal(hasArtboard(html), false, html);
	assert.equal(hasArtboard('<META NAME="Artboard" content="width=400">'), true);
});

test("moving and naming a page preserves its doctype, SVG titles and other metadata", () => {
	const svg = "<svg><title>Icon label</title></svg>";
	const html = "<!doctype html>" + svg;
	assert.equal(readArtboard(html, "my-page").title, "my-page");
	const moved = setArtboard(html, { width: 489, height: 900 });
	assert.ok(moved.startsWith("<!doctype html>"));
	assert.ok(setTitle(moved, "Page").includes(svg));
	const custom =
		'<meta name="artboard" content="width=400, custom=box, x=30" data-extra="keep">';
	const changed = setArtboard(custom, {
		width: 500,
		height: 600,
		x: 40,
		y: -2,
	});
	assert.match(changed, /custom=box/);
	assert.match(changed, /data-extra="keep"/);
	assert.equal(readArtboard(changed, "").x, 40);
});

const css = `:root {
	--accent: #c2410c; /* tweak: Accent */
	--radius: 12px; /* tweak: Corners, 0..32 */
	--density: 1; /* tweak: Density, 0.75..1.5 by 0.25 */
	--weight: 600; /* tweak: Heading weight, 400|600|800 */
	--plain: 4px;
}`;

test("tweaks come from annotated custom properties", () => {
	const [accent, radius, density, weight, ...rest] = readTweaks(css);
	assert.equal(accent.kind, "color");
	assert.deepEqual(radius, {
		name: "--radius",
		label: "Corners",
		value: "12px",
		kind: "range",
		min: 0,
		max: 32,
		step: 1,
		unit: "px",
	});
	assert.equal(density.kind === "range" && density.step, 0.25);
	assert.deepEqual(weight.kind === "choice" && weight.options, [
		"400",
		"600",
		"800",
	]);
	assert.equal(rest.length, 0);
	assert.equal(
		setTweak(css, "--radius", "20px"),
		css.replace("--radius: 12px;", "--radius: 20px;"),
	);
	assert.equal(setTweak(css, "--radius", "1px; } body {"), css);
});

test("a title is added when the page has none", () => {
	assert.equal(
		setTitle("<!doctype html><p>x</p>", "A & B"),
		"<!doctype html>\n\t<title>A &amp; B</title><p>x</p>",
	);
	assert.match(setTitle(page, "New"), /<title>New<\/title>/);
});

test("the structure changes with elements, not with their content", () => {
	const styled = setStyle(page, find(page, "h1"), { color: "red" });
	assert.equal(structure(styled), structure(page));
	const { source } = insertElement(page, "<p>x</p>");
	assert.notEqual(structure(source), structure(page));
});

test("printing gives each artboard a page in its own size", () => {
	const html = printable([
		{ html: `<p title="a">1</p>`, width: 390, height: 844 },
		{ html: "2", width: 1920, height: 1080 },
	]);
	assert.match(html, /@page p0 \{ size: 390px 844px/);
	assert.match(html, /@page p1 \{ size: 1920px 1080px/);
	assert.match(html, /srcdoc="<p title=&quot;a&quot;>1<\/p>"/);
	assert.doesNotMatch(html, /allow-same-origin/);
});

test("speaker notes preserve literal markup, line breaks, and the original slide", () => {
	const text =
		'Say "hello" & show <mark>this</mark>.\nKeep &quot; and &#34; as typed.';
	const withNotes = setSpeakerNotes(page, text);
	assert.equal(speakerNotes(withNotes), text);
	assert.deepEqual(
		readArtboard(withNotes, "slide"),
		readArtboard(page, "slide"),
	);
	assert.equal(find(withNotes, "mark"), undefined);
	assert.equal(speakerNotes(setSpeakerNotes(withNotes, "new cue")), "new cue");
	assert.equal(setSpeakerNotes(withNotes, ""), page);
	const template =
		'<template><meta name="speaker-notes" content="example"></template>';
	assert.equal(speakerNotes(template), "");
	assert.equal(setSpeakerNotes(template, ""), template);
});

test("handouts contain individual sandboxed slides and omit duplicate note tags", () => {
	const slide = setSpeakerNotes(page, "first private cue").replace(
		"</head>",
		'<meta NAME="Speaker-Notes" content="second private cue"></head>',
	);
	const pages = [slide, page].map((html) => ({
		html,
		width: 960,
		height: 540,
	}));
	assert.doesNotMatch(printable(pages), /private cue|speaker-notes/i);
	const file = slideDeck(pages);
	assert.doesNotMatch(file, /private cue|speaker-notes/i);
	assert.equal(file.match(/<iframe sandbox="allow-scripts"/g)?.length, 2);
	assert.match(file, /@page p1 \{ size: 960px 540px/);
	assert.match(file, /Print \/ PDF/);
});

test("slide starters are numbered and keep their declared format", () => {
	for (const format of slideFormats) {
		const { width, height } = format;
		const html = starterSlide(format, 2);
		assert.deepEqual(readArtboard(html, "slide"), {
			title: "Slide 2",
			width,
			height,
			x: undefined,
			y: undefined,
		});
		assert.match(html, /<h1>Slide title<\/h1>/);
		assert.ok(isSlideDeck([{ name: "02-talk", width, height }]));
		assert.ok(!isSlideDeck([{ name: "website", width, height }]));
		assert.match(tableMarkup(format), /<thead><tr><th/);
	}
	assert.ok(!isSlideDeck([]));
	assert.ok(!isSlideDeck([{ name: "01-phone", width: 390, height: 844 }]));
	const ellipse = shapeMarkup("Ellipse", {
		x: 3.6,
		y: 6.1,
		width: 0,
		height: 20,
	});
	assert.match(ellipse, /left: 4px; top: 6px; width: 1px; height: 20px/);
	assert.match(ellipse, /border-radius: 50%/);
});
