import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { WorkspaceTab } from "../mainLayout";
import { ChevronDown, X } from "lucide-react";
import { FloatingMenu, menuClass } from "./ui/Floating";
import { Tab } from "./Tab";

const gap = 4;
const minimum = 112;
const overflowButton = 24;

export function TabStrip({
	tabs,
	activeTabId,
	dragTabId,
	onActivate,
	onClose,
	onKeepOpen,
	onContextMenu,
	onDragStart,
	onDragEnd,
	onDropTab,
}: {
	tabs: WorkspaceTab[];
	activeTabId: string;
	dragTabId: string | null;
	onActivate: (tab: WorkspaceTab) => void;
	onClose: (tab: WorkspaceTab) => void;
	onKeepOpen: (id: string) => void;
	onContextMenu: (x: number, y: number, tabId: string | undefined) => void;
	onDragStart: (tabId: string) => void;
	onDragEnd: () => void;
	onDropTab: (index: number) => void;
}) {
	const listRef = useRef<HTMLDivElement>(null);
	const [slots, setSlots] = useState(0);
	const [hidden, setHidden] = useState<string[]>([]);
	const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
	const [open, setOpen] = useState(false);
	const overflow = slots ? tabs.filter((tab) => hidden.includes(tab.id)) : [];
	if (!overflow.length && open) setOpen(false);
	// Measure the entire row, which does not change size as individual tabs
	// shrink or the overflow button appears. Reserve a full slot for each
	// scroll-snapped tab and keep Add next to the last visible one.
	useLayoutEffect(() => {
		const row = listRef.current?.parentElement;
		const add = row?.querySelector<HTMLElement>("[data-add-view]");
		if (!row || !add || !window.shell || tabs.length < 2) {
			setSlots(0);
			return;
		}
		const measure = () => {
			if (!row.clientWidth) return;
			const width = row.clientWidth - add.offsetWidth - gap;
			const fits = width + gap >= tabs.length * (minimum + gap);
			setSlots(
				fits
					? 0
					: Math.max(1, Math.floor((width - overflowButton) / (minimum + gap))),
			);
		};
		measure();
		const observer = new ResizeObserver(measure);
		observer.observe(row);
		return () => observer.disconnect();
	}, [tabs.length]);
	useEffect(() => {
		const list = listRef.current;
		if (!list || !slots) return;
		const buttons = [
			...list.querySelectorAll<HTMLElement>("[data-center-tab]"),
		];
		const measure = () => {
			if (!list.clientWidth) return;
			const bounds = list.getBoundingClientRect();
			const ids = buttons.flatMap((button) => {
				const rect = button.getBoundingClientRect();
				return rect.left < bounds.left - 1 || rect.right > bounds.right + 1
					? [button.dataset.centerTab!]
					: [];
			});
			setHidden((prev) =>
				prev.length === ids.length &&
				ids.every((id, index) => id === prev[index])
					? prev
					: ids,
			);
		};
		const observer = new ResizeObserver(measure);
		observer.observe(list);
		for (const button of buttons) observer.observe(button);
		list.addEventListener("scroll", measure);
		return () => {
			observer.disconnect();
			list.removeEventListener("scroll", measure);
		};
	}, [slots, tabs]);
	const [indicator, setIndicator] = useState<{
		index: number;
		x: number;
	} | null>(null);

	useEffect(() => {
		const list = listRef.current;
		const tab = list?.querySelector<HTMLElement>(
			`[data-center-tab="${CSS.escape(activeTabId)}"]`,
		);
		if (!list || !tab) return;
		const observer = new ResizeObserver(() => {
			const listRect = list.getBoundingClientRect();
			const tabRect = tab.getBoundingClientRect();
			if (tabRect.left < listRect.left) {
				list.scrollLeft -= listRect.left - tabRect.left;
			} else if (tabRect.right > listRect.right) {
				list.scrollLeft += tabRect.right - listRect.right;
			}
		});
		observer.observe(list);
		observer.observe(tab);
		return () => observer.disconnect();
	}, [activeTabId, tabs.length]);

	const dropPosition = (clientX: number) => {
		const list = listRef.current;
		if (!list) return null;
		const listRect = list.getBoundingClientRect();
		const tabs = Array.from(
			list.querySelectorAll<HTMLElement>("[data-center-tab]"),
		);
		let index = tabs.length;
		let x = list.scrollLeft;
		for (let i = 0; i < tabs.length; i++) {
			const rect = tabs[i].getBoundingClientRect();
			if (clientX < rect.left + rect.width / 2) {
				index = i;
				x = rect.left - listRect.left + list.scrollLeft;
				break;
			}
			x = rect.right - listRect.left + list.scrollLeft;
		}
		return { index, x };
	};

	return (
		<>
			<div
				ref={listRef}
				style={
					window.shell
						? ({
								gap,
								"--workspace-tab-width": slots
									? `calc((100% + ${gap}px) / ${slots} - ${gap}px)`
									: minimum + "px",
								flexBasis: slots ? "100%" : undefined,
								minWidth: slots
									? undefined
									: `min(100%, ${tabs.length * (minimum + gap) - gap}px)`,
							} as React.CSSProperties)
						: undefined
				}
				className="tab-strip relative flex min-w-0 items-center gap-1 overflow-x-auto overscroll-x-contain scrollbar-none"
				role="tablist"
				aria-label="Workspace tabs"
				onContextMenu={(event) => {
					event.preventDefault();
					const tabElement = (event.target as Element).closest<HTMLElement>(
						"[data-center-tab]",
					);
					onContextMenu(
						event.clientX,
						event.clientY,
						tabElement?.dataset.centerTab,
					);
				}}
				onDragOver={(event) => {
					if (!dragTabId) return;
					event.preventDefault();
					event.dataTransfer.dropEffect = "move";
					setIndicator(dropPosition(event.clientX));
				}}
				onDragLeave={(event) => {
					if (event.currentTarget.contains(event.relatedTarget as Node)) return;
					setIndicator(null);
				}}
				onDrop={(event) => {
					if (!dragTabId) return;
					event.preventDefault();
					const position = dropPosition(event.clientX);
					setIndicator(null);
					if (position) onDropTab(position.index);
				}}
			>
				{tabs.map((tab, index) => {
					return (
						<Tab
							key={tab.id}
							id={tab.id}
							kind={tab.type}
							label={tab.label}
							active={tab.id === activeTabId}
							preview={!!tab.preview}
							sharing={!!tab.sharing}
							position={index}
							count={tabs.length}
							onActivate={() => onActivate(tab)}
							onNavigate={(next) => {
								const target = tabs[next];
								if (!target) return;
								onActivate(target);
								requestAnimationFrame(() =>
									listRef.current
										?.querySelector<HTMLElement>(
											`[data-center-tab="${CSS.escape(target.id)}"]`,
										)
										?.focus(),
								);
							}}
							onClose={() => onClose(tab)}
							onKeepOpen={() => onKeepOpen(tab.id)}
							onDragStart={() => onDragStart(tab.id)}
							onDragEnd={() => {
								setIndicator(null);
								onDragEnd();
							}}
						/>
					);
				})}
				{indicator && dragTabId && (
					<span
						aria-hidden="true"
						className="pointer-events-none absolute top-1 bottom-1 w-[2px] rounded-full bg-accent"
						style={{ left: `${indicator.x}px` }}
					/>
				)}
			</div>
			{tabs.length > 1 && overflow.length > 0 && (
				<>
					<button
						type="button"
						className="toolbar-button"
						style={{ width: overflowButton }}
						aria-label="Hidden workspace tabs"
						title="Hidden workspace tabs"
						aria-haspopup="menu"
						aria-expanded={open}
						ref={setAnchor}
						onClick={() => setOpen(!open)}
					>
						<ChevronDown size={15} />
					</button>
					<FloatingMenu
						open={open}
						reference={anchor}
						label="Hidden workspace tabs"
						onOpenChange={setOpen}
						placement="bottom-end"
						className={menuClass + " w-60"}
					>
						{overflow.map((tab) => (
							<div
								key={tab.id}
								className="flex items-center rounded-lg hover:bg-bg-hover"
							>
								<button
									type="button"
									role="menuitem"
									className="h-8 min-w-0 flex-1 truncate px-2.5 text-left text-[13px]"
									title={tab.label}
									onClick={() => {
										setOpen(false);
										onActivate(tab);
									}}
								>
									{tab.label}
								</button>
								<button
									type="button"
									role="menuitem"
									aria-label={"Close " + tab.label}
									className="toolbar-button size-7!"
									onClick={() => {
										setOpen(false);
										onClose(tab);
									}}
								>
									<X size={14} />
								</button>
							</div>
						))}
					</FloatingMenu>
				</>
			)}
		</>
	);
}
