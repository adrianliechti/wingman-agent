import assert from "node:assert/strict";
import test from "node:test";

import { languageForPath } from "../src/state/fileClient.ts";
import {
	delimitedSource,
	delimitedTable,
	jsonLines,
	parseJSONC,
	recordTable,
} from "../src/utils/dataTable.ts";
import {
	binaryPreviewKind,
	defaultFileView,
	textPreviewKind,
} from "../src/utils/filePreview.ts";

test("detects separators, directives and quoting independently of the suffix", () => {
	for (const [text, expected] of [
		['a;b\r\n"1,2";3,4\r\n"2,3";4,5', ";"],
		["a\tb\tc\n1\t2\t3", "\t"],
		['a|b\n1|"a,x"', "|"],
		['a,b\n1,"a;b;c" ', ","],
		['\uFEFFsep=;\r\n"a";"b"\n1;2', ";"],
	]) {
		const { separator } = delimitedSource(text, "csv");
		assert.equal(separator, expected);
	}
	const sample = 'left;"right;field"\n"quoted ""name""";"two\nlines"\n;\n';
	const table = delimitedTable(sample, ";", true);
	assert.deepEqual(table.columns, ["left", "right;field"]);
	assert.deepEqual(table.rows, [
		['quoted "name"', "two\nlines"],
		["", ""],
	]);
	assert.equal(delimitedTable(sample, ";", false).rows.length, 3);
	assert.throws(
		() => delimitedTable('a,b\n"unterminated', ",", true),
		/Unclosed/,
	);
	assert.equal(
		delimitedTable('a,b\n1,2\n"partial', ",", true, true).paged,
		true,
	);
});

test("visualizes JSON Lines with sparse, nested or mixed values", () => {
	const parsed = jsonLines(
		'{"first":1}\n\n{"second":{"n":2},"first":null}\r\n',
	);
	const result = recordTable(parsed.value);
	assert.deepEqual(result.columns, ["first", "second"]);
	assert.deepEqual(result.rows, [
		["1", undefined],
		[null, '{"n":2}'],
	]);
	assert.deepEqual(recordTable([1, false, "text"]).rows, [
		["1"],
		["false"],
		["text"],
	]);
	assert.deepEqual(recordTable([[1, 2], [3]]).columns, [
		"Column 1",
		"Column 2",
	]);
	assert.throws(() => jsonLines("{}\n\ninvalid"), /line 3/);
	assert.deepEqual(parseJSONC('{/*x*/"url":"https://example.com",//line\n}'), {
		url: "https://example.com",
	});
});

test("routes data, Scout extensions and bundled code languages", () => {
	for (const suffix of ["ndjson", "ndjon", "jsonl", "jsonlines"]) {
		assert.equal(textPreviewKind("records." + suffix), "jsonl");
		assert.equal(defaultFileView("records." + suffix), "preview");
	}
	assert.equal(
		binaryPreviewKind("file.PPTX", "application/zip", ["pptx"]),
		"document",
	);
	assert.equal(
		binaryPreviewKind("file.PARQUET", "application/octet-stream"),
		"parquet",
	);
	assert.equal(binaryPreviewKind("file.ods", ""), "extract");
	for (const [path, language] of Object.entries({
		"App.kt": "kotlin",
		"view.swift": "swift",
		"main.rs": "rust",
		"foo.py": "python",
		"example.ts": "typescript",
		"setup.psm1": "powershell",
		"Dockerfile.test": "dockerfile",
		"CMakeLists.txt": "cmake",
		"records.ndjson": "json",
		"query.sql": "sql",
		"source.unknown": "plaintext",
	})) {
		assert.equal(languageForPath(path), language, path);
	}
});
