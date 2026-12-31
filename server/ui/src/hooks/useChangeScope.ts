import { useState } from "react";
import { useLocalBranches } from "./useLocalBranches";
import { useWorkspaceInfo } from "./useWorkspaceInfo";
import type { GitStatus } from "../types/protocol";

// Use local references only. If a worktree outlives its starting branch,
// keep the comparison meaningful with the original commit.
export function useChangeScope(status: GitStatus, visible: boolean) {
	const linked = useWorkspaceInfo()?.worktree;
	const [choice, choose] = useState<string>();
	const [includeCommits, setIncludeCommits] = useState(!!linked?.baseHash);
	const [open, setOpen] = useState(false);
	const available = visible && !!status.head;
	const { names, ready, error, loading } = useLocalBranches(
		available && (open || includeCommits),
	);
	const start =
		!linked?.base || (ready && !names.includes(linked.base))
			? linked?.baseHash
			: undefined;
	const defaultName =
		start?.slice(0, 8) ??
		linked?.base ??
		["main", "master"].find((name) => names.includes(name)) ??
		status.branch;
	const name = choice ?? defaultName;
	const ref =
		!choice && start ? start : name ? "refs/heads/" + name : undefined;
	const base = available && includeCommits ? ref : undefined;
	const head = status.branch || status.head.slice(0, 8);
	const select = (all: boolean, branch?: string) => {
		if (branch !== undefined) choose(branch || undefined);
		setIncludeCommits(all);
		setOpen(false);
	};
	const control = available
		? {
				head,
				name,
				open,
				setOpen,
				names,
				loading,
				select,
				all: !!base,
				defaultName,
				error: error?.message,
			}
		: undefined;
	return { base, control, uncommitted: () => select(false) };
}
