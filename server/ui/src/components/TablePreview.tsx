import {
	createColumnHelper,
	createSortedRowModel,
	rowSortingFeature,
	sortFn_alphanumeric,
	tableFeatures,
	useTable,
} from "@tanstack/react-table";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
	ArrowDown,
	ArrowUp,
	ChevronsUpDown,
	ChevronLeft,
	ChevronRight,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";

import type { TableData } from "../utils/dataTable";

const features = tableFeatures({
	rowSortingFeature,
	sortedRowModel: createSortedRowModel(),
	sortFns: { alphanumeric: sortFn_alphanumeric },
});
const helper = createColumnHelper<typeof features, TableData["rows"][number]>();

// Keep scroll heights below the browser's pixel ceiling, even for billions
// of rows. A view backed by a file asks for just the visible range.
const windowRows = 500_000;
const rowHeight = 28;

export function TablePreview({
	data,
	path,
	load,
}: {
	data: TableData;
	path: string;
	load?: (start: number, end: number) => void;
}) {
	"use no memo";
	const scroll = useRef<HTMLDivElement>(null);
	const count = data.rowCount ?? data.rows.length;
	const [windowStart, setWindowStart] = useState(0);
	const start = windowStart < count ? windowStart : 0;
	const length =
		data.warning && data.rows.length === 0
			? 0
			: Math.min(count - start, windowRows);
	const columns = helper.columns(
		data.columns.map((header, index) =>
			helper.accessor((row) => row[index] ?? "", {
				id: String(index),
				header,
				sortFn: "alphanumeric",
			}),
		),
	);
	const table = useTable({ features, data: data.rows, columns });
	// oxlint-disable-next-line react/incompatible-library -- Read the live scroll window.
	const virtual = useVirtualizer({
		count: length,
		getScrollElement: () => scroll.current,
		estimateSize: () => rowHeight,
		overscan: 10,
	});
	const items = virtual.getVirtualItems();
	const first = items[0]?.index ?? 0;
	const end = (items.at(-1)?.index ?? -1) + 1;
	useEffect(() => {
		if (end > first) load?.(start + first, start + end);
	}, [load, start, first, end]);
	const move = (offset: number) => {
		setWindowStart(offset);
		scroll.current?.scrollTo(0, 0);
	};
	if (data.columns.length === 0) {
		return (
			<div className="flex h-full items-center justify-center text-[12px] text-fg-dim">
				{data.warning || "Empty table"}
			</div>
		);
	}

	const widths = data.columns.map((name, i) =>
		Math.min(
			320,
			Math.max(
				116,
				40 +
					7 *
						Math.max(
							name.length,
							data.types?.[i]?.length ?? 0,
							...(load
								? [
										data.types?.[i]?.startsWith("TIME") ||
										data.types?.[i] === "INT96"
											? 24
											: 14,
									]
								: data.rows.slice(0, 16).map((row) => row[i]?.length ?? 0)),
						),
			),
		),
	);
	const rows = table.getRowModel().rows;
	const spacer = (n: number) =>
		n > 0 && (
			<tr aria-hidden="true">
				<td colSpan={columns.length} style={{ height: n * rowHeight }} />
			</tr>
		);
	return (
		<div className="flex h-full min-h-0 flex-col">
			<div
				ref={scroll}
				data-table-preview
				aria-label={`Preview of ${path}`}
				className="min-h-0 flex-1 overflow-auto select-text"
				tabIndex={0}
			>
				<table
					aria-label={path}
					aria-rowcount={count + 1}
					className="min-w-full table-fixed border-separate border-spacing-0 font-mono text-[12px]"
					style={{ width: widths.reduce((a, b) => a + b, 0) }}
				>
					<colgroup>
						{widths.map((width, i) => (
							<col key={i} style={{ width }} />
						))}
					</colgroup>
					<thead className="sticky top-0 z-10 bg-bg-surface text-fg">
						{table.getHeaderGroups().map((group) => (
							<tr key={group.id} aria-rowindex={1}>
								{group.headers.map((header, i) => {
									const sort = header.column.getIsSorted();
									const label = (
										<span className="block truncate" title={data.columns[i]}>
											{data.columns[i]}
										</span>
									);
									return (
										<th
											key={header.id}
											scope="col"
											className="border-r border-b border-border px-3 py-2 text-left font-semibold"
											aria-sort={
												load
													? undefined
													: sort === "asc"
														? "ascending"
														: sort === "desc"
															? "descending"
															: "none"
											}
										>
											{load ? (
												label
											) : (
												<button
													type="button"
													onClick={header.column.getToggleSortingHandler()}
													className="flex w-full items-center gap-1.5 rounded text-left hover:text-accent"
												>
													{label}
													{sort === "asc" ? (
														<ArrowUp size={11} aria-hidden />
													) : sort === "desc" ? (
														<ArrowDown size={11} aria-hidden />
													) : (
														<ChevronsUpDown
															size={11}
															aria-hidden
															className="shrink-0 text-fg-dim"
														/>
													)}
												</button>
											)}
											{data.types?.[i] && (
												<span className="block truncate text-[10px] font-normal text-fg-dim">
													{data.types[i]}
												</span>
											)}
										</th>
									);
								})}
							</tr>
						))}
					</thead>
					<tbody className="text-fg-muted">
						{spacer(first)}
						{items.map(({ index }) => {
							const absolute = start + index;
							const row = rows[absolute - (data.start ?? 0)]?.original;
							return (
								<tr
									key={absolute}
									aria-rowindex={absolute + 2}
									className={absolute % 2 ? "" : "bg-bg-surface/30"}
									style={{ height: rowHeight }}
								>
									{row ? (
										data.columns.map((_, i) => (
											<td
												key={i}
												title={row[i] ?? undefined}
												className="truncate border-r border-b border-border-subtle px-3"
											>
												{row[i] === null ? (
													<span className="text-fg-dim italic">null</span>
												) : (
													row[i]
												)}
											</td>
										))
									) : (
										<td colSpan={columns.length} className="px-3 text-fg-dim">
											…
										</td>
									)}
								</tr>
							);
						})}
						{spacer(length - end)}
					</tbody>
				</table>
			</div>
			<div className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-t border-border-subtle bg-bg-surface px-3 py-1.5 text-[11px] text-fg-dim tabular-nums">
				{length > 0 && count > windowRows && (
					<>
						<button
							type="button"
							aria-label="Previous rows"
							className="disabled:opacity-30"
							disabled={!start}
							onClick={() => move(start - windowRows)}
						>
							<ChevronLeft size={14} />
						</button>
						{(start + 1).toLocaleString()}–{(start + length).toLocaleString()}
						<button
							type="button"
							aria-label="Next rows"
							className="disabled:opacity-30"
							disabled={start + length === count}
							onClick={() => move(start + windowRows)}
						>
							<ChevronRight size={14} />
						</button>
						of
					</>
				)}
				<span>
					{count.toLocaleString()} {count === 1 ? "row" : "rows"} ·{" "}
					{data.columns.length}{" "}
					{data.columns.length === 1 ? "column" : "columns"}
				</span>
				{data.warning || data.truncated ? (
					<span role="status" className="text-warning">
						{data.warning ?? "Preview truncated"}
					</span>
				) : load ? (
					<span>File order</span>
				) : null}
			</div>
		</div>
	);
}
