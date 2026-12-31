import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, ChevronUp, X, TriangleAlert } from "lucide-react";
import {
	useEffectEvent,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { queryKeys } from "../api/query";
import { useDebouncedValue } from "../hooks/useDebouncedValue";
import {
	recordedDiff,
	reviewQuery,
	type ReviewFile,
} from "../state/reviewDiff";
import { searchReview, type ReviewMatch } from "../state/findInChanges";

export function useReviewFind(
	files: ReviewFile[],
	channel: string | undefined,
	hideWhitespace: boolean,
	onJump: (index: number) => void,
	onClose: () => void,
) {
	const client = useQueryClient();
	const [text, setText] = useState<string | null>(null);
	const input = useRef<HTMLInputElement>(null);
	const [cursor, setCursor] = useState(0);
	const query = useDebouncedValue(text, 120);
	const enabled = !!query && text === query;
	const result = useQuery({
		queryKey: [
			...queryKeys.diffs.all,
			"find",
			channel,
			enabled ? files.map((file) => file.key) : null,
			query,
			hideWhitespace,
		],
		enabled,
		gcTime: 0,
		queryFn: async ({ signal }) => {
			const hits: ReviewMatch[] = [];
			let skipped = 0,
				truncated = false;
			// Only read patches during a search. Limit concurrent resource
			// reads and reuse the renderer's cache for files in view.
			for (let i = 0; i < files.length; i += 4) {
				signal.throwIfAborted();
				const batch = await Promise.all(
					files.slice(i, i + 4).map(async (file) => {
						let patch = "";
						if (!file.binary) {
							try {
								const snapshot = file.recorded
									? recordedDiff(file.path, file.recorded)
									: (
											await client.fetchQuery({
												...reviewQuery(file, channel),
												staleTime: 30_000,
											})
										)[0];
								patch = snapshot?.patch ?? "";
							} catch {
								skipped++;
							}
						}
						signal.throwIfAborted();
						return searchReview(
							file.key,
							file.path,
							patch,
							query ?? "",
							hideWhitespace,
						);
					}),
				);
				for (const item of batch) {
					hits.push(...item.matches.slice(0, 20_000 - hits.length));
					if (item.truncated || hits.length >= 20_000) {
						truncated = true;
						break;
					}
				}
				if (truncated) break;
			}
			return { hits, skipped, truncated };
		},
	});
	const hits = enabled ? result.data?.hits : undefined;
	const grouped = useMemo(() => {
		const map = new Map<string, ReviewMatch[]>();
		for (const hit of hits ?? []) {
			const group = map.get(hit.key);
			if (group) group.push(hit);
			else map.set(hit.key, [hit]);
		}
		return map;
	}, [hits]);
	const total = hits?.length ?? 0;
	const index = total ? ((cursor % total) + total) % total : 0;
	const current = hits?.[index];
	const jump = useEffectEvent((hit: ReviewMatch) =>
		onJump(files.findIndex((file) => file.key === hit.key)),
	);
	useLayoutEffect(() => {
		if (current) jump(current);
	}, [current, cursor]);
	function open() {
		setText((value) => value ?? "");
		requestAnimationFrame(() => {
			input.current?.focus();
			input.current?.select();
		});
	}
	function close() {
		setText(null);
		setCursor(0);
		onClose();
	}
	const bar = text !== null && (
		<div
			role="search"
			aria-label="Find in changes"
			className="flex h-10 shrink-0 items-center gap-0.5 border-b border-border-subtle px-1.5 text-[13px]"
		>
			<input
				ref={input}
				spellCheck={false}
				autoCapitalize="off"
				autoCorrect="off"
				aria-label="Find in changes"
				placeholder="Find in changes"
				value={text}
				className="h-7 min-w-0 flex-1 rounded-md bg-bg-surface px-2 outline-info"
				onChange={(event) => {
					setText(event.target.value);
					setCursor(0);
				}}
				onKeyDown={(event) => {
					if (event.key === "Enter" && !event.nativeEvent.isComposing) {
						event.preventDefault();
						if (total) setCursor(cursor + (event.shiftKey ? -1 : 1));
					}
				}}
			/>
			<span
				role="status"
				className="shrink-0 px-1 text-[12px] text-fg-muted tabular-nums"
			>
				{text
					? hits
						? total
							? index + 1 + " / " + total + (result.data?.truncated ? "+" : "")
							: "0 / 0"
						: result.isError
							? "Failed"
							: "…"
					: ""}
			</span>
			{!!hits && !!result.data?.skipped && (
				<span title={result.data.skipped + " files could not be searched"}>
					<TriangleAlert size={14} className="text-warning" />
				</span>
			)}
			{(
				[
					[-1, "Previous change match", ChevronUp],
					[1, "Next change match", ChevronDown],
					[0, "Close find in changes", X],
				] as const
			).map(([delta, label, Icon]) => (
				<button
					key={label}
					type="button"
					className="toolbar-button size-6!"
					aria-label={label}
					title={label}
					disabled={delta !== 0 && total === 0}
					onClick={() => (delta ? setCursor(cursor + delta) : close())}
				>
					<Icon size={15} />
				</button>
			))}
		</div>
	);
	return { bar, open, close, grouped, current, cursor };
}
