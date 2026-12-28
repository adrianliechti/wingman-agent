import assert from "node:assert/strict";
import test from "node:test";
import { parseInline } from "@tanstack/markdown";
import { markdownFile, markdownUrl } from "../src/utils/markdownFiles.ts";

const root = "/Users/me/console";
const origin = "http://127.0.0.1:53044";

function destination(markdown: string) {
	const [node] = parseInline(markdown, { urlTransform: markdownUrl });
	if (node.type === "link") return node.href;
	if (node.type === "image") return node.src;
	return "";
}

test("resolves Codex local paths and file URLs without flattening filenames", () => {
	for (const target of [
		`${root}/build/boot%20screen.png`,
		`file://${root}/build/boot%20screen.png`,
		`file://localhost${root}/build/boot%20screen.png`,
		`${origin}${root}/build/boot%20screen.png`,
		"<build/boot screen.png>",
		"./build/boot%20screen.png?rev=2",
	]) {
		const url = destination(`![Boot](${target})`);
		assert.equal(
			markdownFile(url, root, "", origin)?.path,
			"build/boot screen.png",
			target,
		);
	}
	assert.equal(markdownFile("docs/a%23b%25.png", root)?.path, "docs/a#b%.png");
	assert.equal(markdownFile("logs/run%3A42", root)?.path, "logs/run:42");
	assert.equal(
		markdownFile("../assets/logo.svg", root, "docs/guide.md")?.path,
		"assets/logo.svg",
	);
});

test("maps file line and column links to the workspace on macOS and Windows", () => {
	for (const target of [
		`${root}/main.go#L12C4`,
		`${root}/main.go:12:4`,
		"main.go:12:4",
	]) {
		assert.deepEqual(markdownFile(destination(`[source](${target})`), root), {
			path: "main.go",
			line: 12,
			column: 4,
		});
	}
	for (const target of [
		"file:///C:/Work/src/app.ts#L12-L15",
		"c:/work/src/app.ts:12",
	]) {
		const file = markdownFile(destination(`[source](${target})`), "C:\\Work");
		assert.equal(file?.path, "src/app.ts");
		assert.equal(file?.line, 12);
	}
});

test("preserves web destinations, anchors and loopback development servers", () => {
	for (const url of [
		"https://example.com/guide?q=foo#links",
		"//example.com/image.png",
		"#details",
		"mailto:someone@example.org",
		`${origin}/wingman`,
		`http://127.0.0.1:8000${root}/build/index.html`,
	]) {
		assert.equal(destination(`[Link](${url})`), url);
		assert.equal(markdownFile(url, root, "", origin), undefined);
	}
});

test("blocks outside paths, invalid escapes, and unsupported protocols", () => {
	for (const path of [
		"/Users/me/console-other/a.png",
		"file://another-host/Users/me/console/a.png",
		`${root}/../other`,
		"%2e%2e%2fsecret.png",
		"one/..%5c..%5csecret.png",
		"..:12",
		"a%00b.png",
		"bad%3",
	])
		assert.equal(markdownFile(path, root), null, path);
	for (const url of [
		"javascript:alert(1)",
		"data:text/html,hi",
		"vbscript:run",
		"data:image/svg+xml;base64,AAAA",
	]) {
		assert.equal(destination(`[Link](${url})`), "");
		assert.equal(destination(`![Image](${url})`), "");
	}
	const data = "data:image/png;base64,AAAA";
	assert.equal(destination(`[Link](${data})`), "");
	assert.equal(destination(`![Image](${data})`), data);
});
