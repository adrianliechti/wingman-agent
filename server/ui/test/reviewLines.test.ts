import assert from "node:assert/strict";
import test from "node:test";
import { reviewLines } from "../src/state/reviewLines.ts";
import { unifiedDiff } from "../src/state/unifiedDiff.ts";

test("an expanded diff keeps line numbers across insertions and omitted context", () => {
	const original = "a\nb\nc\nd\ne\nf\ng";
	const patch = unifiedDiff(
		{ path: "one", content: original },
		{ path: "one", content: "a\nb\nnew\nc\nd\nf\ng" },
		{ context: 0 },
	);
	assert.deepEqual(reviewLines(patch, original), [
		{ kind: "gap", old: 1, next: 1, count: 2 },
		{ kind: "add", next: 3, text: "new" },
		{ kind: "gap", old: 3, next: 4, count: 2 },
		{ kind: "remove", old: 5, text: "e" },
		{ kind: "gap", old: 6, next: 6, count: 2 },
	]);
});

test("a file header is distinct from content that starts with plus or minus signs", () => {
	const source = "--before\r\nsame\r\n";
	assert.deepEqual(
		reviewLines(
			"--- a/file\n+++ b/file\n@@ -1,2 +1,2 @@\n---before\r\n+++after\r\n same\r\n",
			source,
		),
		[
			{ kind: "remove", old: 1, text: "--before" },
			{ kind: "add", next: 1, text: "++after" },
			{ kind: "context", old: 2, next: 2, text: "same" },
		],
	);
});

test("added, deleted, missing-newline, and metadata-only diffs", () => {
	const one = { path: "file", content: "hello" };
	const note = { kind: "note", text: "No newline at end of file" };
	assert.deepEqual(reviewLines(unifiedDiff(undefined, one)), [
		{ kind: "add", next: 1, text: "hello" },
		note,
	]);
	assert.deepEqual(reviewLines(unifiedDiff(one, undefined), one.content), [
		{ kind: "remove", old: 1, text: "hello" },
		note,
	]);
	assert.deepEqual(
		reviewLines(unifiedDiff(one, { ...one, path: "moved" }), one.content),
		[],
	);
	assert.deepEqual(reviewLines(unifiedDiff(undefined, undefined)), []);
});
