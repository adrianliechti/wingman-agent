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
	const defaultName =
		linked?.base ??
		(linked?.baseHash
			? undefined
			: ["main", "master"].find((name) => names.includes(name)) ||
				status.branch);
	const selected = choice ?? defaultName;
	const missingBase =
		!!linked?.baseHash &&
		(!linked.base || (ready && !names.includes(linked.base)));
	const original = missingBase && !choice;
	const name = original ? linked!.baseHash!.slice(0, 8) : (selected ?? "");
	const ref = original
		? linked!.baseHash
		: selected
			? "refs/heads/" + selected
			: undefined;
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
				defaultName: missingBase ? linked?.baseHash?.slice(0, 8) : defaultName,
				error: error?.message,
			}
		: undefined;
	return { base, control, uncommitted: () => select(false) };
}
