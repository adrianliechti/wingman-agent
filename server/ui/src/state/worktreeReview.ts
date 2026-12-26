import type { Worktree, WorktreeFile } from "../api/worktrees.ts";

export function worktreeState(item: Worktree): string {
	if (item.current) return "Current";
	if (item.agent) {
		if (item.inUse) return "Running";
		return item.path ? "Interrupted" : "Pending";
	}
	if (item.open) return "Open";
	if (item.inUse) return "In use";
	return item.changes ? "Modified" : "Clean";
}

export function blockedReason(file: WorktreeFile): string {
	return file.conflict ?? "";
}

// Large and binary files require an explicit selection. A file that was
// already applied by hand can still be cleared from an agent's pending set.
export function selectableFiles(
	files: WorktreeFile[],

	agent: boolean,
): WorktreeFile[] {
	return files.filter(
		(file) => !blockedReason(file) && (agent || !file.identical),
	);
}

export function validWorktreeName(name: string): boolean {
	return /^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$/.test(name);
}
