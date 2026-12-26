import { defaultRangeExtractor, useVirtualizer } from "@tanstack/react-virtual";
import type { Range } from "@tanstack/react-virtual";
import { ChevronDown, ChevronRight, X } from "lucide-react";
import {
	useCallback,
	useImperativeHandle,
	useMemo,
	useRef,
	useState,
	type Ref,
} from "react";
import type { WorkspaceSearchFile, WorkspaceSearchMatch } from "../api/search";
import type { TabDisposition } from "../types/tabs";
import { SearchSnippet } from "./SearchSnippet";
import { FileIcon } from "./ui/FileIcon";
import { workspaceSearchMatchID } from "../utils/workspaceSearch";

export interface SearchPanelHandle {
	move: (step: 1 | -1) => void;
	open: () => void;
}

interface Props {
	ref: Ref<SearchPanelHandle>;
	files: WorkspaceSearchFile[];
	onOpenFile: (
		path: string,
		match: WorkspaceSearchMatch,
		disposition?: TabDisposition,
	) => void;
	onDismiss: (id: string) => void;
}

type SearchVirtualItem =
	| {
			kind: "file";
			key: string;
			file: WorkspaceSearchFile;
	  }
	| {
			kind: "match";
			key: string;
			file: WorkspaceSearchFile;
			match: WorkspaceSearchMatch;
	  };

export function SearchPanel({ ref, files, onOpenFile, onDismiss }: Props) {
	"use no memo"; // TanStack Virtual's imperative instance must not be compiler-memoized.
	const [collapsed, setCollapsed] = useState(new Set<string>());
	const [active, setActive] = useState<string>();
	function onToggleFile(path: string) {
		setCollapsed((old) => {
			const next = new Set(old);
			if (!next.delete(path)) next.add(path);
			return next;
		});
	}
	const scrollRef = useRef<HTMLDivElement>(null);
	const items = useMemo<SearchVirtualItem[]>(() => {
		const result: SearchVirtualItem[] = [];
		for (const file of files) {
			result.push({ kind: "file", key: `file:${file.path}`, file });
			if (collapsed.has(file.path)) continue;
			for (const match of file.matches) {
				result.push({
					kind: "match",
					key: `match:${workspaceSearchMatchID(file.path, match)}`,
					file,
					match,
				});
			}
		}
		return result;
	}, [collapsed, files]);
	const stickyIndexes = useMemo(
		() => items.flatMap((item, index) => (item.kind === "file" ? [index] : [])),
		[items],
	);
	const activeStickyIndexRef = useRef(0);
	const rangeExtractor = useCallback(
		(range: Range) => {
			for (let index = stickyIndexes.length - 1; index >= 0; index--) {
				if (range.startIndex >= stickyIndexes[index]) {
					activeStickyIndexRef.current = stickyIndexes[index];
					break;
				}
			}
			return Array.from(
				new Set([
					activeStickyIndexRef.current,
					...defaultRangeExtractor(range),
				]),
			).sort((a, b) => a - b);
		},
		[stickyIndexes],
	);
	// oxlint-disable-next-line react/incompatible-library -- Compiler memoization is explicitly disabled for this component.
	const virtualizer = useVirtualizer({
		count: items.length,
		getScrollElement: () => scrollRef.current,
		getItemKey: (index) => items[index].key,
		estimateSize: () => 28,
		overscan: 12,
		rangeExtractor,
	});

	function open(
		item: SearchVirtualItem | undefined,
		disposition: TabDisposition = "preview",
	) {
		if (!item) return;
		const match = item.kind === "match" ? item.match : item.file.matches[0];
		if (!match) return;
		setActive(`match:${workspaceSearchMatchID(item.file.path, match)}`);
		onOpenFile(item.file.path, match, disposition);
	}
	useImperativeHandle(ref, () => ({
		open: () =>
			open(
				items.find((item) => item.key === active) ??
					items.find((item) => item.kind === "match"),
			),
		move(step) {
			let index = items.findIndex((item) => item.key === active);
			if (index === -1 && step < 0) index = items.length;
			for (index += step; index >= 0 && index < items.length; index += step) {
				const item = items[index];
				if (item.kind !== "match") continue;
				setActive(item.key);
				virtualizer.scrollToIndex(index, { align: "center" });
				break;
			}
		},
	}));

	return (
		<div
			ref={scrollRef}
			className="min-h-0 flex-1 overflow-y-auto"
			role="group"
			aria-label="Matching lines"
			data-virtual-search-results
		>
			<div
				className="relative w-full"
				style={{ height: virtualizer.getTotalSize() }}
			>
				{virtualizer.getVirtualItems().map((virtualRow) => {
					const item = items[virtualRow.index];
					const file = item.file;
					if (item.kind === "file") {
						const isCollapsed = collapsed.has(file.path);
						const activeSticky =
							virtualRow.index === activeStickyIndexRef.current;
						const pinned =
							activeSticky &&
							(virtualizer.scrollOffset ?? 0) > virtualRow.start;
						const parts = file.path.split("/");
						const name = parts.pop() || file.path;
						const directory = parts.join("/");
						return (
							<div
								key={virtualRow.key}
								data-index={virtualRow.index}
								ref={virtualizer.measureElement}
								className={`group flex h-7 w-full items-center bg-bg px-1.5 text-[13px] hover:bg-bg-hover ${
									activeSticky
										? `sticky top-0 z-20 ${pinned ? "shadow-[0_1px_0_var(--color-border),0_3px_8px_rgba(0,0,0,0.15)]" : ""}`
										: "absolute left-0 top-0"
								}`}
								style={
									activeSticky
										? undefined
										: { transform: `translateY(${virtualRow.start}px)` }
								}
							>
								<button
									type="button"
									aria-expanded={!isCollapsed}
									aria-label={`${isCollapsed ? "Expand" : "Collapse"} matches in ${file.path}`}
									onClick={() => onToggleFile(file.path)}
									className="flex h-full w-6 shrink-0 items-center justify-center rounded hover:bg-bg-active"
								>
									{isCollapsed ? (
										<ChevronRight size={14} className="shrink-0 text-fg-dim" />
									) : (
										<ChevronDown size={14} className="shrink-0 text-fg-dim" />
									)}
								</button>
								<button
									type="button"
									onClick={() => open(item)}
									onDoubleClick={() => open(item, "keep")}
									className="flex h-full min-w-0 flex-1 items-center gap-1.5 rounded px-1 text-left text-fg-muted hover:text-fg"
									title={file.path}
								>
									<FileIcon path={file.path} />
									<span className="truncate">{name}</span>
									{directory && (
										<span className="truncate text-[12px] text-fg-dim">
											{directory}
										</span>
									)}
								</button>
								<button
									type="button"
									onClick={() => onDismiss(file.path)}
									title={`Remove ${file.path} from results`}
									aria-label={`Remove ${file.path} from results`}
									className="flex h-7 w-6 shrink-0 items-center justify-center rounded text-fg-dim opacity-0 hover:bg-bg-active hover:text-fg group-hover:opacity-100 focus-visible:opacity-100"
								>
									<X size={11} />
								</button>
							</div>
						);
					}

					const match = item.match;
					return (
						<div
							key={virtualRow.key}
							data-index={virtualRow.index}
							ref={virtualizer.measureElement}
							className={`group absolute left-0 top-0 flex w-full items-start px-1.5 hover:bg-bg-hover h-7`}
							style={{ transform: `translateY(${virtualRow.start}px)` }}
						>
							<button
								type="button"
								onClick={() => open(item)}
								onDoubleClick={() => open(item, "keep")}
								className="h-full min-w-0 flex-1 rounded-md aria-[current]:bg-bg-hover py-1 pr-1 text-left font-mono text-[12px] leading-4 text-fg-muted"
								aria-current={active === item.key || undefined}
								title={`${file.path}:${match.line}:${match.column}`}
							>
								<div className="flex min-w-0">
									<span className="mr-2 w-7 shrink-0 text-right tabular-nums text-fg-dim">
										{match.line}
									</span>
									<SearchSnippet match={match} />
								</div>
							</button>
							<div className="flex h-7 shrink-0 items-center">
								<button
									type="button"
									onClick={() =>
										onDismiss(workspaceSearchMatchID(file.path, match))
									}
									title={`Remove match on line ${match.line} from results`}
									aria-label={`Remove match on line ${match.line} from results`}
									className="flex h-7 w-6 shrink-0 items-center justify-center rounded text-fg-dim opacity-0 hover:bg-bg-active hover:text-fg group-hover:opacity-100 focus-visible:opacity-100"
								>
									<X size={11} />
								</button>
							</div>
						</div>
					);
				})}
			</div>
		</div>
	);
}
