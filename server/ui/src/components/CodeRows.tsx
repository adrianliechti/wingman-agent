import { tokenize, type HighlightToken } from "@tanstack/highlight";
import { useVirtualizer } from "@tanstack/react-virtual";
import { ChevronUp, ChevronDown, ChevronsUpDown } from "lucide-react";
import {
	memo,
	useMemo,
	useLayoutEffect,
	type RefObject,
	Fragment,
} from "react";
import { languageForPath } from "../state/fileClient";
import type { ReviewLine } from "../state/reviewLines";
import { useLineRequest } from "./LineRequest";

interface Props {
	path: string;
	scroll: RefObject<HTMLDivElement | null>;
	top?: number;
	source?: string;
	content?: string;
	lines?: string[];
	rows?: ReviewLine[];
	expand?: (line: number) => void;
	wrap?: boolean;
	focus?: number;
	navigationKey?: number;
	search?: string;
}

// Tokenize modest files together so multiline tokens keep their colors.
// Large documents and patches only tokenize lines in the rendered window.
function highlightLines(content: string, lang: string) {
	if (content.length > 160_000) return;
	const lines: HighlightToken[][] = [[]];
	for (const token of tokenize(content, { lang }).tokens) {
		const values = token.value.split("\n");
		for (let i = 0; i < values.length; i++) {
			if (i) lines.push([]);
			if (values[i])
				lines[lines.length - 1].push({
					value: values[i],
					className: token.className,
				});
		}
	}
	return lines;
}

export function CodeRows({
	path,
	scroll,
	top = 0,
	source,
	content,
	lines,
	rows,
	expand,
	wrap = true,
	focus,
	navigationKey,
	search,
}: Props) {
	"use no memo";
	const language = languageForPath(path);
	const syntax = useMemo(
		() => (content ? highlightLines(content, language) : undefined),
		[content, language],
	);
	const count = rows?.length ?? lines?.length ?? 0;
	const getRow = (i: number): ReviewLine =>
		rows?.[i] ?? { kind: "context", next: i + 1, text: lines?.[i] ?? "" };
	const review = useLineRequest(path, source, getRow, count, rows);
	const virtualized = count > 120;
	// Diffs share their scroll container with the other files in a comparison.
	// Grouping rows avoids a per-line observer on large multi-file changes.
	const blockSize = rows ? 32 : 1;
	// oxlint-disable-next-line react/incompatible-library -- The virtualizer owns live measurements.
	const virtual = useVirtualizer({
		enabled: virtualized,
		count: Math.ceil(count / blockSize),
		getScrollElement: () => scroll.current,
		estimateSize: (i) => Math.min(blockSize, count - i * blockSize) * 20,
		scrollMargin: top,
		overscan: rows ? 1 : 12,
	});
	const width = Math.max(3, String(count).length);
	useLayoutEffect(() => {
		if (!focus || !scroll.current || rows) return;
		const index = Math.min(count, Math.max(1, focus)) - 1;
		if (virtualized) virtual.scrollToIndex(index, { align: "center" });
		else
			scroll.current
				.querySelector('[data-code-row="' + index + '"]')
				?.scrollIntoView({ block: "center" });
	}, [focus, navigationKey, scroll, count, rows, virtualized, virtual]);
	function renderRow(i: number) {
		const row = getRow(i);
		if (row.kind === "gap") {
			const Icon =
				row.old === 1
					? ChevronUp
					: i === count - 1
						? ChevronDown
						: ChevronsUpDown;
			return (
				<Fragment key={i}>
					<button
						type="button"
						className="flex h-9 w-full items-center gap-2 px-3.5 font-sans text-[13px] text-fg-dim enabled:hover:text-fg"
						disabled={!expand}
						onClick={() => expand?.(row.old)}
					>
						<Icon size={14} className="shrink-0" />
						{row.count.toLocaleString()} unmodified{" "}
						{row.count === 1 ? "line" : "lines"}
					</button>
					{review.form(i)}
				</Fragment>
			);
		}
		const number = row.next ?? row.old;
		const marked = focus === i + 1;
		return (
			<Fragment key={i}>
				<div
					data-code-row={i}
					data-diff-line={rows ? row.kind : undefined}
					data-line={number}
					onContextMenu={(event) => review.contextMenu(event, i)}
					className={`group/line flex min-h-5 pr-3 ${rows ? "diff-line diff-" + row.kind : marked ? "border-l-[3px] border-info bg-info/10" : "border-l-[3px] border-transparent hover:bg-bg-hover/50"}`}
				>
					{number !== undefined ? (
						review.gutter(i, number)
					) : (
						<span className="w-5" />
					)}
					<span
						aria-hidden="true"
						className="flex shrink-0 pr-4 text-right tabular-nums text-fg-dim select-none"
					>
						{rows && <span className="min-w-[4ch]">{row.old}</span>}
						<span style={{ minWidth: rows ? "4ch" : width + "ch" }}>
							{row.next}
						</span>
					</span>
					<span
						data-line-text
						className={
							wrap && row.text.length <= 4000
								? "min-w-0 flex-1 whitespace-pre-wrap wrap-anywhere"
								: wrap
									? "min-w-0 overflow-x-auto whitespace-pre"
									: "whitespace-pre"
						}
					>
						<CodeLine
							text={row.text}
							language={language}
							tokens={syntax?.[i]}
							search={search}
						/>
					</span>
				</div>
				{review.form(i)}
			</Fragment>
		);
	}
	return (
		<div
			data-code-rows={path}
			className="relative font-mono text-[13px] leading-5 select-text [tab-size:4]"
			data-virtual-lines={virtualized || undefined}
			style={virtualized ? { height: virtual.getTotalSize() } : undefined}
		>
			{virtualized
				? virtual.getVirtualItems().map((block) => (
						<div
							key={block.key}
							data-index={block.index}
							ref={virtual.measureElement}
							className="absolute inset-x-0 top-0"
							style={{ transform: "translateY(" + (block.start - top) + "px)" }}
						>
							{Array.from(
								{
									length: Math.min(blockSize, count - block.index * blockSize),
								},
								(_, i) => renderRow(block.index * blockSize + i),
							)}
						</div>
					))
				: Array.from({ length: count }, (_, i) => renderRow(i))}
			{review.menu}
		</div>
	);
}

const CodeLine = memo(function CodeLine({
	text,
	language,
	tokens,
	search,
}: {
	text: string;
	language: string;
	tokens?: HighlightToken[];
	search?: string;
}) {
	if (search && text.toLowerCase().includes(search.toLowerCase())) {
		const pieces = text.split(
			new RegExp(
				"(" + search.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + ")",
				"ig",
			),
		);
		return pieces.map((part, i) =>
			i % 2 ? (
				<mark className="rounded-sm bg-warning/40 text-fg" key={i}>
					{part}
				</mark>
			) : (
				part
			),
		);
	}
	if (!text || text.length > 4000) return text;
	return (tokens ?? tokenize(text, { lang: language }).tokens).map((token, i) =>
		token.className ? (
			<span key={i} className={"th-" + token.className}>
				{token.value}
			</span>
		) : (
			token.value
		),
	);
});
