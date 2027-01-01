import { useState } from "react";
import { FloatingSurface } from "./ui/Floating";
import {
	contextRemainingPercent,
	formatTokens,
	shouldShowContextIndicator,
} from "../utils/usage";

export function UsageIndicator({
	meter = false,
	inputTokens,
	cachedTokens,
	outputTokens,
	lastInputTokens,
	contextWindow,
}: {
	meter?: boolean;
	inputTokens: number;
	cachedTokens: number;
	outputTokens: number;
	lastInputTokens: number;
	contextWindow: number;
}) {
	const [open, setOpen] = useState(false);
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const leftPercent = contextRemainingPercent(lastInputTokens, contextWindow);
	const visible = meter
		? leftPercent !== null
		: shouldShowContextIndicator(lastInputTokens, contextWindow);
	if (!visible && open) setOpen(false);
	if (!visible || leftPercent === null) return null;
	const used = Math.min(lastInputTokens, contextWindow);
	const usedPercent = Math.round((used / contextWindow) * 100);

	const freeTokens = Math.max(0, contextWindow - used);
	const tone =
		leftPercent <= 10
			? "text-danger"
			: leftPercent < 25
				? "text-warning"
				: "text-info";
	const hoverSummary = `${leftPercent}% context left · ${formatTokens(used)} of ${formatTokens(contextWindow)} used · ↑${formatTokens(inputTokens)} · ↓${formatTokens(outputTokens)}`;

	return (
		<>
			<button
				ref={setButton}
				type="button"
				className={`flex h-8 shrink-0 items-center rounded-md px-2 text-[11px] tabular-nums transition-colors hover:bg-bg-hover ${tone}`}
				title={hoverSummary}
				aria-label={`${leftPercent}% context left`}
				aria-haspopup="dialog"
				aria-expanded={open}
				onClick={() => setOpen((value) => !value)}
			>
				{meter ? (
					<span className="flex h-2.5 w-6 overflow-hidden rounded-[3px] border border-current p-px">
						<span
							className="h-full rounded-[1px] bg-current"
							style={{ width: `${usedPercent}%` }}
						/>
					</span>
				) : (
					`${leftPercent}%`
				)}
			</button>
			<FloatingSurface
				open={open}
				onOpenChange={setOpen}
				reference={button}
				placement={meter ? "top-end" : "bottom-end"}
				gap={6}
				role="dialog"
				label="Usage information"
				className="z-[100] w-72 rounded-lg border border-border bg-bg-elevated p-3 shadow-2xl"
			>
				<div className="text-[12px] font-medium text-fg">Context usage</div>
				<div className="mt-1 text-[11px] text-fg-muted">
					{formatTokens(used)} / {formatTokens(contextWindow)} tokens ·{" "}
					{usedPercent}% used
				</div>
				<div className="mt-2 h-1.5 overflow-hidden rounded-full bg-bg-active">
					<div
						className={`h-full rounded-full bg-current ${tone}`}
						style={{ width: `${usedPercent}%` }}
					/>
				</div>
				<dl className="mt-3 grid grid-cols-[1fr_auto] gap-x-4 gap-y-1.5 text-[11px]">
					<dt className="text-fg-dim">Free space</dt>
					<dd className="text-right font-mono text-fg-muted">
						{freeTokens.toLocaleString()} ({leftPercent}%)
					</dd>
					<dt className="text-fg-dim">Input tokens</dt>
					<dd className="text-right font-mono text-fg-muted">
						{inputTokens.toLocaleString()}
					</dd>
					<dt className="text-fg-dim">Cached input</dt>
					<dd className="text-right font-mono text-fg-muted">
						{cachedTokens.toLocaleString()}
					</dd>
					<dt className="text-fg-dim">Output tokens</dt>
					<dd className="text-right font-mono text-fg-muted">
						{outputTokens.toLocaleString()}
					</dd>
				</dl>
			</FloatingSurface>
		</>
	);
}
