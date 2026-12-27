import type { ChatEntry } from "../../types/session";
import { splitThought } from "./thought.ts";

export interface ToolGroup {
	type: "tools";
	id: string;
	entries: ChatEntry[];
}

export interface Turn {
	key: string;
	user: ChatEntry | null;
	rows: (ChatEntry | ToolGroup)[];
}

// Codex can emit one reasoning part per status heading, or several in one
// part. Join only adjacent heading-only parts. A real explanation gets its
// own disclosure and no timing is lost.
function onlyHeadings(entry: ChatEntry) {
	const { title, body } = splitThought(entry.content);
	return title && !body;
}

// Keep each message in the same keyed row as the turn grows. In particular,
// a tool starting after a streamed paragraph must not remount that paragraph.
export function buildTurns(entries: ChatEntry[]): Turn[] {
	const turns: Turn[] = [];
	for (let i = 0; i < entries.length; i++) {
		const entry = entries[i];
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
			entry.type === "reasoning" &&
			entries[i + 1]?.type === "reasoning" &&
			onlyHeadings(entry)
		) {
			let content = entry.content;
			let duration = entry.reasoningDuration;
			while (
				entries[i + 1]?.type === "reasoning" &&
				onlyHeadings(entries[i + 1])
			) {
				const next = entries[++i];
				content += "\n\n" + next.content;
				if (next.reasoningDuration !== undefined)
					duration = (duration ?? 0) + next.reasoningDuration;
			}
			turn.rows.push(
				content === entry.content
					? entry
					: { ...entry, content, reasoningDuration: duration },
			);
			continue;
		}
		if (entry.type !== "tool") {
			turn.rows.push(entry);
			continue;
		}
		const last = turn.rows.at(-1);
		if (last?.type === "tools") last.entries.push(entry);
		else
			turn.rows.push({
				type: "tools",
				id: `tools:${entry.id}`,
				entries: [entry],
			});
	}
	return turns;
}
