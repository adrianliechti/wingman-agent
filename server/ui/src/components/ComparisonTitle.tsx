import { ArrowRight } from "lucide-react";
import type { GitCompare } from "../types/protocol";
import { ChangeCounts } from "./ChangeList";

export function ComparisonTitle({ comparison }: { comparison: GitCompare }) {
	const { base, base_hash, head, head_hash, files } = comparison;
	const totals = files.reduce(
		(sum, file) => ({
			added: sum.added + (file.added ?? 0),
			removed: sum.removed + (file.removed ?? 0),
		}),
		{ added: 0, removed: 0 },
	);
	return (
		<>
			<div className="flex min-w-0 flex-1 items-center gap-2 text-[13px]">
				<RevisionLabel label={base} hash={base_hash} />
				<ArrowRight size={14} className="shrink-0 text-fg-dim" />
				<RevisionLabel label={head} hash={head_hash} />
			</div>
			<span className="truncate px-1 text-[12.5px] text-fg-dim">
				{files.length} changed {files.length === 1 ? "file" : "files"}
			</span>
			<span className="mr-2">
				<ChangeCounts file={totals} />
			</span>
		</>
	);
}

function RevisionLabel({ label, hash }: { label: string; hash: string }) {
	const text =
		label === ":worktree"
			? "Working tree"
			: label === ":empty"
				? "Empty tree"
				: label === hash
					? hash.slice(0, 7)
					: label;
	return (
		<span
			className="truncate text-fg"
			title={hash ? `${text} (${hash})` : text}
		>
			{text}
		</span>
	);
}
