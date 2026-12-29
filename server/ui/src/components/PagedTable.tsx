import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { useMemo, useState } from "react";

import { fetchJSON } from "../api/http";
import { readFileRange } from "../state/fileClient";
import type { FileContent } from "../types/protocol";
import {
	blockSize,
	delimitedTable,
	jsonLines,
	maxRows,
	pageSize,
	recordLayout,
	recordTable,
	type RecordLayout,
	type TableData,
} from "../utils/dataTable";
import { PreviewStatus } from "./DocumentPreview";
import { SourceView } from "./SourceView";
import { TablePreview } from "./TablePreview";

export function ParquetPreview({ file }: { file: FileContent }) {
	return (
		<PagedTable
			path={file.path}
			revision={file.revision}
			read={(start, signal) => {
				const params = new URLSearchParams({
					path: file.path,
					start: String(start),
				});
				return fetchJSON<TableData>("/api/workspace/parquet?" + params, {
					method: file.blob ? "POST" : "GET",
					body: file.blob,
					signal,
				});
			}}
		/>
	);
}

interface TableFile {
	path: string;
	revision: string;
}

interface TableIndex extends RecordLayout {
	rowCount: number;
	offsets: number[];
}

// Only session files travel back to the host. Workspace ranges use /content,
// which also works when the project is open on a different computer.
export function IndexedTable({
	path,
	revision,
	upload,
	separator = "",
	header = false,
}: TableFile & {
	upload?: string;
	separator?: string;
	header?: boolean;
}) {
	const blob = useMemo(
		() => (upload === undefined ? undefined : new Blob([upload])),
		[upload],
	);
	const params = new URLSearchParams({
		path,
		separator,
		header: header ? "1" : "0",
	});
	const index = useQuery({
		queryKey: ["table-index", path, revision, separator, header],
		queryFn: ({ signal }) =>
			fetchJSON<TableIndex>("/api/workspace/table-index?" + params, {
				method: blob ? "POST" : "GET",
				body: blob,
				signal,
			}),
		gcTime: 0,
		staleTime: Infinity,
		retry: false,
	});
	if (!index.data) return <PreviewStatus error={index.error?.message} />;
	const layout = index.data;
	async function read(start: number, signal: AbortSignal) {
		const { offsets, columns, rowCount } = layout;
		const begin = offsets[start / blockSize];
		const end =
			offsets[Math.min(offsets.length - 1, (start + pageSize) / blockSize)];
		if (end - begin > 32 * 1024 * 1024)
			throw new Error("These rows exceed the 32 MB preview limit.");
		const text = blob
			? await blob.slice(begin, end).text()
			: await readFileRange(path, begin, end, signal);
		const page = separator
			? delimitedTable(text, separator, false)
			: recordTable(jsonLines(text).value, layout);
		if (page.rows.length !== Math.min(pageSize, rowCount - start))
			throw new Error("The table changed. Reopen it to refresh the preview.");
		return {
			...page,
			columns,
			start,
			rowCount,
			truncated: layout.truncated || page.truncated,
		};
	}
	return (
		<PagedTable
			path={path}
			revision={revision + separator + header}
			read={read}
		/>
	);
}

export function RecordTable({
	value,
	path,
	revision,
}: TableFile & { value: unknown[] }) {
	const layout = useMemo(() => recordLayout(value), [value]);
	if (value.length <= maxRows)
		return <TablePreview path={path} data={recordTable(value, layout)} />;
	return (
		<PagedTable
			path={path}
			revision={revision}
			read={async (start) => ({
				...recordTable(value.slice(start, start + pageSize), layout),
				rowCount: value.length,
				start,
			})}
		/>
	);
}

function PagedTable({
	path,
	revision,
	read,
}: TableFile & {
	read: (start: number, signal: AbortSignal) => Promise<TableData>;
}) {
	const [start, setStart] = useState(0);
	const query = useQuery({
		queryKey: ["table-rows", path, revision, start],
		queryFn: ({ signal }) => read(start, signal),
		placeholderData: keepPreviousData,
		gcTime: 0,
		staleTime: Infinity,
		retry: false,
	});
	if (!query.data) return <PreviewStatus error={query.error?.message} />;
	const data = query.data;
	const load = (first: number, end: number) => {
		// Retain the previous window while fetching a new one. Anchor near
		// the middle so scrolling by one row doesn't trigger another fetch.
		if (first < start || end > start + pageSize)
			setStart(Math.max(0, Math.floor(first / blockSize - 1) * blockSize));
	};
	return (
		<TablePreview
			data={data}
			path={path}
			load={(data.rowCount ?? 0) > data.rows.length ? load : undefined}
		/>
	);
}

// Code remains available above the ordinary file-read limit. Only one
// source window is decoded and tokenized at a time.
export function LargeSource({ file }: { file: FileContent }) {
	const [start, setStart] = useState(0);
	const chunk = 512 * 1024;
	const end = Math.min(file.size, start + chunk);
	const query = useQuery({
		queryKey: ["table-source", file.path, file.revision, start],
		queryFn: ({ signal }) => readFileRange(file.path, start, end, signal),
		initialData: start === 0 ? file.content : undefined,
		staleTime: Infinity,
		gcTime: 0,
	});
	return (
		<div className="flex h-full flex-col">
			<div className="flex items-center gap-2 border-b border-border-subtle px-3 py-1.5 text-[11px] text-fg-muted">
				<button
					disabled={start === 0}
					className="disabled:opacity-30"
					aria-label="Previous source block"
					onClick={() => setStart(start - chunk)}
				>
					<ChevronLeft size={14} />
				</button>
				Bytes {(start + 1).toLocaleString()}–{end.toLocaleString()} of{" "}
				{file.size.toLocaleString()} · Line numbers within block
				<button
					disabled={end === file.size}
					className="disabled:opacity-30"
					aria-label="Next source block"
					onClick={() => setStart(end)}
				>
					<ChevronRight size={14} />
				</button>
			</div>
			<div className="min-h-0 flex-1">
				{query.data === undefined ? (
					<PreviewStatus error={query.error?.message} />
				) : (
					<SourceView key={start} path={file.path} text={query.data} />
				)}
			</div>
		</div>
	);
}
