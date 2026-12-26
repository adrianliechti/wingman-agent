import assert from "node:assert/strict";
import test from "node:test";
import {
	type WorkspaceTab,
	draftSession,
	moveTab,
	placeWorkspaceTab,
} from "../src/mainLayout.ts";

const files: WorkspaceTab = { id: "files", type: "files", label: "Files" };

const file = (path: string): WorkspaceTab => ({
	id: `file:${path}`,
	type: "file",
	label: path.split("/").pop() ?? path,
	path,
});

test("placeWorkspaceTab replaces an existing preview tab", () => {
	const preview: WorkspaceTab = { ...file("a.go"), preview: true };
	const { tabs, replaced } = placeWorkspaceTab(
		[files, preview],
		file("b.go"),
		"preview",
	);
	assert.equal(replaced?.id, "file:a.go");
	assert.deepEqual(
		tabs.map((t) => t.id),
		["file:b.go"],
	);
	assert.equal(tabs[0].preview, true);
});

test("placeWorkspaceTab opens a file in place of the Files tab", () => {
	const changes: WorkspaceTab = {
		id: "changes",
		type: "changes",
		label: "Changes",
	};
	const { tabs } = placeWorkspaceTab(
		[files, changes],
		file("a.go"),
		"keep",
		new Set(),
	);
	assert.deepEqual(
		tabs.map((t) => t.id),
		["file:a.go", "changes"],
	);
});

test("placeWorkspaceTab promotes an existing preview on keep", () => {
	const preview: WorkspaceTab = { ...file("a.go"), preview: true };
	const { tabs } = placeWorkspaceTab([files, preview], file("a.go"), "keep");
	assert.equal(tabs[1].preview, undefined);
});

test("moveTab adjusts for the removal shift when moving right", () => {
	const tabs = moveTab([files, file("a.go"), file("b.go")], "files", 3);
	assert.deepEqual(
		tabs.map((t) => t.id),
		["file:a.go", "file:b.go", "files"],
	);
});

test("moveTab moves left without adjustment", () => {
	const tabs = moveTab([files, file("a.go"), file("b.go")], "file:b.go", 0);
	assert.deepEqual(
		tabs.map((t) => t.id),
		["file:b.go", "files", "file:a.go"],
	);
});

test("moveTab is a no-op for same position or unknown ids", () => {
	const tabs = [files, file("a.go")];
	assert.equal(moveTab(tabs, "files", 0), tabs);
	assert.equal(moveTab(tabs, "missing", 1), tabs);
});

test("new drafts have distinct request identities", () => {
	const first = draftSession();
	const second = draftSession();
	assert.notEqual(first.id, second.id);
	assert.equal(first.backendId, "wingman");
});
