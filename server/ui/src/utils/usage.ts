import type { ChatState } from "@microsoft/agent-host-protocol";

export function formatTokens(n: number): string {
	if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
	if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
	return String(n);
}

export function contextRemainingPercent(
	lastInputTokens: number,
	contextWindow: number,
): number | null {
	if (contextWindow <= 0 || lastInputTokens <= 0) return null;
	const used = Math.min(lastInputTokens, contextWindow);
	return Math.max(0, 100 - Math.round((used / contextWindow) * 100));
}

export function shouldShowContextIndicator(
	lastInputTokens: number,
	contextWindow: number,
): boolean {
	const remaining = contextRemainingPercent(lastInputTokens, contextWindow);
	return remaining !== null && remaining < 25;
}

// The same daily counters as Wingman Desktop. For a single chat, a request
// is one dated turn and the counters are those reported by its agent.
export interface UsageRow {
	date: string;
	model: string;
	requests: number;
	errors: number;
	input_tokens: number;
	output_tokens: number;
	cached_tokens?: number;
}

/** The local calendar day, as usage rows name it. */
export function dayKey(d: Date) {
	const pad = (n: number) => String(n).padStart(2, "0");
	return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

export function addDays(d: Date, days: number) {
	return new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);
}

export function chatUsageRows(
	chat: Pick<ChatState, "turns" | "activeTurn">,
): UsageRow[] {
	const rows: UsageRow[] = [];
	for (const turn of chat.activeTurn
		? [...chat.turns, chat.activeTurn]
		: chat.turns) {
		if (!turn.startedAt) continue;
		const date = new Date(turn.startedAt);
		if (!Number.isFinite(date.getTime())) continue;
		rows.push({
			date: dayKey(date),
			model: turn.usage?.model || "Unspecified model",
			requests: 1,
			errors: "state" in turn && turn.state === "error" ? 1 : 0,
			input_tokens: turn.usage?.inputTokens ?? 0,
			output_tokens: turn.usage?.outputTokens ?? 0,
			cached_tokens: turn.usage?.cacheReadTokens ?? 0,
		});
	}
	return rows;
}

export function sumUsage(rows: UsageRow[], days: number, now = new Date()) {
	const start = dayKey(addDays(now, 1 - days));
	const end = dayKey(now);
	const totals = { requests: 0, errors: 0, input: 0, output: 0, cached: 0 };
	for (const row of rows) {
		if (row.date < start || row.date > end) continue;
		totals.requests += row.requests;
		totals.errors += row.errors;
		totals.input += row.input_tokens;
		totals.output += row.output_tokens;
		totals.cached += row.cached_tokens ?? 0;
	}
	return totals;
}
