import {
	ArrowDown,
	ArrowUp,
	Check,
	Copy,
	Maximize2,
	Minimize2,
	PanelRightClose,
	Plus,
	type LucideIcon,
} from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { useToast } from "./ui/Feedback";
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

/** A shell, embedded web page or design canvas uses scrolling for its own
 * content. Both pages of a stacked window also need an explicit way across. */
export function StackNavigation({
	toChat,
	onClick,
}: {
	toChat?: boolean;
	onClick: () => void;
}) {
	const label = toChat ? "Back to chat" : "Open workspace";
	const Icon = toChat ? ArrowUp : ArrowDown;
	return (
		<button
			type="button"
			title={label}
			aria-label={label}
			aria-controls={toChat ? undefined : "workspace"}
			className="flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-[13px] text-fg-muted hover:bg-bg-active hover:text-fg"
			onClick={onClick}
		>
			<Icon size={14} />
			{toChat ? "Chat" : "Workspace"}
		</button>
	);
}

export function WorkspaceControls({
	strip,
	actions,
	fullscreen,
	onFullscreen,
	onHide,
	children,
}: {
	strip: ReactNode;
	children?: ReactNode;
	actions: WorkspaceAction[];
	fullscreen: boolean;
	onFullscreen?: () => void;
	onHide?: () => void;
}) {
	const [open, setOpen] = useState(false);
	const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
	const fullscreenLabel = fullscreen ? "Exit fullscreen" : "Enter fullscreen";
	return (
		<>
			<div className="flex min-w-0 flex-1 items-center gap-1">
				{strip}
				<button
					data-add-view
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
			</div>
			{children}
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
					aria-controls="workspace"
					aria-expanded={true}
					className="toolbar-button panel-toggle"
					onClick={onHide}
				>
					<PanelRightClose size={17} />
				</button>
			)}
		</>
	);
}

export function CopyFileButton({ text }: { text: string }) {
	const toast = useToast();
	const [copied, setCopied] = useState(false);
	useEffect(() => {
		if (!copied) return;
		const timer = window.setTimeout(() => setCopied(false), 1500);
		return () => window.clearTimeout(timer);
	}, [copied]);
	const copy = async () => {
		try {
			await navigator.clipboard.writeText(text);
			setCopied(true);
		} catch (error) {
			toast({
				title: "Copy failed",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
		}
	};
	const label = copied ? "Copied" : "Copy file contents";
	return (
		<button
			type="button"
			className="toolbar-button"
			title={label}
			aria-label={label}
			onClick={() => void copy()}
		>
			{copied ? <Check size={16} /> : <Copy size={16} />}
		</button>
	);
}
