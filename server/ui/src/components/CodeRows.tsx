import { useFileSettings } from "../hooks/useFileSettings";
import type { Occurrence } from "../utils/findInFile";
import { tokenize, type HighlightToken } from "@tanstack/highlight";
import { useVirtualizer } from "@tanstack/react-virtual";
import { ChevronUp, ChevronDown, ChevronsUpDown } from "lucide-react";
import {
	memo,
	useMemo,
	useRef,
	useState,
	useLayoutEffect,
	type RefObject,
	Fragment,
} from "react";
import { languageForPath } from "../state/fileClient";
import { pairReviewLines, type ReviewLine } from "../state/reviewLines";
import { useLineRequest } from "./LineRequest";

interface Props {
	path: string;
	scroll: RefObject<HTMLDivElement | null>;
	top?: number;
	source?: string;
	content?: string;
	lines?: string[];
	rows?: ReviewLine[];
	sideBySide?: boolean;
	expand?: (line: number) => void;
	wrap?: boolean;
	focus?: number;
	navigationKey?: number;
	matches?: Map<number, Occurrence[]>;
	current?: Occurrence;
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
	sideBySide,
	expand,
	wrap,
	focus,
	navigationKey,
	matches,
	current,
}: Props) {
	"use no memo";
	const { tabSize, showWhitespace, indentGuides, wordWrap } = useFileSettings();
	wrap ??= wordWrap;
	const language = languageForPath(path);
	const syntax = useMemo(
		() => (content ? highlightLines(content, language) : undefined),
		[content, language],
	);
	const lineCount = rows?.length ?? lines?.length ?? 0;
	const pairs = useMemo(
		() => (rows && sideBySide ? pairReviewLines(rows) : undefined),
		[rows, sideBySide],
	);
	const count = pairs?.length ?? lineCount;
	const splitWidth = useMemo(() => {
		if (!rows || !pairs || wrap) return;
		let longest = 0;
		for (const row of rows) {
			if (row.kind !== "gap")
				longest = Math.max(
					longest,
					row.text.length +
						(row.text.match(/\t/g)?.length ?? 0) * (tabSize - 1),
				);
		}
		return (longest + 12) * 2 + "ch";
	}, [rows, pairs, wrap, tabSize]);
	const getRow = (i: number): ReviewLine =>
		rows?.[i] ?? { kind: "context", next: i + 1, text: lines?.[i] ?? "" };
	const review = useLineRequest(path, source, getRow, lineCount, rows);
	const virtualized = count > 120;
	// The scroll ref belongs to a parent and may still be null during
	// our first layout pass. Attach once the rows are mounted.
	const [root, setRoot] = useState<HTMLDivElement | null>(null);
	// Diffs share their scroll container with the other files in a comparison.
	// Grouping rows avoids a per-line observer on large multi-file changes.
	const blockSize = rows ? 32 : 1;
	// oxlint-disable-next-line react/incompatible-library -- The virtualizer owns live measurements.
	const virtual = useVirtualizer({
		enabled: virtualized && !!root,
		count: Math.ceil(count / blockSize),
		getScrollElement: () => scroll.current,
		estimateSize: (i) => Math.min(blockSize, count - i * blockSize) * 20,
		scrollMargin: top,
		overscan: rows ? 1 : 12,
	});
	const width = Math.max(3, String(count).length);
	useLayoutEffect(() => {
		if (!focus || !root) return;
		const index = Math.min(lineCount, Math.max(1, focus)) - 1;
		if (virtualized) {
			const visual =
				pairs?.findIndex((pair) =>
					"full" in pair
						? pair.full === index
						: pair.left === index || pair.right === index,
				) ?? index;
			if (visual >= 0)
				virtual.scrollToIndex(Math.floor(visual / blockSize), {
					align: "center",
				});
		} else
			root
				.querySelector('[data-code-row="' + index + '"]')
				?.scrollIntoView({ block: "center" });
	}, [
		focus,
		navigationKey,
		root,
		lineCount,
		pairs,
		blockSize,
		virtualized,
		virtual,
	]);
	// The virtual row may mount after scrollToIndex. Reveal the specific
	// match once, including offscreen columns on unwrapped lines.
	const revealed = useRef<Occurrence>(undefined);
	useLayoutEffect(() => {
		if (!current) {
			revealed.current = undefined;
			return;
		}
		if (revealed.current === current) return;
		const mark = root?.querySelector("mark[data-current]");
		if (mark) {
			revealed.current = current;
			mark.scrollIntoView({
				block: rows ? "center" : "nearest",
				inline: "center",
			});
		}
	});
	function renderRow(index: number) {
		const pair = pairs?.[index];
		if (!pair) return renderCell(index);
		if ("full" in pair) return renderCell(pair.full);
		const { left, right } = pair;
		return (
			<Fragment key={"pair-" + index}>
				<div className="grid grid-cols-2 bg-bg-surface" data-split-row>
					{left === undefined ? <span /> : renderCell(left, "left")}
					{right === undefined ? <span /> : renderCell(right, "right")}
				</div>
				{left !== undefined && review.form(left)}
				{right !== undefined && right !== left && review.form(right)}
			</Fragment>
		);
	}
	function renderCell(i: number, side?: "left" | "right") {
		const row = getRow(i);
		if (row.kind === "gap") {
			const Icon =
				row.old === 1
					? ChevronUp
					: i === lineCount - 1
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
		const number = side === "left" ? row.old : (row.next ?? row.old);
		const marked = focus === i + 1;
		let indent = 0;
		if (indentGuides)
			for (const char of row.text) {
				if (char === " ") indent++;
				else if (char === "\t") indent += tabSize - (indent % tabSize);
				else break;
			}
		return (
			<Fragment key={side ?? i}>
				<div
					data-code-row={i}
					data-diff-side={side}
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
						{rows && !side && (
							<span style={{ minWidth: "var(--diff-number-width,4ch)" }}>
								{row.old}
							</span>
						)}
						<span
							style={{
								minWidth: rows ? "var(--diff-number-width,4ch)" : width + "ch",
							}}
						>
							{side === "left" ? row.old : row.next}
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
						{indent >= tabSize && (
							<span
								aria-hidden="true"
								className="pointer-events-none absolute inset-y-0 left-0 max-w-full select-none"
								style={{
									width: Math.floor(indent / tabSize) * tabSize + "ch",
									backgroundImage:
										"linear-gradient(to right, var(--color-border-strong) 1px,transparent 1px)",
									backgroundSize: tabSize + "ch 100%",
								}}
							/>
						)}
						<CodeLine
							text={row.text}
							language={language}
							tokens={syntax?.[i]}
							hits={matches?.get(i + 1)}
							current={marked ? current : undefined}
							showWhitespace={showWhitespace}
						/>
					</span>
				</div>
				{!side && review.form(i)}
			</Fragment>
		);
	}
	return (
		<div
			ref={virtualized || focus ? setRoot : undefined}
			data-code-rows={path}
			data-split-diff={pairs ? "" : undefined}
			className="relative font-mono text-[13px] leading-5 select-text"
			data-virtual-lines={virtualized || undefined}
			style={{
				tabSize,
				minWidth: splitWidth,
				height: virtualized ? virtual.getTotalSize() : undefined,
			}}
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

// Keep the original text nodes intact for selection, copying and comments.
// Space dots and tab arrows are paint only.
function whitespace(value: string, visible: boolean) {
	if (!visible || !/[ \t]/.test(value)) return value;
	return value.split(/( +|\t)/).map((part, i) =>
		i % 2 ? (
			<span key={i} className={part === "\t" ? "code-tab" : "code-spaces"}>
				{part}
			</span>
		) : (
			part
		),
	);
}

const CodeLine = memo(function CodeLine({
	text,
	language,
	tokens,
	hits,
	current,
	showWhitespace,
}: {
	text: string;
	language: string;
	tokens?: HighlightToken[];
	hits?: Occurrence[];
	current?: Occurrence;
	showWhitespace: boolean;
}) {
	const syntax =
		text && text.length <= 4000
			? (tokens ?? tokenize(text, { lang: language }).tokens)
			: undefined;
	if (!hits) {
		if (!syntax) return text;
		return syntax.map((token, i) => {
			const value = whitespace(token.value, showWhitespace);
			return token.className ? (
				<span key={i} className={"th-" + token.className}>
					{value}
				</span>
			) : (
				value
			);
		});
	}
	// A single match can span several syntax tokens. Walk both sets of
	// boundaries once and keep highlighting outside the mark.
	const parts: React.ReactNode[] = [];
	let from = 0;
	let tokenStart = 0;
	let index = 0;
	function until(end: number) {
		if (!syntax) {
			parts.push(whitespace(text.slice(from, end), showWhitespace));
			return;
		}
		while (from < end && index < syntax.length) {
			const token = syntax[index];
			const tokenEnd = tokenStart + token.value.length;
			if (tokenEnd <= from) {
				tokenStart = tokenEnd;
				index++;
				continue;
			}
			const next = Math.min(tokenEnd, end);
			const value = whitespace(text.slice(from, next), showWhitespace);
			parts.push(
				token.className ? (
					<span key={"t" + from} className={"th-" + token.className}>
						{value}
					</span>
				) : (
					value
				),
			);
			from = next;
		}
	}
	for (const hit of hits) {
		until(hit.start);
		parts.push(
			<mark
				key={hit.start}
				data-current={hit === current || undefined}
				className="rounded-sm bg-warning/30 text-fg data-current:bg-orange data-current:text-black empty:border-l-2 empty:border-warning"
			>
				{whitespace(text.slice(hit.start, hit.end), showWhitespace)}
			</mark>,
		);
		from = hit.end;
	}
	until(text.length);
	return parts;
});
