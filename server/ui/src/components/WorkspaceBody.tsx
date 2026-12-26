import { FoldVertical, List, Search } from "lucide-react";
import { Activity, type ReactNode, useState } from "react";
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

/** An explorer sits beside its document, or takes the whole workspace when it
 * has none or there is no room for both. Keep the same tree and change list
 * throughout, so a selection doesn't clear expanded folders, searches or the
 * commit message.
 */
export function WorkspaceBody({
	tab,
	position,
	files,
	changes,
	children,
	documentActions,
	searching,
	onSearch,
	onBrowse,
	onCollapseFolders,
}: {
	tab?: WorkspaceTab;
	position: "left" | "right";
	files: ReactNode;
	changes: ReactNode;
	children: ReactNode;
	documentActions?: ReactNode;
	searching: boolean;
	onSearch: (open: boolean) => void;
	onBrowse: (view: NavigatorView) => void;
	onCollapseFolders: () => void;
}) {
	const [ref, narrow] = useNarrowPanel(520);
	const [hidden, setHidden] = useState({ files: false, changes: false });
	const view = navigatorFor(tab);
	// Files keeps its tree beside the empty document; Changes has its own list.
	const browsing =
		!!view &&
		(tab?.type === "changes" ||
			tab?.type === "compare" ||
			(tab?.type === "files" && narrow));
	const alongside =
		!!view && !browsing && !narrow && (tab?.type === "files" || !hidden[view]);
	const showList = browsing || alongside;
	const listName = view === "files" ? "file tree" : "change list";
	const toggleLabel = `${alongside ? "Hide" : "Show"} ${listName}`;
	const left = position === "left";
	const searchVisible = searching && showList;
	const searchLabel = searchVisible
		? "Close workspace search"
		: "Search in files";
	const listToggle = view && !browsing && tab?.type !== "files" && (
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
			<List size={16} />
		</button>
	);
	const list = (
		<Panel
			key="navigator"
			id={`navigator-${position}`}
			data-workspace-list={view}
			data-panel-side={position}
			data-pane-visible={showList}
			minSize="190px"
			maxSize="55%"
			defaultSize="232px"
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
				<div className="view-toolbar">
					<DocumentName tab={tab} />
					{listToggle}
				</div>
			)}
			<div className="relative min-h-0 min-w-0 flex-1 overflow-hidden">
				{children}
			</div>
		</Panel>
	);
	return (
		<div ref={ref} className="flex h-full min-w-0 flex-col overflow-hidden">
			{view === "files" && (
				<div className="view-toolbar" data-view-toolbar>
					<DocumentName tab={tab} />
					{documentActions}
					<button
						type="button"
						className="toolbar-button"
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
					{showList && !searchVisible && (
						<button
							type="button"
							className="toolbar-button"
							title="Collapse all folders"
							aria-label="Collapse all folders"
							onClick={onCollapseFolders}
						>
							<FoldVertical size={16} />
						</button>
					)}
					{listToggle}
				</div>
			)}
			<Group
				id="workspace-layout"
				orientation="horizontal"
				className="pane-group min-h-0 min-w-0 flex-1 overflow-hidden"
				data-split={alongside}
				disabled={!alongside}
			>
				{left ? [list, divider, content] : [content, divider, list]}
			</Group>
		</div>
	);
}

function DocumentName({ tab }: { tab?: WorkspaceTab }) {
	const path = tab?.path;
	const slash = path?.lastIndexOf("/") ?? -1;
	return (
		<span
			className="flex min-w-0 flex-1 items-baseline gap-1.5"
			title={path ?? tab?.label}
		>
			{tab?.type !== "files" && (
				<span className="max-w-full shrink-0 truncate" dir="auto">
					{path?.slice(slash + 1) ?? tab?.label}
				</span>
			)}
			{slash > 0 && (
				<span className="min-w-0 truncate text-[12px] text-fg-dim">
					{path?.slice(0, slash)}
				</span>
			)}
		</span>
	);
}
