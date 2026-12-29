import assert from "node:assert/strict";
import test from "node:test";
import { standalone } from "../src/state/designExport.ts";

test("an export includes data loaded from this page's scripts only", async () => {
	const html = `<html><head><link rel="stylesheet" href="tokens.css"><script defer src="./total.js?v=2"></script></head>
	<body><script>fetch('./data/rates.json')</script></body></html>`;
	const files: Record<string, string> = {
		"tokens.css": ":root{--a:1}",
		"total.js": 'fetch("data/a.csv", {cache: "reload"})',
		"data/a.csv": "x,</script>",
		"data/rates.json": '{"usd":1}',
	};
	const loaded: string[] = [];
	const result = await standalone(html, async (path, as) => {
		assert.equal(as, "text");
		loaded.push(path);
		return files[path];
	});
	assert.deepEqual(loaded.sort(), Object.keys(files).sort());
	assert.match(result, /<style>\n:root\{--a:1\}\n<\/style>/);
	assert.match(result, /defer src="data:text\/javascript/);
	assert.match(result, /data\/a.csv/);
	assert.match(result, /\.\/data\/rates.json/);
	assert.doesNotMatch(result, /<link/);
	assert.equal(result.match(/<\/script>/g)?.length, 3);
});

test("stylesheets resolve relative images and fonts, preserving media and fragment links", async () => {
	const html = `<link rel="stylesheet" href="styles/page.css" media="print"><img src = './images/a%20b.png'><i style="background: url(images/a.png)">images/a.png</i><svg><use href="icons.svg#ok"/></svg>`;
	const result = await standalone(html, async (path, as) => {
		if (as === "text") {
			assert.equal(path, "styles/page.css");
			return 'a{background: url( "../images/a.png" )} @font-face{src:url(font.woff2)}';
		}
		return "data:" + path;
	});
	assert.match(result, /<style media="print">/);
	assert.match(result, /url\("data:images\/a.png"\)/);
	assert.match(result, /url\("data:styles\/font.woff2"\)/);
	assert.match(result, /src="data:images\/a b.png"/);
	assert.match(result, /url\(&quot;data:images\/a.png&quot;\)">images\/a.png/);
	assert.match(result, /href="data:icons.svg#ok"/);
});

test("the exporter never follows external or out-of-folder URLs", async () => {
	const html = `<img src="../outside.png"><img src="%2e%2e/outside.png"><img src="images/..%2f../outside.png"><img src="data:image/png;base64,a"><img src="https://site.example/x.png"><img src="/root.png"><img src="bad%xx"><img src=".private/image.png"><svg><use href="#ok"/></svg><script>fetch("//example.com/data.json")</script>`;
	assert.equal(await standalone(html, async (path) => assert.fail(path)), html);
});

test("comments, code examples and non-executable scripts never include private files", async () => {
	const html = `<script type="application/json">{"sample":"fetch('data/secret.csv')"}</script>
	<script>
	// fetch("data/private.csv")
	/* fetch('data/internal.csv') */
	const sample = "fetch('example.json')";
	</script>
	<style>/* background: url(old.png) */h1::before{content:"url(icon.png)"}</style>`;
	assert.equal(await standalone(html, async (path) => assert.fail(path)), html);
});

test("responsive image candidates keep descriptors and embedded data", async () => {
	const result = await standalone(
		'<img srcset="data:image/png;base64,aabb 1x, small.png 2x, large.png 3x">',
		async (path) => "data:" + path,
	);
	assert.equal(
		result,
		'<img srcset="data:image/png;base64,aabb 1x, data:small.png 2x, data:large.png 3x">',
	);
});

test("nested CSS imports keep media conditions, resolve their own URLs and stop at cycles", async () => {
	const files: Record<string, string> = {
		"theme/main.css": '@import "./fonts/sans.css" screen;',
		"theme/fonts/sans.css":
			"@import url(../main.css); @font-face {src: url(font.woff2)}",
	};
	const loaded: string[] = [];
	const result = await standalone(
		'<link rel="stylesheet" href="theme/main.css">',
		async (path, as) => {
			loaded.push(path);
			return as === "text" ? files[path] : "data:" + path;
		},
	);
	assert.deepEqual(loaded, [...Object.keys(files), "theme/fonts/font.woff2"]);
	assert.match(result, /@import url\("data:text\/css;.*"\) screen;/);
	assert.match(
		decodeURIComponent(result),
		/url\("data:theme\/fonts\/font.woff2"\)/,
	);
});
