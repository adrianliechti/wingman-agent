import assert from "node:assert/strict";
import test from "node:test";
import {
	annotate,
	elementLines,
	insertElement,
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
	standalone,
} from "../src/state/designSource.ts";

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

test("annotating only adds ids", () => {
	const annotated = annotate(page);
	assert.equal(annotated.replace(/ data-w="\d+"/g, ""), page);
	const id = parseElements(page).findIndex(({ tag }) => tag === "h1");
	assert.match(annotated, new RegExp(`<h1 data-w="${id}" class`));
	assert.doesNotMatch(annotated, /<(script|style|title) data-w/);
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
		text: '\t<h1 class="a > b">Hello</h1>',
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

test("a standalone page carries its stylesheet and data", () => {
	const html = `<html><head><link rel="stylesheet" href="tokens.css"></head><body></body></html>`;
	const result = standalone(html, {
		text: { "tokens.css": ":root{--a:1}", "data/a.csv": "x,</script>" },
	});
	assert.match(result, /<style>\n:root\{--a:1\}\n<\/style>/);
	assert.doesNotMatch(result, /<link/);
	assert.equal(result.match(/<\/script>/g)?.length, 1);
});

test("a standalone page carries its images", () => {
	const html = `<img src="images/a.png"><img src='./images/a.png'><i style="background: url(images/a.png)">images/a.png</i><img src="images/a.png.webp">`;
	assert.equal(
		standalone(html, { binary: { "images/a.png": "data:1" } }),
		`<img src="data:1"><img src='data:1'><i style="background: url(data:1)">images/a.png</i><img src="images/a.png.webp">`,
	);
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
