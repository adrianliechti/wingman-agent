import test from "node:test";
import assert from "node:assert/strict";
import { reviewLines } from "../src/state/reviewLines.ts";
import { searchReview, reviewHighlights } from "../src/state/findInChanges.ts";

test("search matches file names and changed lines, including removals, not context", () => {
	const patch = "@@ -30,2 +30,2 @@\n wind\n-wind speed\n+Wind and wind";
	const { matches } = searchReview(
		"staged:wind.ts",
		"wind.ts",
		patch,
		"wind",
		false,
	);
	assert.deepEqual(
		matches.map((hit) => [hit.line, hit.start]),
		[
			[0, 0],
			[-31, 0],
			[31, 0],
			[31, 9],
		],
	);
	const rows = reviewLines(patch);
	const before = reviewHighlights(rows, matches, matches[3]);
	assert.equal(before.current?.line, 4);
	const expanded = reviewHighlights(
		[
			{ kind: "context", text: "", old: 28, next: 28 },
			{ kind: "context", text: "", old: 29, next: 29 },
			...rows.slice(1),
		],
		matches,
		matches[3],
	);
	assert.equal(expanded.current, expanded.matches.get(5)?.[1]);
	assert.deepEqual(expanded.current, { line: 5, start: 9, end: 13 });
});

test("clearing the search removes file name and patch matches", () => {
	assert.deepEqual(
		searchReview("file", "file", "@@ -0,0 +1 @@\n+line", "", false).matches,
		[],
	);
});

test("a whitespace-only change is not counted when hidden", () => {
	const patch = "@@ -1 +1 @@\n-old line\n+old  line";
	assert.equal(
		searchReview("file", "file", patch, "old", false).matches.length,
		2,
	);
	assert.equal(
		searchReview("file", "file", patch, "old", true).matches.length,
		0,
	);
});
