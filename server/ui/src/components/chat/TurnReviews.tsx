import { useContext, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
	ChevronRight,
	CircleAlert,
	CircleCheck,
	CircleDashed,
	CircleX,
} from "lucide-react";
import {
	turnReviewKey,
	undoTurn,
	type TurnFileStats,
	type TurnReview,
} from "../../api/turnReviews";
import { invalidateGitIndexQueries } from "../../api/query";
import { useToast } from "../ui/Feedback";
import { FileIcon } from "../ui/FileIcon";
import { TurnReviewsContext } from "./turnReviewContext";

const validations: Record<string, { label: string; icon: React.ReactNode }> = {
	passed: {
		label: "Validation passed",
		icon: <CircleCheck size={12} className="text-success" />,
	},
	failed: {
		label: "Validation failed",
		icon: <CircleX size={12} className="text-danger" />,
	},
	outdated: {
		label: "Checks predate the latest edits",
		icon: <CircleAlert size={12} />,
	},
	not_confirmed: {
		label: "Validation not confirmed",
		icon: <CircleDashed size={12} />,
	},
	not_run: { label: "Validation not run", icon: <CircleDashed size={12} /> },
};

const visibleFiles = 3;

export function TurnReviewCard({ inputId }: { inputId?: string }) {
	const context = useContext(TurnReviewsContext);
	const review = context.reviews.get(inputId ?? "");
	const [expanded, setExpanded] = useState(false);
	const [undoing, setUndoing] = useState(false);
	const client = useQueryClient();
	const toast = useToast();

	if (
		!review ||
		review.outcome === "running" ||
		(!review.files.length &&
			!review.checks.length &&
			review.outcome !== "incomplete")
	)
		return null;
	const count = review.files.length;
	const largest = Math.max(
		...review.files.map((file) => file.added + file.removed),
	);
	const added = review.files.reduce((sum, file) => sum + file.added, 0);
	const removed = review.files.reduce((sum, file) => sum + file.removed, 0);
	const undoDisabled =
		!context.available ||
		context.active ||
		review.uncertain ||
		review.undone ||
		undoing;
	const undo = async () => {
		if (undoDisabled) return;
		setUndoing(true);
		try {
			await undoTurn(context.session, review.id);
			await client.invalidateQueries({
				queryKey: turnReviewKey(context.session),
			});
			void invalidateGitIndexQueries(client);
			toast({ title: "Tracked edits undone", tone: "success" });
		} catch (error) {
			toast({
				title: "Could not undo this turn",
				description: String(error),
				tone: "error",
			});
		} finally {
			setUndoing(false);
		}
	};
	return (
		<div data-turn-review className="mb-6 min-w-0 text-[13px]">
			{count > 0 && (
				<div className="overflow-hidden rounded-xl border border-border-subtle">
					<div className="flex items-center border-b border-border-subtle">
						<button
							type="button"
							className="flex min-w-0 flex-1 items-center gap-2 px-4 py-2.5 text-left transition-colors hover:bg-bg-hover"
							title="Review this turn in Changes"
							onClick={() => context.onOpenChanges?.(review.id)}
						>
							<span className="truncate">
								Changed {count} {count === 1 ? "file" : "files"}
							</span>
							<LineCounts added={added} removed={removed} />
						</button>
						<button
							type="button"
							className="mr-1 shrink-0 rounded-lg px-3 py-1.5 text-fg-dim hover:bg-bg-hover hover:text-fg disabled:cursor-default disabled:opacity-60"
							title="Undo stops if a file has changed since the agent edited it."
							aria-label={review.undone ? "Edits undone" : "Undo tracked edits"}
							disabled={undoDisabled}
							onClick={undo}
						>
							{review.undone ? "Undone" : undoing ? "Undoing…" : "Undo"}
						</button>
					</div>
					<div className="p-1.5">
						{review.files
							.slice(0, expanded ? count : visibleFiles)
							.map((file) => (
								<button
									key={file.path}
									type="button"
									className="flex w-full min-w-0 items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-fg-muted transition-colors hover:bg-bg-hover hover:text-fg"
									title={file.path}
									onClick={() => context.onOpenChanges?.(review.id, file.path)}
								>
									<ChangedFile file={file} largest={largest} />
								</button>
							))}
						{count > visibleFiles && (
							<button
								type="button"
								aria-expanded={expanded}
								className="flex w-full rounded-lg py-1.5 pl-8 text-left text-fg-dim hover:bg-bg-hover hover:text-fg"
								onClick={() => setExpanded(!expanded)}
							>
								{expanded ? "Show less" : `Show ${count - visibleFiles} more`}
							</button>
						)}
					</div>
				</div>
			)}
			<Checks review={review} />
		</div>
	);
}

function Checks({ review }: { review: TurnReview }) {
	const validation =
		validations[review.validation] ?? validations.not_confirmed;
	const incomplete = review.outcome === "incomplete";
	if (!review.checks.length && !incomplete && review.validation === "not_run")
		return null;
	const label = (
		<>
			{validation.icon}
			{validation.label}
			{incomplete ? " · Incomplete" : ""}
		</>
	);
	if (!review.checks.length)
		return (
			<p className="mt-2 flex items-center gap-1.5 text-xs text-fg-dim">
				{label}
			</p>
		);
	return (
		<details className="group mt-2 text-xs text-fg-dim">
			<summary className="flex cursor-pointer list-none items-center gap-1.5 py-1 hover:text-fg [&::-webkit-details-marker]:hidden">
				{label}
				<ChevronRight size={13} className="group-open:rotate-90" />
			</summary>
			{review.checks.map((check, index) => (
				<div key={index} className="py-1 font-mono break-words">
					<span
						className={
							check.outcome === "passed" ? "text-success" : "text-warning"
						}
					>
						{check.outcome.replaceAll("_", " ")}
						{check.exitCode !== undefined ? ` (exit ${check.exitCode})` : ""}
					</span>{" "}
					· {check.command}
					{check.workdir && <span> · {check.workdir}</span>}
				</div>
			))}
		</details>
	);
}

export function LineCounts({
	added,
	removed,
}: {
	added: number;
	removed: number;
}) {
	return (
		<span className="shrink-0 tabular-nums">
			{(added > 0 || !removed) && (
				<span className="text-success">+{added}</span>
			)}{" "}
			{removed > 0 && <span className="text-danger">−{removed}</span>}
		</span>
	);
}

function ChangedFile({
	file,
	largest,
}: {
	file: TurnFileStats;
	largest: number;
}) {
	const slash = file.path.lastIndexOf("/");
	return (
		<>
			<FileIcon path={file.path} className="text-fg-dim" />
			<span className="flex min-w-0 flex-1 items-baseline gap-2">
				<span className="max-w-full shrink-0 truncate">
					{file.path.slice(slash + 1)}
				</span>
				{slash > 0 && (
					<span className="turn-file-directory min-w-0 truncate text-[12px] text-fg-dim">
						{file.path.slice(0, slash)}
					</span>
				)}
			</span>
			{file.added || file.removed ? (
				<span
					className="flex shrink-0 items-center gap-0.5"
					style={{
						width: Math.max(10, ((file.added + file.removed) / largest) * 48),
					}}
					title={`+${file.added} −${file.removed}`}
				>
					<span className="sr-only">
						{file.added} added, {file.removed} removed
					</span>
					{file.added > 0 && (
						<span
							className="h-1 min-w-1 rounded-full bg-success"
							style={{ flexGrow: file.added }}
						/>
					)}
					{file.removed > 0 && (
						<span
							className="h-1 min-w-1 rounded-full bg-danger"
							style={{ flexGrow: file.removed }}
						/>
					)}
				</span>
			) : (
				<span className="text-xs text-fg-dim">
					{file.movedFrom
						? "Renamed"
						: !file.afterExists
							? "Deleted"
							: !file.beforeExists
								? "Added"
								: "Modified"}
				</span>
			)}
		</>
	);
}
