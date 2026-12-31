import assert from "node:assert/strict";
import test from "node:test";
import { thoughtTitle } from "../src/components/chat/thought.ts";

test("a whole heading line names the thought", () => {
	for (const title of [
		"**Checking paths**",
		"__Checking paths__",
		"### Checking paths",
		"### **Checking paths**",
	]) {
		assert.equal(thoughtTitle("  " + title + "\r\n"), "Checking paths");
		assert.equal(
			thoughtTitle(title + "\r\n\r\nRead `main.rs`.\n\nMore."),
			"Checking paths",
		);
	}
});

test("the latest heading wins, and an unfinished one does not replace it yet", () => {
	const text = "**Planning**\n\nRead the file.\n\n*Checking*\n\nMore.";
	assert.equal(thoughtTitle(text), "Checking");
	assert.equal(thoughtTitle(text + "\n\n**Verif"), "Checking");
	assert.equal(thoughtTitle(text + "\n\n**Verifying**"), "Verifying");
});

test("inline emphasis, lists and code are not headings", () => {
	for (const text of [
		"",
		"Plain text",
		"**Here** is my **plan**",
		"a **bold** word",
		"**Unfinished",
		"**Unclosed*",
		"##tag",
		"* Item",
		"*one* and *two*",
		"**",
		"* * *",
		"```sh\n# Install\nnpm ci\n```",
		"~~~\n# Unclosed block",
	])
		assert.equal(thoughtTitle(text), undefined, text);
});

test("fenced examples can contain shorter fences and apparent headings", () => {
	const sample = "**Reviewing**\n````md\n```\n# Example\n```\n`````";
	assert.equal(thoughtTitle(sample), "Reviewing");
	assert.equal(thoughtTitle(sample + "\n# Next"), "Next");
	assert.equal(thoughtTitle("~~~\n~~~md\n# Example\n~~~"), undefined);
});
