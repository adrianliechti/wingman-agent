import { CodeRows } from "./CodeRows";
import { useQuery } from "@tanstack/react-query";

import { useRef, useMemo, useState, type RefObject } from "react";
import {
	recordedDiff,
	reviewQuery,
	type ReviewFile,
} from "../state/reviewDiff";

import {
	reviewLines,
	hideWhitespaceChanges,
	type ReviewLine,
} from "../state/reviewLines";
import { unifiedDiff } from "../state/unifiedDiff";
import { reviewHighlights, type ReviewMatch } from "../state/findInChanges";
import type { DiffEntry } from "../types/protocol";

interface Position {
	scroll: RefObject<HTMLDivElement | null>;
	top: number;
	sideBySide?: boolean;
	wholeFile?: boolean;
	hideWhitespace?: boolean;
	matches?: ReviewMatch[];
	current?: ReviewMatch;
	navigationKey?: number;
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
	const content = recorded?.afterRef ?? recorded?.beforeRef;
	const diff = useQuery(reviewQuery(file, channel));
	const snapshot = useMemo(
		() => (recorded ? recordedDiff(path, recorded) : diff.data?.[0]),
		[recorded, diff.data, path],
	);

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
			source={
				file.recorded
					? "turn changes"
					: channel
						? "comparison"
						: (file.layer ?? "working tree")
			}
			{...position}
			snapshot={snapshot}
			file={file}
		/>
	);
}

function Patch({
	source,
	snapshot,
	file,
	wholeFile,
	hideWhitespace,
	matches,
	current,
	...position
}: Position & {
	source: string;
	snapshot: Pick<DiffEntry, "original" | "modified" | "patch">;
	file: Pick<ReviewFile, "path" | "original_path" | "status">;
}) {
	const [expanded, setExpanded] = useState<Set<number>>(new Set());
	const { patch, original } = snapshot;
	const parsed = useMemo(() => reviewLines(patch, original), [patch, original]);
	const rows = useMemo(() => {
		const lines = hideWhitespace ? hideWhitespaceChanges(parsed) : parsed;
		if ((!wholeFile && !expanded.size) || !original) return lines;
		const source = original.split("\n");
		return lines.flatMap<ReviewLine>((row) => {
			if (row.kind !== "gap" || (!wholeFile && !expanded.has(row.old)))
				return [row];
			return Array.from({ length: row.count }, (_, i) => ({
				kind: "context" as const,
				old: row.old + i,
				next: row.next + i,
				text: source[row.old + i - 1]?.replace(/\r$/, "") ?? "",
			}));
		});
	}, [parsed, original, expanded, wholeFile, hideWhitespace]);
	const highlights = useMemo(
		() => (matches ? reviewHighlights(rows, matches, current) : undefined),
		[rows, matches, current],
	);
	if (!rows.length)
		return (
			<p className="px-4 py-3 text-xs text-fg-dim">
				{hideWhitespace && parsed.length
					? "Only whitespace changes"
					: file.original_path
						? "Renamed without content changes"
						: file.status === "modified"
							? "No text changes"
							: "Empty file"}
			</p>
		);
	return (
		<div className="overflow-x-auto">
			<CodeRows
				{...position}
				matches={highlights?.matches}
				focus={highlights?.current?.line}
				current={highlights?.current}
				path={file.path}
				rows={rows}
				source={source}
				expand={
					original
						? (old) => setExpanded((current) => new Set(current).add(old))
						: undefined
				}
			/>
		</div>
	);
}

export function SingleDiff({
	file,
	source,
}: {
	file: DiffEntry;
	source: string;
}) {
	const scroll = useRef<HTMLDivElement>(null);
	const snapshot = useMemo(
		() =>
			file.patch
				? file
				: {
						...file,
						patch: unifiedDiff(
							{ path: file.original_path ?? file.path, content: file.original },
							{ path: file.path, content: file.modified },
						),
					},
		[file],
	);
	return (
		<div className="h-full overflow-auto" ref={scroll}>
			{file.binary || file.patch.includes("\nBinary files ") ? (
				<p className="p-3 text-xs text-fg-dim">Binary file</p>
			) : (
				<Patch
					key={file.path}
					scroll={scroll}
					top={0}
					snapshot={snapshot}
					file={file}
					source={source}
				/>
			)}
		</div>
	);
}
