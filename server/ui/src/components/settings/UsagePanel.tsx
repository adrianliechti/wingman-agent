import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { fetchJSON } from "../../api/http";
import { queryKeys } from "../../api/query";
import { isDraft, type SessionFields } from "../../state/sessionStore";
import { workspaceClient } from "../../state/workspaceClient";
import {
	contextRemainingPercent,
	formatTokens,
	sumUsage,
	type UsageRow,
} from "../../utils/usage";
import { DailyTokens, UsageCalendar } from "./UsageCharts";

function Stat({
	label,
	value,
	tokens = false,
}: {
	label: string;
	value: number;
	tokens?: boolean;
}) {
	return (
		<div>
			<dt className="text-xs text-fg-dim">{label}</dt>
			<dd
				className="mt-1 text-base font-medium tabular-nums"
				title={value.toLocaleString()}
			>
				{tokens ? formatTokens(value) : value.toLocaleString()}
			</dd>
		</div>
	);
}

export default function UsagePanel({
	sessionId,
	usage,
}: {
	sessionId: string;
	usage: SessionFields["usage"];
}) {
	const [source, setSource] = useState<string>();
	const desktop = useQuery({
		queryKey: queryKeys.usage.desktop,
		queryFn: ({ signal }) => fetchJSON<UsageRow[]>("/api/usage", { signal }),
		staleTime: 0,
		refetchInterval: 30_000,
	});
	const hasChat = !isDraft(sessionId);
	// Wait for the host counters before falling back to the current chat.
	// Otherwise the source and both charts would flip on first load.
	const useDesktop =
		!hasChat || (source ? source === "desktop" : desktop.data?.length !== 0);
	const chat = useQuery({
		queryKey: queryKeys.usage.chat(sessionId),
		queryFn: () => workspaceClient().usageRows(sessionId),
		enabled: hasChat && !useDesktop,
		staleTime: 0,
		refetchInterval: 15_000,
		gcTime: 0,
	});
	const query = useDesktop ? desktop : chat;
	const rows = query.data ?? [];
	const today = useMemo(
		() => new Date(query.dataUpdatedAt),
		[query.dataUpdatedAt],
	);
	const totals = sumUsage(rows, 30, today);
	const remaining = contextRemainingPercent(
		usage.lastInputTokens,
		usage.contextWindow,
	);
	return (
		<>
			<div className="flex flex-wrap items-center justify-between gap-2">
				<h3 className="font-semibold">Usage</h3>
				<select
					aria-label="Usage source"
					className="settings-control"
					value={useDesktop ? "desktop" : "chat"}
					onChange={(e) => setSource(e.target.value)}
				>
					<option value="desktop">Wingman Desktop</option>
					<option value="chat" disabled={!hasChat}>
						This chat
					</option>
				</select>
			</div>
			<p className="mt-2 mb-5 text-[13px] text-fg-dim">
				{useDesktop
					? "Requests through the Wingman Desktop gateway on this host."
					: "Usage reported for dated turns in this chat. Input counts the last request of each turn."}
			</p>
			{query.isPending ? (
				<p role="status">Loading usage…</p>
			) : query.isError && !query.data ? (
				<div role="alert">
					Couldn’t load usage.{" "}
					<button
						className="text-info underline"
						onClick={() => void query.refetch()}
					>
						Retry
					</button>
				</div>
			) : rows.length === 0 ? (
				<div className="rounded-lg border border-border p-5 text-center text-fg-muted">
					{useDesktop
						? "No Wingman Desktop requests recorded on this host."
						: "No dated turns in this chat yet."}
				</div>
			) : (
				<>
					<UsageCalendar
						today={today}
						rows={rows}
						unit={useDesktop ? "request" : "turn"}
					/>
					<h3 className="mt-6 border-t border-border pt-5 font-semibold">
						Last 30 days
					</h3>
					<dl className="my-4 grid grid-cols-2 gap-3 sm:grid-cols-4">
						<Stat
							label={useDesktop ? "Requests" : "Turns"}
							value={totals.requests}
						/>
						<Stat label="Errors" value={totals.errors} />
						<Stat label="Input tokens" value={totals.input} tokens />
						<Stat label="Output tokens" value={totals.output} tokens />
					</dl>
					<DailyTokens today={today} rows={rows} days={30} />
					{totals.cached > 0 && (
						<p className="mt-3 text-xs text-fg-dim">
							{totals.cached.toLocaleString()} cached input tokens
						</p>
					)}
				</>
			)}
			{hasChat && (usage.inputTokens > 0 || usage.outputTokens > 0) && (
				<section className="mt-6 border-t border-border pt-5">
					<h3 className="font-semibold">Current chat</h3>
					<dl className="my-4 grid grid-cols-3 gap-2">
						<Stat label="Input tokens" value={usage.inputTokens} tokens />
						<Stat label="Cached" value={usage.cachedTokens} tokens />
						<Stat label="Output tokens" value={usage.outputTokens} tokens />
					</dl>
					{remaining !== null && (
						<div className="flex flex-wrap items-center gap-3 text-[13px] text-fg-muted">
							<span>{remaining}% context left</span>
							<meter
								className="min-w-24 flex-1"
								aria-label="Context used"
								value={100 - remaining}
								max={100}
							/>
							<span>
								{formatTokens(usage.lastInputTokens)} of{" "}
								{formatTokens(usage.contextWindow)} tokens
							</span>
						</div>
					)}
				</section>
			)}
		</>
	);
}
