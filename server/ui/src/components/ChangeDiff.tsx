import { CodeRows } from "./CodeRows";
import { useQuery } from "@tanstack/react-query";

import { useRef, useMemo, useState, type RefObject } from "react";
import { queryKeys } from "../api/query";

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
	...position
}: Position & {
	source: string;
	snapshot: Pick<DiffEntry, "original" | "modified" | "patch">;
	file: Pick<ReviewFile, "path" | "original_path" | "status">;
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
	return (
		<CodeRows
			{...position}
			path={file.path}
			rows={rows}
			source={source}
			expand={
				original
					? (old) => setExpanded((current) => new Set(current).add(old))
					: undefined
			}
		/>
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
