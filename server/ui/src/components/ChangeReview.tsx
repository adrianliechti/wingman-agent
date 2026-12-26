import { useVirtualizer } from "@tanstack/react-virtual";
import {
	ArrowUpRight,
	ChevronDown,
	ChevronRight,
	Ellipsis,
	FoldVertical,
	List,
	Minus,
	Plus,
	UnfoldVertical,
} from "lucide-react";
import {
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
	type MouseEvent,
	type ReactNode,
} from "react";
import type { TurnFileChange } from "../api/turnReviews";
import type { DiffLayer, DiffSummary, GitFileStatus } from "../types/protocol";
import { useNarrowPanel } from "../hooks/useNarrowPanel";
import { useWorkspaceInfo } from "../hooks/useWorkspaceInfo";
import { workspaceClient } from "../state/workspaceClient";
import { ChangeDiff } from "./ChangeDiff";
import { ChangeList, ChangeCounts, FileName } from "./ChangeList";
import { MenuItem, MenuSeparator, MoreMenu } from "./ui/Floating";

export interface ReviewFile extends DiffSummary {
	key: string;
	git?: GitFileStatus;
	layer?: DiffLayer;
	recorded?: TurnFileChange;
}

export interface ReviewActions {
	disabled?: boolean;
	onStage?: (staged: boolean, file?: GitFileStatus) => void;
	onContextMenu?: (event: MouseEvent, file: ReviewFile) => void;
	onOpenFile?: (path: string) => void;
	onOpenDiff?: (file: ReviewFile) => void;
}
interface Props extends ReviewActions {
	files: ReviewFile[];
	toolbar: ReactNode;
	menu?: (close: () => void) => ReactNode;
	empty?: ReactNode;
	channel?: string;
	selection?: { path?: string };
	listOnly?: boolean;
	wrapList?: (list: ReactNode) => ReactNode;
	onInteract?: () => void;
}

const headerHeight = 32;
export function ChangeReview({
	files,
	toolbar,
	menu,
	empty,
	channel,
	selection,
	listOnly,
	wrapList,
	onInteract,
	...actions
}: Props) {
	"use no memo";
	const [panel, narrow] = useNarrowPanel(520);
	const left = useWorkspaceInfo()?.["window.sidebar.position"] === "left";
	const [hidden, setHidden] = useState(false);
	const [overlay, setOverlay] = useState(false);
	const visible = listOnly || (narrow ? overlay : !hidden);
	const overlayOpen = narrow && overlay && !listOnly;
	const toggle = useRef<HTMLButtonElement>(null);
	const dismiss = () => {
		setOverlay(false);
		toggle.current?.focus();
	};
	const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
	const scroll = useRef<HTMLDivElement>(null);
	const itemKey = useCallback((i: number) => files[i].key, [files]);
	// Keep a comparison snapshot subscribed while scrolling, including between resource reads.
	useEffect(
		() =>
			channel ? workspaceClient().ahp.watch(channel, () => {}) : undefined,
		[channel],
	);
	// oxlint-disable-next-line react/incompatible-library -- Read the live range to synchronize the selector.
	const virtual = useVirtualizer({
		count: files.length,
		enabled: !listOnly,
		getScrollElement: () => scroll.current,
		getItemKey: itemKey,
		estimateSize: (i) => {
			const file = files[i];
			const lines = (file.added ?? 0) + (file.removed ?? 0);
			const size =
				headerHeight +
				(collapsed.has(file.key)
					? 0
					: file.binary
						? 40
						: (lines || 2) * 20 + (file.status === "modified" ? 160 : 8));
			// Match the last section's min-height before it mounts. End and
			// direct jumps can then align even a one-line file to the top.
			return i === files.length - 1 && i > 0
				? Math.max(size, scroll.current?.clientHeight ?? 0)
				: size;
		},
		overscan: 1,
	});
	const items = virtual.getVirtualItems();
	const active = virtual.range?.startIndex ?? 0;
	const jump = (index: number) => {
		if (!files[index]) return;
		if (overlayOpen) scroll.current?.focus({ preventScroll: true });
		setOverlay(false);
		setCollapsed((current) => {
			if (!current.has(files[index].key)) return current;
			const next = new Set(current);
			next.delete(files[index].key);
			return next;
		});
		virtual.scrollToIndex(index, { align: "start" });
	};
	const collapsedAll = useRef(false);
	const setAllCollapsed = (collapse: boolean) => {
		collapsedAll.current = true;
		setCollapsed(new Set(collapse ? files.map((file) => file.key) : []));
	};
	useLayoutEffect(() => {
		if (!collapsedAll.current) return;
		collapsedAll.current = false;
		// Files outside the viewport changed size too: estimate them again.
		virtual.measure();
		scroll.current
			?.querySelectorAll("section[data-index]")
			.forEach((section) => virtual.measureElement(section));
		virtual.scrollToIndex(active, { align: "start" });
	});
	const previousChannel = useRef(channel);
	useLayoutEffect(() => {
		if (previousChannel.current === channel) return;
		previousChannel.current = channel;
		virtual.scrollToOffset(0);
	}, [channel, virtual]);
	const lastJump = useRef<Props["selection"]>(undefined);
	useLayoutEffect(() => {
		if (!selection || selection === lastJump.current || !files.length) return;
		lastJump.current = selection;
		jump(
			Math.max(
				0,
				files.findIndex((file) => file.path === selection.path),
			),
		);
	});

	const list = (
		<ChangeList
			files={files}
			visible={visible}
			active={active}
			{...actions}
			onSelect={(i) => {
				onInteract?.();
				if (listOnly) actions.onOpenDiff?.(files[i]);
				else jump(i);
			}}
		/>
	);
	const toggleLabel = visible ? "Hide change list" : "Show change list";
	return (
		<div
			ref={panel}
			className="flex h-full min-w-0 flex-col overflow-hidden bg-bg"
			onKeyDown={(e) => {
				if (overlayOpen && !e.defaultPrevented && e.key === "Escape") {
					e.preventDefault();
					e.stopPropagation();
					dismiss();
				}
			}}
		>
			<div
				className="view-toolbar"
				onPointerDown={onInteract}
				onKeyDown={onInteract}
			>
				{toolbar}
				{!listOnly && (
					<button
						ref={toggle}
						type="button"
						title={toggleLabel}
						aria-label={toggleLabel}
						aria-pressed={visible}
						className="toolbar-button"
						onClick={() => (narrow ? setOverlay(!overlay) : setHidden(!hidden))}
					>
						<List size={16} />
					</button>
				)}
				{(!listOnly || menu) && (
					<MoreMenu label="More actions">
						{(close) => (
							<>
								{!listOnly && (
									<>
										<MenuItem
											icon={<FoldVertical size={15} />}
											label="Collapse all files"
											onClick={() => {
												close();
												setAllCollapsed(true);
											}}
										/>
										<MenuItem
											icon={<UnfoldVertical size={15} />}
											label="Expand all files"
											onClick={() => {
												close();
												setAllCollapsed(false);
											}}
										/>
									</>
								)}
								{!listOnly && menu && <MenuSeparator />}
								{menu?.(close)}
							</>
						)}
					</MoreMenu>
				)}
			</div>
			<div
				className={`relative flex min-h-0 flex-1 ${left ? "flex-row-reverse" : ""}`}
			>
				{!listOnly && (
					<div
						ref={scroll}
						className="min-w-0 flex-1 overflow-x-hidden overflow-y-auto [container-type:size] [overflow-anchor:none]"
						data-virtual-compare-list
						role="region"
						aria-label="File changes"
						tabIndex={0}
						onPointerDown={onInteract}
						onKeyDown={onInteract}
					>
						{!files.length ? (
							empty
						) : (
							<div
								className="relative w-full"
								style={{ height: virtual.getTotalSize() }}
							>
								{items.map((item) => {
									const file = files[item.index];
									const open = !collapsed.has(file.key);
									return (
										<section
											key={item.key}
											ref={virtual.measureElement}
											data-index={item.index}
											className="absolute inset-x-0"
											style={{
												top: item.start,
												minHeight:
													item.index === files.length - 1 && files.length > 1
														? "100cqh"
														: undefined,
											}}
										>
											<div
												data-compare-file={file.path}
												data-layer={file.layer}
												data-active-file-header={
													active === item.index || undefined
												}
												className={`sticky top-0 z-10 flex items-center gap-0.5 bg-bg-surface pr-2 ${open ? "" : "border-b border-border"}`}
												style={{ height: headerHeight }}
												onContextMenu={(event) =>
													actions.onContextMenu?.(event, file)
												}
											>
												<button
													type="button"
													aria-expanded={open}
													title={file.path}
													className="flex h-full min-w-0 flex-1 items-center gap-2 px-3 text-left text-[13px] text-fg"
													onClick={() => {
														setCollapsed((current) => {
															const next = new Set(current);
															if (open) next.add(file.key);
															else next.delete(file.key);
															return next;
														});
														if (
															open &&
															item.start < (scroll.current?.scrollTop ?? 0)
														)
															virtual.scrollToIndex(item.index, {
																align: "start",
															});
													}}
												>
													{open ? (
														<ChevronDown
															size={14}
															className="shrink-0 text-fg-dim"
														/>
													) : (
														<ChevronRight
															size={14}
															className="shrink-0 text-fg-dim"
														/>
													)}
													<FileName file={file} header />
													{file.layer === "staged" && (
														<span className="shrink-0 rounded-full bg-bg-active px-2 text-[11px] leading-[18px] text-fg-muted">
															Staged
														</span>
													)}
													<span className="flex-1" />
													<ChangeCounts file={file} />
												</button>
												{file.git && actions.onStage && (
													<StageButton file={file} {...actions} />
												)}
												{actions.onOpenFile && file.status !== "deleted" && (
													<button
														type="button"
														className="toolbar-button"
														aria-label={`Open ${file.path} in Files`}
														title="Open file"
														onClick={() => actions.onOpenFile?.(file.path)}
													>
														<ArrowUpRight size={15} />
													</button>
												)}
												{file.git && actions.onContextMenu && (
													<button
														type="button"
														className="toolbar-button"
														aria-label={`More actions for ${file.path}`}
														aria-haspopup="menu"
														title="More actions"
														onClick={(event) =>
															actions.onContextMenu?.(event, file)
														}
													>
														<Ellipsis size={15} />
													</button>
												)}
											</div>
											{open && (
												<ChangeDiff
													file={file}
													channel={channel}
													scroll={scroll}
													top={item.start + headerHeight}
												/>
											)}
										</section>
									);
								})}
							</div>
						)}
					</div>
				)}
				{overlayOpen && (
					<button
						type="button"
						tabIndex={-1}
						aria-label="Dismiss change list"
						className="absolute inset-0 z-20 bg-black/20"
						onClick={dismiss}
					/>
				)}
				<aside
					aria-label="Changed files"
					data-panel-side={left ? "left" : "right"}
					className={`min-h-0 shrink-0 flex-col overflow-hidden bg-bg ${visible ? "flex" : "hidden"} ${listOnly ? "w-full" : narrow ? `absolute inset-y-0 z-30 w-[min(85%,280px)] shadow-xl ${left ? "left-0" : "right-0"}` : "w-[clamp(192px,33%,300px)]"} ${listOnly ? "" : left ? "border-r border-border-subtle" : "border-l border-border-subtle"}`}
				>
					{wrapList ? wrapList(list) : list}
				</aside>
			</div>
		</div>
	);
}

function StageButton({
	file,
	onStage,
	disabled,
}: ReviewActions & { file: ReviewFile }) {
	const staged = file.layer === "staged";
	const Icon = staged ? Minus : Plus;
	const label = staged ? "Unstage" : "Stage";
	return (
		<button
			type="button"
			className="toolbar-button"
			disabled={disabled}
			aria-label={`${label} changes in ${file.path}`}
			title={label}
			onClick={() => onStage?.(staged, file.git)}
		>
			<Icon size={15} />
		</button>
	);
}
