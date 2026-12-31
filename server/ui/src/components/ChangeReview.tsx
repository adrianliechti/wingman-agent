import { useQuery } from "@tanstack/react-query";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
	ArrowUpRight,
	ChevronDown,
	ChevronRight,
	CircleCheck,
	Circle,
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
	useEffectEvent,
	useLayoutEffect,
	useRef,
	useState,
	useSyncExternalStore,
	type MouseEvent,
	type ReactNode,
} from "react";
import type { GitFileStatus } from "../types/protocol";
import { reviewQuery, type ReviewFile } from "../state/reviewDiff";
import { useReviewSettings } from "../hooks/useReviewSettings";
import { useReviewFind } from "./ReviewFind";
import { ReviewCommands, ReviewOptions } from "./ReviewOptions";
export type { ReviewFile } from "../state/reviewDiff";
import { useNarrowPanel } from "../hooks/useNarrowPanel";
import { workspaceClient } from "../state/workspaceClient";
import { ChangeDiff } from "./ChangeDiff";
import { ChangeList, ChangeCounts, FileName } from "./ChangeList";
import { MenuItem, MenuSeparator, MoreMenu } from "./ui/Floating";

export interface ReviewControls {
	wholeFile: boolean;
	toggleWholeFile: () => void;
}

export interface ReviewActions {
	disabled?: boolean;
	onStage?: (staged: boolean, file?: GitFileStatus) => void;
	onContextMenu?: (
		event: MouseEvent,
		file: ReviewFile,
		controls?: ReviewControls,
	) => void;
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
	onSearch?: () => void;
	fullWidth?: boolean;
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
	onSearch,
	fullWidth,
	wrapList,
	onInteract,
	...actions
}: Props) {
	"use no memo";
	const desktop = !!window.shell;
	const settings = useReviewSettings();
	const [panel, narrow] = useNarrowPanel(desktop ? 640 : 520);
	const left =
		desktop &&
		!listOnly &&
		(settings.listPosition === "Left" ||
			(settings.listPosition === "Automatic" && fullWidth));
	const [hidden, setHidden] = useState(false);
	const [overlay, setOverlay] = useState(false);
	const visible = listOnly || (narrow ? overlay : !hidden);
	const overlayOpen = narrow && overlay && !listOnly;
	const toggle = useRef<HTMLButtonElement>(null);
	const toggleList = () => (narrow ? setOverlay(!overlay) : setHidden(!hidden));
	const [wholeFiles, setWholeFiles] = useState<Set<string>>(new Set());
	const contextMenu = (event: MouseEvent, file: ReviewFile) =>
		actions.onContextMenu?.(
			event,
			file,
			desktop && !listOnly && !file.binary
				? {
						wholeFile: wholeFiles.has(file.key),
						toggleWholeFile: () =>
							setWholeFiles((current) => {
								const next = new Set(current);
								if (!next.delete(file.key)) next.add(file.key);
								return next;
							}),
					}
				: undefined,
		);
	const dismiss = () => {
		setOverlay(false);
		toggle.current?.focus();
	};
	const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
	const [scroll, compactDiff] = useNarrowPanel(480, desktop && !listOnly);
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
	const find = useReviewFind(
		files,
		channel,
		desktop && settings.hideWhitespace,
		jump,
		() => scroll.current?.focus({ preventScroll: true }),
	);
	// A shortcut that opens Changes can leave keyboard focus on the titlebar
	// or the composer. Only the visible workspace should handle its shortcuts.
	const handleReviewKey = useEffectEvent((event: KeyboardEvent) => {
		if (
			event.defaultPrevented ||
			event.isComposing ||
			event.altKey ||
			!(event.metaKey || event.ctrlKey)
		)
			return;
		const findKey = !event.shiftKey && event.key.toLowerCase() === "f";
		const listKey = event.shiftKey && event.key.toLowerCase() === "y";
		if (!findKey && !listKey) return;
		const view = panel.current;
		if (
			!view?.getClientRects().length ||
			view.closest("[inert]") ||
			document.querySelector('[role="menu"], [aria-modal="true"]')
		)
			return;
		event.preventDefault();
		if (event.repeat) return;
		if (findKey) {
			setOverlay(false);
			find.open();
		} else toggleList();
	});
	useEffect(() => {
		if (!desktop || listOnly) return;
		window.addEventListener("keydown", handleReviewKey);
		return () => window.removeEventListener("keydown", handleReviewKey);
	}, [desktop, listOnly]);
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
			overlay={overlayOpen}
			active={active}
			{...actions}
			onContextMenu={contextMenu}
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
				} else if (find.bar && e.key === "Escape" && !e.defaultPrevented) {
					e.preventDefault();
					e.stopPropagation();
					find.close();
				}
			}}
		>
			<div
				className="view-toolbar @container/review"
				onPointerDown={onInteract}
				onKeyDown={onInteract}
			>
				{toolbar}
				{desktop &&
					!visible &&
					files.some((file) => file.layer === "staged") && (
						<button
							type="button"
							onClick={toggleList}
							className="rounded-md bg-bg-surface px-2 py-1 text-xs text-fg-muted hover:bg-bg-hover"
							title="Show staged files and commit message"
						>
							Commit…
						</button>
					)}
				{!listOnly && (
					<button
						ref={toggle}
						type="button"
						title={toggleLabel}
						aria-label={toggleLabel}
						aria-pressed={visible}
						className="toolbar-button"
						onClick={toggleList}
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
										{desktop && (
											<ReviewCommands
												onSearch={onSearch}
												onFind={find.open}
												visible={visible}
												onToggle={toggleList}
												close={close}
											/>
										)}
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
										{desktop && <ReviewOptions compact={compactDiff} />}
									</>
								)}
								{!listOnly && menu && <MenuSeparator />}
								{menu?.(close)}
							</>
						)}
					</MoreMenu>
				)}
			</div>
			{!listOnly && find.bar}
			<div className="relative flex min-h-0 flex-1">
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
												data-found-file={
													(find.current?.key === file.key &&
														find.current.line === 0) ||
													undefined
												}
												data-layer={file.layer}
												data-active-file-header={
													active === item.index || undefined
												}
												className={`sticky top-0 z-10 flex items-center gap-0.5 bg-bg-surface pr-2 ${open ? "" : "border-b border-border"}`}
												style={{ height: headerHeight }}
												onContextMenu={(event) => contextMenu(event, file)}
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
												{desktop && (
													<ViewedButton file={file} channel={channel} />
												)}
												{file.git && actions.onStage && (
													<StageButton file={file} {...actions} />
												)}
												{actions.onOpenFile && file.status !== "deleted" && (
													<button
														type="button"
														className="toolbar-button"
														aria-label={`Open ${file.path} in Files`}
														title="Open file"
														data-open-review-file={
															(desktop || file.git) && actions.onContextMenu
																? ""
																: undefined
														}
														onClick={() => actions.onOpenFile?.(file.path)}
													>
														<ArrowUpRight size={15} />
													</button>
												)}
												{(desktop || file.git) && actions.onContextMenu && (
													<button
														type="button"
														className="toolbar-button"
														aria-label={`More actions for ${file.path}`}
														aria-haspopup="menu"
														title="More actions"
														onClick={(event) => contextMenu(event, file)}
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
													wholeFile={wholeFiles.has(file.key)}
													sideBySide={
														desktop && !compactDiff && settings.sideBySide
													}
													hideWhitespace={desktop && settings.hideWhitespace}
													matches={find.grouped.get(file.key)}
													current={
														find.current?.key === file.key
															? find.current
															: undefined
													}
													navigationKey={find.cursor}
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
					className={`min-h-0 shrink-0 flex-col overflow-hidden bg-bg ${visible ? "flex" : "hidden"} ${listOnly ? "w-full" : narrow ? "absolute inset-y-0 z-30 w-[min(85%,280px)] shadow-xl" : "w-[clamp(192px,33%,300px)]"} ${listOnly ? "" : left ? "order-first left-0 border-r border-border-subtle" : "right-0 border-l border-border-subtle"}`}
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

// Query structural sharing keeps the object while its content is unchanged.
// A new snapshot starts unread and obsolete patches can be collected.
const viewed = new WeakSet<object>();
const listeners = new Set<() => void>();
function subscribeViewed(listener: () => void) {
	listeners.add(listener);
	return () => {
		listeners.delete(listener);
	};
}
function ViewedButton({
	file,
	channel,
}: {
	file: ReviewFile;
	channel?: string;
}) {
	const query = useQuery({ ...reviewQuery(file, channel), enabled: false });
	const snapshot =
		file.recorded ?? query.data?.[0] ?? (file.binary ? file : undefined);
	const checked = useSyncExternalStore(
		subscribeViewed,
		() => !!snapshot && viewed.has(snapshot),
	);
	const Icon = checked ? CircleCheck : Circle;
	return (
		<button
			type="button"
			className="toolbar-button"
			aria-pressed={checked}
			aria-label={"Mark " + file.path + " as viewed"}
			title={checked ? "Mark as unviewed" : "Mark as viewed"}
			disabled={!snapshot}
			onClick={() => {
				if (!snapshot) return;
				if (checked) viewed.delete(snapshot);
				else viewed.add(snapshot);
				for (const listener of listeners) listener();
			}}
		>
			<Icon size={15} />
		</button>
	);
}
