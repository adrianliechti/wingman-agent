import { tokenize } from "@tanstack/highlight";
import { useQuery } from "@tanstack/react-query";
import { useVirtualizer } from "@tanstack/react-virtual";
import { ChevronsUpDown } from "lucide-react";
import { memo, useMemo, useState, type RefObject } from "react";
import { queryKeys } from "../api/query";
import { languageForPath } from "../state/fileClient";
import { reviewLines, type ReviewLine } from "../state/reviewLines";
import { unifiedDiff } from "../state/unifiedDiff";
import { workspaceClient } from "../state/workspaceClient";
import type { DiffEntry } from "../types/protocol";
import type { ReviewFile } from "./ChangeReview";

interface Position {
	scroll: RefObject<HTMLDivElement | null>;
	top: number;
}

export function ChangeDiff({
	file,
	channel,
	...position
}: Position & {
	file: ReviewFile;
	channel?: string;
}) {
	const { path, recorded } = file;
	const layer = file.git?.conflict ? undefined : file.layer;
	const content = recorded?.afterRef ?? recorded?.beforeRef;
	const diff = useQuery({
		queryKey: channel
			? ["comparison-file", channel, path]
			: queryKeys.diffs.list(layer, path),
		enabled: !recorded && !file.binary,
		gcTime: 30_000,
		queryFn: ({ signal }) => {
			const client = workspaceClient().changesets;
			return client.files(channel ?? client.layer(layer), path, true, signal);
		},
	});
	const snapshot = useMemo(() => {
		if (!recorded) return diff.data?.[0];
		const { before, after, beforeExists, afterExists, movedFrom } = recorded;
		return {
			original: before,
			modified: after,
			patch: unifiedDiff(
				beforeExists ? { path: movedFrom ?? path, content: before } : undefined,
				afterExists ? { path, content: after } : undefined,
			),
		};
	}, [recorded, diff.data, path]);

	if (content && !recorded?.before && !recorded?.after)
		return (
			<div className="px-4 py-3 text-xs text-fg-muted">
				<p>No text preview · {content.size.toLocaleString()} bytes</p>
				<p className="mt-1 font-mono text-[11px] break-all text-fg-dim">
					SHA-256 {content.sha256}
				</p>
			</div>
		);
	if (
		file.binary ||
		(snapshot?.patch.includes("\nBinary files ") &&
			snapshot.original === undefined)
	)
		return <p className="px-4 py-3 text-xs text-fg-dim">Binary file</p>;
	if (!recorded && diff.isError)
		return (
			<div
				role="alert"
				className="flex items-center gap-2 px-4 py-3 text-xs text-danger"
			>
				<span className="min-w-0 break-words">{diff.error.message}</span>
				<button
					type="button"
					className="underline"
					onClick={() => void diff.refetch()}
				>
					Retry
				</button>
			</div>
		);
	if (!snapshot)
		return (
			<div role="status" className="px-4 py-3 text-xs text-fg-dim">
				{diff.isPending ? "Loading diff…" : "No changes to display"}
			</div>
		);
	return (
		<Patch
			key={snapshot.patch.length}
			{...position}
			snapshot={snapshot}
			file={file}
		/>
	);
}

function Patch({
	snapshot,
	file,
	...position
}: Position & {
	snapshot: Pick<DiffEntry, "original" | "modified" | "patch">;
	file: ReviewFile;
}) {
	const [expanded, setExpanded] = useState<Set<number>>(new Set());
	const { patch, original } = snapshot;
	const rows = useMemo(() => {
		const lines = reviewLines(patch, original);
		if (!expanded.size || !original) return lines;
		const source = original.split("\n");
		return lines.flatMap<ReviewLine>((row) => {
			if (row.kind !== "gap" || !expanded.has(row.old)) return [row];
			return Array.from({ length: row.count }, (_, i) => ({
				kind: "context" as const,
				old: row.old + i,
				next: row.next + i,
				text: source[row.old + i - 1]?.replace(/\r$/, "") ?? "",
			}));
		});
	}, [patch, original, expanded]);
	if (!rows.length)
		return (
			<p className="px-4 py-3 text-xs text-fg-dim">
				{file.original_path
					? "Renamed without content changes"
					: file.status === "modified"
						? "No text changes"
						: "Empty file"}
			</p>
		);
	const props: LineProps = {
		rows,
		language: languageForPath(file.path),
		expand: (old) => setExpanded((current) => new Set(current).add(old)),
	};
	return (
		<div className="pb-2 font-mono text-[13px] leading-5 [tab-size:4]">
			{rows.length > 120 ? (
				<VirtualLines {...position} {...props} />
			) : (
				<Lines {...props} />
			)}
		</div>
	);
}

interface LineProps {
	rows: ReviewLine[];
	language: string;
	expand: (old: number) => void;
}

// Virtualize long patches in small blocks on the file list's scroll element.
// No inner vertical scrollbar can trap the wheel at the end of a file.
const blockSize = 32;
function VirtualLines({ top, scroll, ...props }: Position & LineProps) {
	"use no memo";
	const { rows } = props;
	// oxlint-disable-next-line react/incompatible-library -- The virtualizer owns live measurements.
	const virtual = useVirtualizer({
		count: Math.ceil(rows.length / blockSize),
		getScrollElement: () => scroll.current,
		estimateSize: (i) => Math.min(rows.length - i * blockSize, blockSize) * 20,
		scrollMargin: top,
		overscan: 1,
	});
	return (
		<div
			className="relative"
			style={{ height: virtual.getTotalSize() }}
			data-virtual-lines
		>
			{virtual.getVirtualItems().map((block) => (
				<div
					key={block.key}
					data-index={block.index}
					ref={virtual.measureElement}
					className="absolute inset-x-0 top-0"
					style={{ transform: `translateY(${block.start - top}px)` }}
				>
					<Lines
						{...props}
						rows={rows.slice(
							block.index * blockSize,
							(block.index + 1) * blockSize,
						)}
					/>
				</div>
			))}
		</div>
	);
}

function Lines({ rows, language, expand }: LineProps) {
	return rows.map((line, i) =>
		line.kind === "gap" ? (
			<button
				key={i}
				type="button"
				className="flex h-7 w-full items-center gap-2 px-3 font-sans text-xs text-fg-dim hover:bg-bg-hover hover:text-fg"
				onClick={() => expand(line.old)}
			>
				<ChevronsUpDown size={13} />
				{line.count.toLocaleString()} unmodified{" "}
				{line.count === 1 ? "line" : "lines"}
			</button>
		) : (
			<div
				key={i}
				data-diff-line={line.kind}
				className={`flex border-l-[3px] pr-2 ${line.kind === "add" ? "border-success/75 bg-success/10" : line.kind === "remove" ? "border-danger/75 bg-danger/10" : "border-transparent"}`}
			>
				<span
					aria-hidden="true"
					className="flex shrink-0 text-right text-[12px] tabular-nums text-fg-dim select-none"
				>
					<span className="min-w-[4.5ch]">{line.old}</span>
					<span className="min-w-[4.5ch]">{line.next}</span>
					<span
						className={`w-5 text-center ${line.kind === "add" ? "text-success" : "text-danger"}`}
					>
						{line.kind === "add" ? "+" : line.kind === "remove" ? "−" : ""}
					</span>
				</span>
				<span
					className={
						line.text.length > 2000
							? "min-w-0 overflow-x-auto whitespace-pre"
							: "min-w-0 flex-1 whitespace-pre-wrap wrap-anywhere"
					}
				>
					<CodeLine text={line.text} language={language} />
				</span>
			</div>
		),
	);
}

const CodeLine = memo(function CodeLine({
	text,
	language,
}: {
	text: string;
	language: string;
}) {
	if (!text || text.length > 2000) return text;
	return tokenize(text, { lang: language }).tokens.map((token, i) =>
		token.className ? (
			<span key={i} className={`th-${token.className}`}>
				{token.value}
			</span>
		) : (
			token.value
		),
	);
});
