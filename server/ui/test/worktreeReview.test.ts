import assert from "node:assert/strict";
import test from "node:test";
import type { WorktreeFile, Worktree } from "../src/api/worktrees.ts";
import {
	blockedReason,
	selectableFiles,
	validWorktreeName,
	worktreeState,
} from "../src/state/worktreeReview.ts";

test("worktree names stay a single component", () => {
	for (const name of ["login-fix", "UI_test", "123", "s".repeat(63)])
		assert.equal(validWorktreeName(name), true, name);
	for (const name of [
		"",
		"..",
		"a/b",
		"a\\b",
		" x",
		"-opt",
		"x.y",
		"s".repeat(64),
	])
		assert.equal(validWorktreeName(name), false, name);
});

test("conflicts and unsaved editors cannot be applied, identical agent changes can be retired", () => {
	const file = {
		path: "normal.txt",
		status: "M",
		before: "before",
		after: "after",
	} as const;
	const files: WorktreeFile[] = [
		file,
		{ ...file, path: "unsaved.txt" },
		{ ...file, path: "conflict.txt", conflict: "same lines" },
		{ ...file, path: "same.txt", identical: true },
	];
	const dirty = new Set(["unsaved.txt"]);
	assert.deepEqual(
		selectableFiles(files, dirty, true).map((f) => f.path),
		["normal.txt", "same.txt"],
	);
	assert.deepEqual(selectableFiles(files, dirty, false), [file]);
	assert.equal(blockedReason(files[2], dirty), "same lines");
	assert.match(blockedReason(files[1], dirty), /Save/);
});

test("agent changes remain distinguishable after the private checkout disappears", () => {
	const entry: Worktree = {
		name: "a",
		agent: true,
		changes: 1,
		inUse: true,
		path: "/tmp/x",
		branch: "",
		head: "",
		created: "",
	};
	assert.equal(worktreeState(entry), "Running");
	assert.equal(worktreeState({ ...entry, inUse: false }), "Interrupted");
	assert.equal(worktreeState({ ...entry, inUse: false, path: "" }), "Pending");
	assert.equal(worktreeState({ ...entry, agent: false, open: true }), "Open");
	assert.equal(
		worktreeState({ ...entry, agent: false, current: true }),
		"Current",
	);
});
