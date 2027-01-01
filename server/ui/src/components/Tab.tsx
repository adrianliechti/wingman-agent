import {
	Bot,
	File,
	Folder,
	GitCompare,
	Globe,
	Monitor,
	Palette,
	Terminal,
	X,
} from "lucide-react";

import type { WorkspaceTab } from "../mainLayout";
import { SquareDiff } from "./ui/icons";

const icons = {
	file: File,
	files: Folder,
	changes: SquareDiff,
	diff: SquareDiff,
	compare: GitCompare,
	browser: Globe,
	computer: Monitor,
	design: Palette,
	terminal: Terminal,
	tasks: Bot,
	task: Bot,
};

export function Tab({
	id,
	kind,
	label,
	active,
	preview,
	sharing,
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
	sharing: boolean;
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
				"group relative flex h-8 max-w-full shrink-0 items-center gap-1.5 rounded-lg border pl-2.5 pr-1.5 text-[13px] transition-colors " +
				(active
					? "border-border-strong bg-bg-elevated text-fg"
					: "border-transparent text-fg-dim hover:bg-bg-surface hover:text-fg") +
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
			aria-label={`${label}${preview ? ", preview" : ""}${sharing ? ", Sharing" : ""}. Press Delete to close.`}
		>
			<Icon size={window.shell ? 16 : 15} className="shrink-0" />
			<span data-tab-label className="min-w-0 max-w-[220px]">
				<span className="block truncate">{label}</span>
			</span>
			{sharing && <span className="text-[12px] text-success">Sharing</span>}
			<span
				data-tab-close
				aria-hidden="true"
				title={"Close " + label}
				className="flex size-[19px] shrink-0 items-center justify-center rounded-md text-fg-dim transition-colors hover:bg-bg-active hover:text-fg"
			>
				<X size={13} />
			</span>
		</button>
	);
}
