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

test("conflicts cannot be applied, identical agent changes can be retired", () => {
	const file = {
		path: "normal.txt",
		status: "M",
		before: "before",
		after: "after",
	} as const;
	const files: WorktreeFile[] = [
		file,
		{ ...file, path: "conflict.txt", conflict: "same lines" },
		{ ...file, path: "same.txt", identical: true },
	];
	assert.deepEqual(
		selectableFiles(files, true).map((f) => f.path),
		["normal.txt", "same.txt"],
	);
	assert.deepEqual(selectableFiles(files, false), [file]);
	assert.equal(blockedReason(files[1]), "same lines");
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
