import {
	Bot,
	FileText,
	FolderOpen,
	GitCompareArrows,
	GitCompare,
	Globe2,
	SquareTerminal,
	X,
} from "lucide-react";

import type { WorkspaceTab } from "../mainLayout";

const icons = {
	file: FileText,
	files: FolderOpen,
	changes: GitCompareArrows,
	diff: GitCompare,
	compare: GitCompare,
	browser: Globe2,
	terminal: SquareTerminal,
	tasks: Bot,
	task: Bot,
};

export function Tab({
	id,
	kind,
	label,
	active,
	preview,
	dirty,
	position,
	count,
	onActivate,
	onNavigate,
	onClose,
	onKeepOpen,
	onDragStart,
	onDragEnd,
}: {
	id: string;
	kind: WorkspaceTab["type"];
	label: string;
	active: boolean;
	preview: boolean;
	dirty: boolean;
	position: number;
	count: number;
	onActivate: () => void;
	onNavigate: (position: number) => void;
	onClose: () => void;
	onKeepOpen: () => void;
	onDragStart?: () => void;
	onDragEnd?: () => void;
}) {
	const Icon = icons[kind];

	return (
		<button
			type="button"
			role="tab"
			aria-selected={active}
			tabIndex={active ? 0 : -1}
			data-center-tab={id}
			data-tab-preview={preview || undefined}
			draggable={!!onDragStart}
			onDragStart={(event) => {
				event.dataTransfer.setData("text/plain", id);
				event.dataTransfer.effectAllowed = "move";
				onDragStart?.();
			}}
			onDragEnd={onDragEnd}
			className={
				"group relative flex h-8 max-w-full shrink-0 items-center gap-1.5 rounded-lg border border-transparent pl-2.5 pr-1.5 text-[13px] transition-colors " +
				(active
					? "bg-bg-hover border-border-strong text-fg"
					: "text-fg-dim hover:bg-bg-surface hover:text-fg") +
				(preview ? " italic" : "")
			}
			onClick={(event) => {
				if ((event.target as Element).closest("[data-tab-close]")) {
					onClose();
					return;
				}
				onActivate();
			}}
			onKeyDown={(event) => {
				let next = position;
				if (event.key === "ArrowLeft") next = (position - 1 + count) % count;
				else if (event.key === "ArrowRight") next = (position + 1) % count;
				else if (event.key === "Home") next = 0;
				else if (event.key === "End") next = count - 1;
				else if (event.key === "Delete") {
					event.preventDefault();
					onClose();
					return;
				} else return;
				event.preventDefault();
				onNavigate(next);
			}}
			onDoubleClick={onKeepOpen}
			title={label}
			aria-label={`${label}${preview ? ", preview" : ""}${dirty ? ", unsaved changes" : ""}. Press Delete to close.`}
		>
			<Icon size={15} className="shrink-0" />
			<span className="max-w-[220px] truncate">{label}</span>
			<span
				data-tab-close
				aria-hidden="true"
				title={"Close " + label}
				className="flex size-[19px] shrink-0 items-center justify-center rounded-md text-fg-dim transition-colors hover:bg-bg-active hover:text-fg"
			>
				{dirty && (
					<span className="size-1.5 rounded-full bg-fg-muted group-hover:hidden" />
				)}
				<X
					size={13}
					className={dirty ? "hidden group-hover:block" : undefined}
				/>
			</span>
		</button>
	);
}
