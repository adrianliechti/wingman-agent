import assert from "node:assert/strict";
import test from "node:test";
import {
	reviewLines,
	pairReviewLines,
	hideWhitespaceChanges,
} from "../src/state/reviewLines.ts";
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

test("split review aligns unequal replacements, context, gaps and notes", () => {
	const rows = reviewLines(
		"@@ -3,4 +3,4 @@\n-a\n-b\n+A\n same\n-c\n+C\n+D\n\\ No newline at end of file",
	);
	assert.deepEqual(pairReviewLines(rows), [
		{ full: 0 },
		{ left: 1, right: 3 },
		{ left: 2, right: undefined },
		{ left: 4, right: 4 },
		{ left: 5, right: 6 },
		{ left: undefined, right: 7 },
		{ full: 8 },
	]);
});

test("ignore whitespace keeps real replacements in order with both line numbers", () => {
	const rows = reviewLines(
		"@@ -1,5 +1,5 @@\n-first\n-second\n- x = 3;\n-last\n-  \n+one\n+two\n+\n+x=3;\n+END",
	);
	assert.deepEqual(hideWhitespaceChanges(rows), [
		rows[0],
		rows[1],
		rows[5],
		rows[6],
		{ kind: "context", old: 3, next: 4, text: "x=3;" },
		rows[3],
		rows[9],
	]);
	assert.deepEqual(
		hideWhitespaceChanges(reviewLines("@@ -1,2 +1,3 @@\n same\n-  a\n+\t\n+a")),
		[],
	);
});
