import { defaultRangeExtractor, useVirtualizer } from "@tanstack/react-virtual";
import { FileCode2, FileText, Minus, Plus } from "lucide-react";
import { useCallback, useLayoutEffect, useMemo, useRef } from "react";
import type { DiffSummary } from "../types/protocol";
import { statusColor } from "../utils/diffStatus";
import type { ReviewActions, ReviewFile } from "./ChangeReview";

type Item =
	| { index: number; key: string }
	| { staged: boolean; count: number; key: string };

export function ChangeList({
	files,
	visible,
	active,
	onSelect,
	onStage,
	onContextMenu,
	onOpenDiff,
	disabled,
}: ReviewActions & {
	files: ReviewFile[];
	visible: boolean;
	active: number;
	onSelect: (index: number) => void;
}) {
	"use no memo";
	const scroll = useRef<HTMLDivElement>(null);
	const { items, indices, headers } = useMemo(() => {
		const items: Item[] = [],
			indices: number[] = [],
			headers: number[] = [];
		let group: Extract<Item, { count: number }> | undefined;
		for (const [index, file] of files.entries()) {
			const staged = file.layer === "staged";
			if (file.git && group?.staged !== staged) {
				group = { staged, count: 0, key: staged ? "staged" : "changes" };
				headers.push(items.length);
				items.push(group);
			}
			if (group) group.count++;
			indices.push(items.length);
			items.push({ index, key: file.key });
		}
		return { items, indices, headers };
	}, [files]);
	const getItemKey = useCallback((index: number) => items[index].key, [items]);
	// oxlint-disable-next-line react/incompatible-library -- The virtualizer owns the scroll position.
	const virtual = useVirtualizer({
		count: items.length,
		getScrollElement: () => scroll.current,
		getItemKey,
		estimateSize: () => 28,
		overscan: 6,
		scrollPaddingStart: headers.length ? 28 : 0,
		rangeExtractor: (range) => {
			const start = headers.findLast((i) => i <= range.startIndex);
			const result = defaultRangeExtractor(range);
			if (start !== undefined && start < result[0]) result.unshift(start);
			return result;
		},
	});
	const selected = indices[active];
	const followed = useRef<number>(undefined);
	useLayoutEffect(() => {
		// React replays layout effects when a hidden tab becomes visible.
		// Leave a manually scrolled selector where the reader left it.
		if (!visible) {
			followed.current = undefined;
			return;
		}
		if (selected === undefined || selected === followed.current) return;
		followed.current = selected;
		virtual.scrollToIndex(selected, { align: "auto" });
	}, [selected, visible, virtual]);
	const rows = virtual.getVirtualItems();
	const focusRow = useRef<number | null>(null);
	const focusFile = (index: number) => {
		const button = scroll.current?.querySelector<HTMLButtonElement>(
			`[data-change-index="${index}"] [data-change-content]`,
		);
		button?.focus({ preventScroll: true });
		focusRow.current = button ? null : index;
	};
	useLayoutEffect(() => {
		if (focusRow.current !== null) focusFile(focusRow.current);
	});
	const sticky = headers.findLast((i) => i <= (virtual.range?.startIndex ?? 0));
	return (
		<div
			ref={scroll}
			data-change-list
			className="min-h-0 flex-1 overflow-y-auto scroll-pt-7"
		>
			<div className="relative" style={{ height: virtual.getTotalSize() }}>
				{rows.map((row) => {
					const item = items[row.index];
					if ("count" in item) {
						const action = item.staged ? "Unstage all" : "Stage all";
						return (
							<div
								key={row.key}
								data-change-header
								className={`${row.index === sticky ? "sticky top-0 z-10" : "absolute inset-x-0"} flex h-7 items-center bg-bg-surface pr-1 pl-3 text-[11px] font-medium text-fg-dim`}
								style={row.index === sticky ? undefined : { top: row.start }}
							>
								<span>{item.staged ? "Staged Changes" : "Changes"}</span>
								<span className="ml-1.5 min-w-4 rounded-full bg-bg-active px-1 text-center text-[10px] leading-4 tabular-nums">
									{item.count}
								</span>
								<button
									type="button"
									className="toolbar-button ml-auto"
									disabled={disabled}
									title={action}
									aria-label={action}
									onClick={() => onStage?.(item.staged)}
								>
									{item.staged ? <Minus size={13} /> : <Plus size={13} />}
								</button>
							</div>
						);
					}
					const file = files[item.index];
					const staged = file.layer === "staged";
					const action = `${staged ? "Unstage" : "Stage"} ${file.path}`;
					const status = file.git?.conflict
						? "!"
						: (staged ? file.git?.index_status : file.git?.worktree_status) ||
							"M";
					return (
						<div
							key={row.key}
							data-change-row={file.path}
							data-change-index={item.index}
							data-layer={file.layer}
							className={`group absolute inset-x-1 flex h-7 items-stretch rounded-md text-[12px] text-fg-muted hover:text-fg ${item.index === active ? "bg-bg-active text-fg" : "hover:bg-bg-hover"}`}
							style={{ top: row.start }}
							onContextMenu={(e) => onContextMenu?.(e, file)}
						>
							{file.git && (
								<button
									type="button"
									disabled={disabled}
									title={action}
									aria-label={action}
									onClick={() => onStage?.(staged, file.git)}
									className="group/action ml-1 flex w-5 shrink-0 items-center justify-center text-fg-dim hover:text-fg focus-visible:text-fg"
								>
									<span
										data-change-status
										aria-hidden="true"
										className={`text-[11px] font-semibold group-hover:hidden group-focus/action:hidden ${statusColor(status, file.git.conflict)}`}
									>
										{status}
									</span>
									<span
										data-change-action
										aria-hidden="true"
										className="hidden group-hover:flex group-focus/action:flex"
									>
										{staged ? <Minus size={13} /> : <Plus size={13} />}
									</span>
								</button>
							)}
							<button
								type="button"
								title={file.path}
								aria-label={file.path}
								aria-current={item.index === active || undefined}
								data-change-content
								onKeyDown={(e) => {
									let next: number;
									switch (e.key) {
										case "Home":
											next = 0;
											break;
										case "End":
											next = files.length - 1;
											break;
										case "ArrowUp":
											next = item.index - 1;
											break;
										case "ArrowDown":
											next = item.index + 1;
											break;
										default:
											return;
									}
									e.preventDefault();
									if (!files[next]) return;
									virtual.scrollToIndex(indices[next], { align: "auto" });
									focusFile(next);
								}}
								className={`flex min-w-0 flex-1 items-center gap-1.5 pr-3 text-left ${file.git ? "pl-1" : "pl-2"}`}
								onClick={() => onSelect(item.index)}
								onDoubleClick={() => onOpenDiff?.(file)}
							>
								<FileName file={file} />
								<ChangeCounts file={file} />
							</button>
						</div>
					);
				})}
			</div>
		</div>
	);
}

export function FileName({
	file,
	header = false,
}: {
	file: ReviewFile;
	header?: boolean;
}) {
	const slash = file.path.lastIndexOf("/");
	const Icon = /\.(md|txt|rst)$/i.test(file.path) ? FileText : FileCode2;
	return (
		<>
			{(!file.git || header) && (
				<Icon size={14} className="shrink-0 text-fg-muted" aria-hidden="true" />
			)}
			{header && file.original_path ? (
				<span dir="auto" className="min-w-0 flex-1 truncate">
					{file.original_path} → {file.path}
				</span>
			) : (
				<span className="flex min-w-0 flex-1 items-baseline gap-1">
					<span
						className={`max-w-full shrink-0 truncate ${file.status === "added" ? "text-success" : file.status === "deleted" ? "text-danger" : ""}`}
					>
						{file.path.slice(slash + 1)}
					</span>
					{slash > 0 && (
						<span
							data-change-directory
							className="min-w-0 truncate text-[11px] text-fg-dim"
						>
							{file.path.slice(0, slash)}
						</span>
					)}
				</span>
			)}
		</>
	);
}

export function ChangeCounts({
	file,
}: {
	file: Pick<DiffSummary, "added" | "removed">;
}) {
	if (!file.added && !file.removed) return null;
	return (
		<span className="flex shrink-0 gap-1 text-[11.5px] tabular-nums">
			{!!file.added && <span className="text-success">+{file.added}</span>}
			{!!file.removed && <span className="text-danger">−{file.removed}</span>}
		</span>
	);
}
