import {
	Maximize2,
	Minimize2,
	PanelRightClose,
	Plus,
	type LucideIcon,
} from "lucide-react";
import { type Ref, useState } from "react";
import { FloatingMenu } from "./ui/Floating";

export interface WorkspaceAction {
	label: string;
	icon: LucideIcon;
	shortcut?: string;
	run: () => void;
	secondary?: boolean;
}

function ViewChoices({
	actions,
	close,
}: {
	actions: WorkspaceAction[];
	close?: () => void;
}) {
	return actions.map(
		({ label, icon: Icon, shortcut, run, secondary }, index) => (
			<button
				key={label}
				type="button"
				role={close ? "menuitem" : undefined}
				aria-label={label}
				className={`workspace-choice flex w-full items-center gap-3 rounded-lg px-3 text-left text-fg-muted transition-colors hover:bg-bg-hover hover:text-fg focus-visible:bg-bg-hover ${close ? "h-9 text-[13px]" : "h-11 text-sm"} ${secondary && !actions[index - 1]?.secondary ? "mt-2" : ""}`}
				onClick={() => {
					close?.();
					run();
				}}
			>
				<Icon size={17} strokeWidth={1.7} className="shrink-0" />
				<span className="min-w-0 flex-1 truncate text-fg">{label}</span>
				{shortcut && (
					<kbd aria-hidden className="font-sans text-[12px] text-fg-dim">
						{shortcut}
					</kbd>
				)}
			</button>
		),
	);
}

export function WorkspaceLauncher({ actions }: { actions: WorkspaceAction[] }) {
	return (
		<div className="flex h-full overflow-y-auto p-4" data-workspace-launcher>
			<div
				className="m-auto w-full max-w-[290px]"
				role="group"
				aria-label="Open a workspace view"
			>
				<ViewChoices actions={actions.filter((action) => !action.secondary)} />
			</div>
		</div>
	);
}

export function WorkspaceControls({
	actions,
	fileToolbarRef,
	fullscreen,
	onFullscreen,
	onHide,
}: {
	actions: WorkspaceAction[];
	fileToolbarRef: Ref<HTMLDivElement>;
	fullscreen: boolean;
	onFullscreen?: () => void;
	onHide?: () => void;
}) {
	const [open, setOpen] = useState(false);
	const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
	const fullscreenLabel = fullscreen ? "Exit fullscreen" : "Enter fullscreen";
	return (
		<>
			<button
				type="button"
				ref={setAnchor}
				title="Add workspace view"
				aria-label="Add workspace view"
				aria-haspopup="menu"
				aria-expanded={open}
				className="toolbar-button"
				onClick={() => setOpen((value) => !value)}
			>
				<Plus size={18} />
			</button>
			<FloatingMenu
				open={open}
				onOpenChange={setOpen}
				reference={anchor}
				placement="bottom-start"
				label="Workspace views"
				className="z-[100] w-[260px] rounded-xl border border-border-strong bg-bg-elevated p-1.5 shadow-xl"
			>
				<ViewChoices actions={actions} close={() => setOpen(false)} />
			</FloatingMenu>
			<div className="min-w-0 flex-1" />
			<div
				ref={fileToolbarRef}
				className="flex shrink-0 items-center gap-1 empty:hidden"
			/>
			{onFullscreen && (
				<button
					type="button"
					title={fullscreenLabel}
					aria-label={fullscreenLabel}
					aria-pressed={fullscreen}
					className="toolbar-button"
					onClick={onFullscreen}
				>
					{fullscreen ? <Minimize2 size={16} /> : <Maximize2 size={16} />}
				</button>
			)}
			{onHide && (
				<button
					type="button"
					title="Hide workspace"
					aria-label="Hide workspace"
					className="toolbar-button"
					onClick={onHide}
				>
					<PanelRightClose size={17} />
				</button>
			)}
		</>
	);
}
