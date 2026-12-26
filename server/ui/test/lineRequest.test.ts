import assert from "node:assert/strict";
import test from "node:test";
import {
	lineContext,
	lineLabel,
	lineMessage,
	lineAttachment,
	lineCard,
	linePrompt,
	lineTarget,
	locateTarget,
} from "../src/state/lineRequest.ts";
import type { ReviewLine } from "../src/state/reviewLines.ts";

const rows: ReviewLine[] = [
	{ kind: "context", old: 11, next: 13, text: "start" },
	{ kind: "remove", old: 12, text: "before" },
	{ kind: "add", next: 14, text: "after" },
	{ kind: "context", old: 13, next: 15, text: "end" },
	{ kind: "gap", old: 14, next: 16, count: 20 },
	{ kind: "note", text: "No newline at end of file" },
];
const row = (i: number) => rows[i];

test("deleted lines use original positions and exclude inserted lines", () => {
	const target = lineTarget("src/test.go", "staged", row, 1, 0, 3)!;
	assert.equal(lineLabel(target), "Lines 11–13");
	assert.equal(
		lineContext(target),
		"src/test.go:11-13 (staged, removed lines, original version)\n```\nstart\nbefore\nend\n```",
	);
	assert.deepEqual(locateTarget(target, 12, 1, row, rows.length, rows), {
		index: 1,
		changed: false,
	});
});

test("new-side selections skip deletions and requests retain the file and range", () => {
	const target = lineTarget("src/test.go", "turn changes", row, 2, 0, 3)!;
	assert.equal(
		lineMessage(target, "  please refactor  ", false),
		"please refactor\n\nsrc/test.go:13-15 (turn changes)\n```\nstart\nafter\nend\n```",
	);
	assert.match(
		lineMessage(target, "return true", true),
		/^Apply this suggested change:\nreturn true/,
	);
});

test("notes, hidden lines and selections across hidden lines cannot produce a misleading snippet", () => {
	for (const index of [4, 5])
		assert.equal(lineTarget("file", "comparison", row, index), null);
	assert.equal(lineTarget("file", "comparison", row, 0, 0, 5), null);
});

test("source comments include blank lines and keep embedded Markdown fences intact", () => {
	const source = (i: number): ReviewLine => ({
		kind: "context",
		next: i + 1,
		text: i ? "" : "```js\n~~~",
	});
	const target = lineTarget("notes.md", undefined, source, 0)!;
	assert.equal(lineContext(target), "notes.md:1\n````\n```js\n~~~\n````");
	assert.equal(
		lineLabel(lineTarget("notes.md", undefined, source, 1)!),
		"Line 2",
	);
});

test("opening folded context reanchors a draft and a disk edit cannot silently retarget it", () => {
	const target = lineTarget("a.ts", "unstaged", row, 2)!;
	const expanded: ReviewLine[] = [
		{ kind: "context", old: 10, next: 12, text: "previous" },
		...rows,
	];
	const get = (i: number) => expanded[i];
	assert.deepEqual(
		locateTarget(target, 14, 2, get, expanded.length, expanded),
		{ index: 3, changed: false },
	);
	expanded[3] = { kind: "add", next: 14, text: "different" };
	assert.deepEqual(
		locateTarget(target, 14, 2, get, expanded.length, expanded),
		{ index: 3, changed: true },
	);
	assert.equal(target.text, "after");
});

test("line attachments keep the user comment and the original snapshot separate", () => {
	const target = lineTarget("src/file.go", "staged", row, 1, 0, 3)!;
	const attachment = lineAttachment(target, 12, "Comment", "What changed? 🌊");
	const card = lineCard(JSON.parse(JSON.stringify(attachment)))!;
	assert.equal(card.body, "What changed? 🌊");
	assert.equal(card.text, "start\nbefore\nend");
	assert.equal(card.anchor, 12);
	assert.equal(card.removed, true);
	assert.equal(attachment.label, "src/file.go:11-13");
	assert.equal(
		attachment.modelRepresentation,
		lineMessage(target, card.body, false),
	);
	assert.ok(linePrompt([attachment]));
	assert.equal(linePrompt([lineAttachment(target, 12, "Context")]), "");
	assert.equal(
		lineCard({
			...attachment,
			_meta: { "wingman.line": { ...card, from: 999999 } },
		}),
		undefined,
	);
});

test("raw suggestion indentation and embedded fences survive the attachment round trip", () => {
	const target = {
		...lineTarget("README.md", undefined, row, 2)!,
		text: "```js\n~~~\n🧭",
	};
	const attachment = lineAttachment(target, 14, "Suggestion", "  new value\n");
	assert.equal(lineCard(attachment)?.body, "  new value\n");
	assert.equal(lineCard(attachment)?.text, target.text);
	assert.match(
		attachment.modelRepresentation!,
		/^Apply this suggested change:/,
	);
});
