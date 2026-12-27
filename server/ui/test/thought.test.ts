import assert from "node:assert/strict";
import test from "node:test";
import { splitThought } from "../src/components/chat/thought.ts";

test("a thought heading replaces its generic label without repeating the title", () => {
	for (const title of [
		"**Checking paths**",
		"__Checking paths__",
		"### Checking paths",
	]) {
		assert.deepEqual(splitThought("  " + title + "\r\n"), {
			title: "Checking paths",
			body: "",
		});
		assert.deepEqual(splitThought(title + "\r\n\r\nRead `main.rs`.\n\nMore."), {
			title: "Checking paths",
			body: "Read `main.rs`.\n\nMore.",
		});
	}
});

test("inline emphasis stays in Markdown and a partial title is only promoted while streaming", () => {
	for (const body of [
		"**Here** is my **plan**",
		"Plain text",
		"**Unfinished",
		"##tag",
		"a **bold** word",
	]) {
		assert.deepEqual(splitThought(body), { title: "", body });
	}
	for (const suffix of ["", "*", "**"])
		assert.deepEqual(
			splitThought("**Building rust-shell head" + suffix, true),
			{ title: "Building rust-shell head", body: "" },
		);
});
