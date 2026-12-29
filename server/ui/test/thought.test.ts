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

test("status headings use the latest one and retain earlier headings without asterisks", () => {
	assert.deepEqual(
		splitThought(
			"**Planning**\n\n*Checking*\n**Checking**\n\n### **Verifying**",
		),
		{ title: "Verifying", body: "", earlier: ["Planning", "Checking"] },
	);
	assert.deepEqual(splitThought("**Planning**\n\n**Check", true), {
		title: "Check",
		body: "",
		earlier: ["Planning"],
	});
	for (const text of [
		"* Item",
		"*one* and *two*",
		"**",
		"* * *",
		"**Unclosed*",
	]) {
		assert.deepEqual(splitThought(text), { title: "", body: text });
	}
	assert.deepEqual(splitThought("*Checking*\n\n**Step 1**\n\nRead the file."), {
		title: "Checking",
		body: "**Step 1**\n\nRead the file.",
	});
});
