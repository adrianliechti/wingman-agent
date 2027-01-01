import { defaultRangeExtractor, useVirtualizer } from "@tanstack/react-virtual";
import { Minus, Plus } from "lucide-react";
import {
	useCallback,
	useEffectEvent,
	useLayoutEffect,
	useMemo,
	useRef,
} from "react";
import type { DiffSummary } from "../types/protocol";
import { statusColor } from "../utils/diffStatus";
import type { ReviewActions, ReviewFile } from "./ChangeReview";
import { FileIcon } from "./ui/FileIcon";

type Item =
	| { index: number; key: string }
	| { staged: boolean; count: number; key: string };

export function ChangeList({
	files,
	visible,
	overlay,
	active,
	onSelect,
	onStage,
	onContextMenu,
	onOpenDiff,
	disabled,
}: ReviewActions & {
	files: ReviewFile[];
	visible: boolean;
	overlay: boolean;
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
		paddingStart: headers.length ? 0 : 6,
		paddingEnd: 6,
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
	// A shortcut or a WebKit button click can leave focus in the composer.
	// Keep Escape inside the overlay even while the active row is mounting.
	const focusSelection = useEffectEvent(() => {
		scroll.current?.focus({ preventScroll: true });
		if (files[active]) focusFile(active);
	});
	useLayoutEffect(() => {
		if (overlay) focusSelection();
		else focusRow.current = null;
	}, [overlay]);
	useLayoutEffect(() => {
		if (focusRow.current !== null) focusFile(focusRow.current);
	});
	const sticky = headers.findLast((i) => i <= (virtual.range?.startIndex ?? 0));
	return (
		<div
			ref={scroll}
			data-change-list
			tabIndex={overlay ? -1 : undefined}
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
								className={`${row.index === sticky ? "sticky top-0 z-10" : "absolute inset-x-0"} flex h-7 items-center bg-bg pr-2 pl-3.5 text-[12px] text-fg-dim`}
								style={row.index === sticky ? undefined : { top: row.start }}
							>
								<span>{item.staged ? "Staged Changes" : "Changes"}</span>
								<span className="ml-1.5 tabular-nums">{item.count}</span>
								<button
									type="button"
									className="ml-auto flex size-6 items-center justify-center rounded-md text-fg-muted enabled:hover:bg-bg-hover enabled:hover:text-fg disabled:opacity-35"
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
					const code =
						(staged ? file.git?.index_status : file.git?.worktree_status) ||
						"M";
					// A changed file is the usual case, and an untracked one is new.
					const status = file.git?.conflict
						? "!"
						: code === "M"
							? ""
							: code === "?"
								? "A"
								: code;
					return (
						<div
							key={row.key}
							data-change-row={file.path}
							data-change-index={item.index}
							data-layer={file.layer}
							className={`group absolute inset-x-1.5 flex h-7 items-center gap-1 rounded-lg px-2 text-[13px] text-fg ${item.index === active ? "bg-bg-hover" : "hover:bg-bg-surface"}`}
							style={{ top: row.start }}
							onContextMenu={(e) => onContextMenu?.(e, file)}
						>
							<button
								type="button"
								title={file.path}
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
								className="row-button flex min-w-0 flex-1 items-center gap-2 self-stretch text-left"
								onClick={() => onSelect(item.index)}
								onDoubleClick={() => onOpenDiff?.(file)}
							>
								<FileName file={file} />
							</button>
							{file.git && (
								<button
									type="button"
									disabled={disabled}
									title={action}
									aria-label={action}
									onClick={() => onStage?.(staged, file.git)}
									className="group/action relative z-10 flex w-5 shrink-0 items-center justify-center self-stretch text-fg-muted hover:text-fg"
								>
									<span
										data-change-status
										aria-hidden="true"
										className={`group-hover:hidden group-focus/action:hidden pointer-coarse:hidden ${statusColor(status, file.git.conflict)}`}
									>
										{status}
									</span>
									<span
										data-change-action
										aria-hidden="true"
										className="hidden group-hover:flex group-focus/action:flex pointer-coarse:flex"
									>
										{staged ? <Minus size={14} /> : <Plus size={14} />}
									</span>
								</button>
							)}
							<ChangeCounts file={file} />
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
	return (
		<>
			<FileIcon path={file.path} />
			{header && file.original_path ? (
				<span dir="auto" className="min-w-0 truncate">
					{file.original_path} → {file.path}
				</span>
			) : (
				<span
					className={`flex min-w-0 items-baseline gap-1.5 ${header ? "" : "flex-1"}`}
				>
					<span
						className={`max-w-full shrink-0 truncate ${file.status === "added" ? "text-success" : file.status === "deleted" ? "text-danger" : ""}`}
					>
						{file.path.slice(slash + 1)}
					</span>
					{slash > 0 && (
						<span
							data-change-directory
							className="min-w-0 truncate text-[12px] text-fg-dim"
						>
							{" "}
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
		<span className="flex shrink-0 gap-0.5 text-[12.5px] tabular-nums">
			{!!file.added && <span className="text-success">+{file.added}</span>}
			{!!file.removed && <span className="text-danger">−{file.removed}</span>}
		</span>
	);
}
