import { ListTree, Search } from "lucide-react";
import { Activity, type ReactNode, useState } from "react";
import { createPortal } from "react-dom";
import { Group, Panel, Separator } from "react-resizable-panels";
import { useNarrowPanel } from "../hooks/useNarrowPanel";
import type { WorkspaceTab } from "../mainLayout";

export type NavigatorView = "files" | "changes";

function navigatorFor(tab?: WorkspaceTab): NavigatorView | undefined {
	switch (tab?.type) {
		case "file":
		case "files":
			return "files";
		case "changes":
			return tab.changes ? undefined : "changes";
		case "diff":
		case "compare":
			return "changes";
	}
}

/** Each explorer can take the whole workspace, or sit beside its document.
 * Keep the same tree and change list when switching between the two, so a
 * selection doesn't clear expanded folders, searches or the commit message.
 */
export function WorkspaceBody({
	tab,
	position,
	files,
	changes,
	children,
	fileToolbar,
	documentActions,
	searching,
	onSearch,
	onBrowse,
}: {
	tab?: WorkspaceTab;
	position: "left" | "right";
	files: ReactNode;
	changes: ReactNode;
	children: ReactNode;
	fileToolbar: HTMLElement | null;
	documentActions?: ReactNode;
	searching: boolean;
	onSearch: (open: boolean) => void;
	onBrowse: (view: NavigatorView) => void;
}) {
	const [ref, narrow] = useNarrowPanel(520);
	const [hidden, setHidden] = useState({ files: false, changes: false });
	const view = navigatorFor(tab);
	const browsing = !!view && (tab?.type === view || tab?.type === "compare");
	const alongside = !!view && !browsing && !narrow && !hidden[view];
	const showList = browsing || alongside;
	const listName = view === "files" ? "file tree" : "change list";
	const toggleLabel = `${alongside ? "Hide" : "Show"} ${listName}`;
	const left = position === "left";
	const searchVisible = searching && showList;
	const searchLabel = searchVisible
		? "Close workspace search"
		: "Search in files";
	const listToggle = view && !browsing && (
		<button
			type="button"
			className="toolbar-button"
			title={toggleLabel}
			aria-label={toggleLabel}
			aria-pressed={alongside}
			onClick={() => {
				if (narrow) onBrowse(view);
				else setHidden((current) => ({ ...current, [view]: !current[view] }));
			}}
		>
			<ListTree size={16} />
		</button>
	);
	const list = (
		<Panel
			key="navigator"
			id={`navigator-${position}`}
			data-workspace-list={view}
			data-panel-side={position}
			data-pane-visible={showList}
			minSize="218px"
			maxSize="55%"
			defaultSize="250px"
			groupResizeBehavior="preserve-pixel-size"
			className={`overflow-hidden ${alongside ? (left ? "border-r border-border-subtle" : "border-l border-border-subtle") : ""}`}
		>
			<Activity mode={showList && view === "files" ? "visible" : "hidden"}>
				{files}
			</Activity>
			<Activity mode={showList && view === "changes" ? "visible" : "hidden"}>
				{changes}
			</Activity>
		</Panel>
	);
	const divider = (
		<Separator
			key="navigator-divider"
			aria-label={`Resize ${listName}`}
			disabled={!alongside}
			className="pane-divider relative z-20 -mx-1.5 w-3 shrink-0 cursor-col-resize"
		/>
	);
	const content = (
		<Panel
			key="document"
			id="workspace-content"
			minSize="230px"
			data-pane-visible={!browsing}
			className="flex min-w-0 flex-col overflow-hidden"
		>
			{view === "changes" && !browsing && (
				<div className="flex h-10 shrink-0 items-center gap-1 border-b border-border-subtle px-2 text-[12px] text-fg-muted">
					<span
						className="min-w-0 flex-1 truncate pl-1.5"
						dir="auto"
						title={tab?.path ?? tab?.label}
					>
						{tab?.path?.startsWith("untitled:")
							? tab.label
							: (tab?.path ?? tab?.label)}
					</span>
					{listToggle}
				</div>
			)}
			<div className="relative min-h-0 min-w-0 flex-1 overflow-hidden">
				{children}
			</div>
		</Panel>
	);
	return (
		<Group
			id="workspace-layout"
			orientation="horizontal"
			elementRef={ref}
			className="pane-group h-full min-w-0 overflow-hidden"
			data-split={alongside}
			disabled={!alongside}
		>
			{view === "files" &&
				fileToolbar &&
				createPortal(
					<>
						<button
							type="button"
							className="toolbar-button aria-pressed:bg-bg-hover aria-pressed:text-fg"
							title={searchLabel}
							aria-label={searchLabel}
							aria-pressed={searchVisible}
							aria-keyshortcuts="Control+Shift+F Meta+Shift+F"
							onClick={() => {
								if (!showList) onBrowse("files");
								onSearch(!searchVisible);
							}}
						>
							<Search size={16} />
						</button>
						{documentActions}
						{listToggle}
					</>,
					fileToolbar,
				)}
			{left ? [list, divider, content] : [content, divider, list]}
		</Group>
	);
}
