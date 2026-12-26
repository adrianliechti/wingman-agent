import test from "node:test";
import assert from "node:assert/strict";
import { findInFile } from "../src/utils/findInFile.ts";

const base = {
	query: "go",
	case_sensitive: false,
	whole_word: false,
	regex: false,
};
test("find in file counts occurrences, including multiple UTF-16 columns on a line", () => {
	assert.deepEqual(findInFile("🌊Go go\nGo", { ...base }).hits, [
		{ line: 1, start: 2, end: 4 },
		{ line: 1, start: 5, end: 7 },
		{ line: 2, start: 0, end: 2 },
	]);
	assert.deepEqual(
		findInFile("🌊Go go\nGo", { ...base, case_sensitive: true }).hits,
		[{ line: 1, start: 5, end: 7 }],
	);
});
test("whole word boundaries follow the workspace's Unicode rules", () => {
	assert.deepEqual(
		findInFile("Golang _go go字 go𝟚 𝛿go\nGO", { ...base, whole_word: true })
			.hits,
		[{ line: 2, start: 0, end: 2 }],
	);
});
test("find escapes special characters, reports invalid regex, and bounds empty matches", () => {
	assert.deepEqual(findInFile("a*b", { ...base, query: "*" }).hits, [
		{ line: 1, start: 1, end: 2 },
	]);
	assert.ok(findInFile("a*b", { ...base, regex: true, query: "[" }).error);
	const many = findInFile("a".repeat(25000), {
		...base,
		regex: true,
		query: "b*",
	});
	assert.equal(many.hits.length, 20000);
	assert.equal(many.truncated, true);
});
