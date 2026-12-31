import {
	type DisclosureCache,
	Disclosures,
	useTurnDisclosures,
} from "./disclosures";
import { memo } from "react";
import type { Phase } from "../../types/protocol";
import { ReplyActions } from "../desktop/MessageActions";
import { EntryView, ActivityView } from "./entries";
import type { Turn } from "./turns";
import { TurnReviewCard } from "./TurnReviews";

interface TurnViewProps {
	cache?: DisclosureCache;
	turn: Turn;
	isActive: boolean;
	phase: Phase;
	onOpenFile?: (path: string, line?: number) => void;
}

export const TurnView = memo(function TurnView({
	cache,
	turn,
	isActive,
	phase,
	onOpenFile,
}: TurnViewProps) {
	const disclosures = useTurnDisclosures(turn.key, cache);
	return (
		<Disclosures value={disclosures}>
			{turn.rows.map((row, index) => {
				if (row.type === "activity")
					return (
						<ActivityView
							key={row.id}
							group={row}
							isActive={isActive}
							thinking={
								isActive &&
								phase === "thinking" &&
								index === turn.rows.length - 1
							}
							onOpenFile={onOpenFile}
						/>
					);
				const streaming =
					isActive &&
					index === turn.rows.length - 1 &&
					row.type === "assistant" &&
					phase === "streaming";
				return <EntryView key={row.id} entry={row} isStreaming={streaming} />;
			})}
			{!isActive && <ReplyActions turn={turn} />}
			<TurnReviewCard inputId={turn.user?.inputId} />
		</Disclosures>
	);
}, areTurnPropsEqual);

function areTurnPropsEqual(prev: TurnViewProps, next: TurnViewProps) {
	if (prev.cache !== next.cache || prev.onOpenFile !== next.onOpenFile)
		return false;
	if (
		prev.isActive !== next.isActive ||
		(prev.isActive && prev.phase !== next.phase)
	)
		return false;
	const a = prev.turn;
	const b = next.turn;
	if (a.key !== b.key || a.rows.length !== b.rows.length) return false;
	return a.rows.every((row, i) => {
		const other = b.rows[i];
		if (row === other) return true;
		return (
			row.type === "activity" &&
			other.type === "activity" &&
			row.entries.length === other.entries.length &&
			row.entries.every((entry, j) => entry === other.entries[j])
		);
	});
}
