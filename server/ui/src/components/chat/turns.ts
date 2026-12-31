import type { ChatEntry } from "../../types/session";

export interface ActivityGroup {
	type: "activity";
	id: string;
	entries: ChatEntry[];
}

export interface Turn {
	key: string;
	user: ChatEntry | null;
	rows: (ChatEntry | ActivityGroup)[];
}

// Collect all thoughts and tools between two messages in a single row. Blank
// parts must not split it, as models can send empty thoughts and text between
// tool calls. Keep each message in the same keyed row as the turn grows. In
// particular, a tool starting after a streamed paragraph must not remount it.
export function buildTurns(entries: ChatEntry[]): Turn[] {
	const turns: Turn[] = [];
	for (const entry of entries) {
		const startsTurn = entry.type === "user" && !entry.steering;
		let turn = turns.at(-1);
		if (!turn || startsTurn) {
			turn = {
				key: startsTurn ? entry.id : "turn-0",
				user: startsTurn ? entry : null,
				rows: [],
			};
			turns.push(turn);
		}
		if (
			(entry.type === "reasoning" || entry.type === "assistant") &&
			!entry.content.trim() &&
			!entry.images?.length
		)
			continue;
		if (entry.type !== "tool" && entry.type !== "reasoning") {
			turn.rows.push(entry);
			continue;
		}
		const last = turn.rows.at(-1);
		if (last?.type === "activity") last.entries.push(entry);
		else
			turn.rows.push({
				type: "activity",
				id: `activity:${entry.id}`,
				entries: [entry],
			});
	}
	return turns;
}
