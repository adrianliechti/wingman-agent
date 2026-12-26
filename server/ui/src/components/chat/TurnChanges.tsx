import { useQuery } from "@tanstack/react-query";
import { ChevronRight, GitCompareArrows } from "lucide-react";
import { useMemo } from "react";
import {
	getTurnReview,
	listTurnReviews,
	turnReviewKey,
} from "../../api/turnReviews";
import type { TurnReference } from "../../mainLayout";
import { ChangeReview, type ReviewFile } from "../ChangeReview";

// The turn's snapshots remain authoritative even after the working tree changes.
export function TurnChanges({
	turn,
	onAllChanges,
	onOpenFile,
}: {
	turn: TurnReference;
	onAllChanges: () => void;
	onOpenFile: (path: string) => void;
}) {
	const { sessionId, id } = turn;
	const reviews = useQuery({
		queryKey: turnReviewKey(sessionId),
		queryFn: ({ signal }) => listTurnReviews(sessionId, signal),
	});
	const detail = useQuery({
		queryKey: [...turnReviewKey(sessionId), id],
		queryFn: ({ signal }) => getTurnReview(sessionId, id, signal),
	});
	const review = reviews.data?.find((item) => item.id === id);
	const files = useMemo<ReviewFile[]>(() => {
		const stats = new Map(review?.files.map((file) => [file.path, file]));
		return (
			detail.data?.files.map((recorded): ReviewFile => {
				const { path, beforeExists, afterExists, movedFrom } = recorded;
				const counts = stats.get(path);
				return {
					key: path,
					path,
					original_path: movedFrom,
					recorded,
					status: !afterExists
						? "deleted"
						: !beforeExists && !movedFrom
							? "added"
							: "modified",
					added: counts?.added,
					removed: counts?.removed,
				};
			}) ?? []
		);
	}, [review, detail.data]);
	return (
		<section
			aria-label="Turn changes"
			className="flex h-full min-w-0 flex-col overflow-hidden text-[13px]"
		>
			<div className="min-h-0 flex-1">
				<ChangeReview
					key={id}
					files={files}
					selection={turn}
					onOpenFile={onOpenFile}
					toolbar={
						<>
							<GitCompareArrows
								size={15}
								className="mx-1 shrink-0 text-fg-muted"
							/>
							<span className="min-w-0 flex-1 truncate">
								Turn changes{review?.undone ? " · Undone" : ""}
							</span>
							<button
								type="button"
								className="flex items-center gap-1 rounded-md px-2 py-1 text-fg-muted hover:bg-bg-hover hover:text-fg"
								onClick={onAllChanges}
							>
								All changes <ChevronRight size={14} />
							</button>
						</>
					}
					empty={
						detail.isError ? (
							<div role="alert" className="p-4 text-danger">
								<p>{String(detail.error)}</p>
								<button
									type="button"
									className="mt-2 underline"
									onClick={() => void detail.refetch()}
								>
									Retry
								</button>
							</div>
						) : (
							<p role="status" className="p-4 text-fg-dim">
								{detail.isPending
									? "Loading diff…"
									: "No recorded file changes."}
							</p>
						)
					}
				/>
			</div>
			{detail.data?.untracked && (
				<p className="border-t border-border-subtle px-3 py-2 text-xs text-fg-dim">
					Commands and external tools may have made other changes.
				</p>
			)}
		</section>
	);
}
