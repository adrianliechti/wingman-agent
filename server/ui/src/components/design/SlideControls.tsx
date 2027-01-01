import { Check, ChevronDown, ChevronUp, Minus, Plus, X } from "lucide-react";
import { useContext, useEffect, useRef, useState } from "react";
import type { Board } from "../../state/designFolder";
import { speakerNotes } from "../../state/designSource";
import { CanvasZoomContext } from "../canvasZoom";
import { FloatingMenu, MenuSeparator, menuClass } from "../ui/Floating";
import { DesignFrame } from "./DesignFrame";

export interface ViewOptions {
	single: boolean;
	thumbnails: boolean;
	notes: boolean;
	rulers: boolean;
}

const menuRow =
	"flex items-center gap-2 h-8 w-full px-2.5 rounded-lg text-[13px] text-left hover:bg-bg-hover focus-visible:bg-bg-hover";
export function CanvasViewMenu({
	anchor,
	onClose,
	slides,
	view,
	onView,
}: {
	anchor: Element;
	onClose: () => void;
	slides: boolean;
	view: ViewOptions;
	onView: (patch: Partial<ViewOptions>) => void;
}) {
	const zoom = useContext(CanvasZoomContext);
	if (!zoom) return null;
	const choice = (label: string, key: keyof ViewOptions, value = true) => {
		const checked = view[key] === value;
		return (
			<button
				type="button"
				role={key === "single" ? "menuitemradio" : "menuitemcheckbox"}
				className={menuRow}
				aria-checked={checked}
				onClick={() => {
					onView({ [key]: key === "single" ? value : !checked });
					onClose();
				}}
			>
				<span className="flex-1">{label}</span>
				{checked && <Check size={15} className="text-info" />}
			</button>
		);
	};
	return (
		<FloatingMenu
			open
			reference={anchor}
			onOpenChange={(open) => !open && onClose()}
			placement="bottom-start"
			label="Canvas view"
			className={`${menuClass} min-w-52`}
		>
			{choice(slides ? "One slide" : "One artboard", "single")}
			{choice(slides ? "Grid" : "Canvas", "single", false)}
			<MenuSeparator />
			{choice(
				slides ? "Slide thumbnails" : "Artboard thumbnails",
				"thumbnails",
			)}
			{slides && choice("Speaker notes", "notes")}
			{choice("Rulers", "rulers")}
			<MenuSeparator />
			<div className="flex items-center pl-2.5 text-[13px]">
				<span className="flex-1">Zoom</span>
				<button
					type="button"
					role="menuitem"
					className="toolbar-button"
					aria-label="Zoom out"
					onClick={() => zoom.zoomBy(0.8)}
				>
					<Minus size={15} />
				</button>
				<span className="w-11 text-center tabular-nums">
					{Math.round(zoom.scale * 100)}%
				</span>
				<button
					type="button"
					role="menuitem"
					className="toolbar-button"
					aria-label="Zoom in"
					onClick={() => zoom.zoomBy(1.25)}
				>
					<Plus size={15} />
				</button>
			</div>
			<button
				type="button"
				role="menuitem"
				className={menuRow}
				onClick={() => {
					zoom.fit();
					onClose();
				}}
			>
				{slides && view.single ? "Fit the slide" : "Fit to view"}
			</button>
			<button
				type="button"
				role="menuitem"
				className={menuRow}
				onClick={() => {
					zoom.zoomBy(1 / zoom.scale);
					onClose();
				}}
			>
				100%
			</button>
		</FloatingMenu>
	);
}

type Navigation = {
	boards: Board[];
	current: Board;
	assets: number;
	onChoose: (board: Board) => void;
	slides: boolean;
};

/** Preview through the same isolated origin as the canvas. Only mount the
 * hover strip while it is open, and let the browser defer offscreen pages. */
export function Thumbnails({
	boards,
	current,
	assets,
	onChoose,
	slides,
}: Navigation) {
	const active = useRef<HTMLButtonElement>(null);
	useEffect(() => {
		active.current?.scrollIntoView({ block: "nearest" });
	}, [current.path]);
	return (
		<nav
			className="flex min-h-0 w-[160px] max-w-full shrink-0 flex-col gap-3 overflow-y-auto overscroll-contain p-3"
			aria-label={slides ? "Slide thumbnails" : "Artboard thumbnails"}
		>
			{boards.map((board, index) => {
				const scale = Math.min(112 / board.width, 125 / board.height);
				const chosen = current.path === board.path;
				return (
					<button
						type="button"
						key={board.path}
						ref={chosen ? active : undefined}
						className="flex w-full shrink-0 items-start gap-1 rounded-md text-xs text-fg-dim aria-current:text-info"
						title={board.title}
						aria-label={`${slides ? "Slide" : "Artboard"} ${index + 1}, ${board.title}`}
						aria-current={chosen ? "page" : undefined}
						onClick={() => onChoose(board)}
					>
						<span className="w-5 py-1 text-left tabular-nums">{index + 1}</span>
						<span
							aria-hidden="true"
							className={`pointer-events-none relative flex w-28 items-center justify-center overflow-hidden rounded-md bg-bg ring-2 ${chosen ? "ring-info" : "ring-border"}`}
							style={{ height: board.height * scale }}
						>
							<DesignFrame
								key={`${board.revision}:${assets}`}
								path={board.path}
								html={board.content}
								title={`Preview ${index + 1}`}
								loading="lazy"
								tabIndex={-1}
								className="shrink-0 border-0 bg-white"
								style={{
									colorScheme: "light",
									width: board.width,
									height: board.height,
									transform: `scale(${scale})`,
								}}
							/>
						</span>
					</button>
				);
			})}
		</nav>
	);
}

export function SlideRail(props: Navigation) {
	const { boards, current, onChoose, slides } = props;
	const index = boards.findIndex((board) => board.path === current.path);
	const [open, setOpen] = useState(false);
	const close = useRef<HTMLButtonElement>(null);
	const noun = slides ? "slide" : "artboard";
	const select = (board: Board) => {
		setOpen(false);
		onChoose(board);
	};
	return (
		<div
			data-slide-rail
			className="pointer-events-none absolute top-0 bottom-12 left-0 z-20 flex items-center"
			onMouseLeave={() => setOpen(false)}
			onKeyDown={(event) => {
				if (event.key === "Escape" && open) {
					event.stopPropagation();
					setOpen(false);
					close.current?.focus();
				}
			}}
			onBlur={(event) => {
				if (!event.currentTarget.contains(event.relatedTarget)) setOpen(false);
			}}
		>
			<div className="pointer-events-auto flex max-h-full flex-col items-center overflow-y-auto rounded-lg bg-bg/85">
				<button
					type="button"
					aria-label={`Previous ${noun}`}
					className="toolbar-button"
					disabled={!index}
					onClick={() => select(boards[index - 1])}
				>
					<ChevronUp size={15} />
				</button>
				<button
					type="button"
					ref={close}
					aria-label={`Show ${noun} thumbnails`}
					aria-expanded={open}
					title={`${index + 1} / ${boards.length}`}
					className="flex w-8 flex-col items-center gap-1.5 rounded-md py-1.5 hover:bg-bg-hover"
					onPointerEnter={(event) => {
						if (event.pointerType === "mouse") setOpen(true);
					}}
					onClick={() => setOpen(true)}
				>
					{boards.slice(Math.max(0, index - 6), index + 7).map((board) => (
						<span
							key={board.path}
							className={`h-0.5 w-2 rounded-full ${current.path === board.path ? "bg-fg" : "bg-fg-dim/50"}`}
						/>
					))}
				</button>
				<button
					type="button"
					aria-label={`Next ${noun}`}
					className="toolbar-button"
					disabled={index >= boards.length - 1}
					onClick={() => select(boards[index + 1])}
				>
					<ChevronDown size={15} />
				</button>
			</div>
			{open && (
				<div className="pointer-events-auto absolute left-7 flex max-h-[95%] rounded-xl border border-border-strong bg-bg-elevated shadow-xl">
					<Thumbnails {...props} onChoose={select} />
				</div>
			)}
		</div>
	);
}

export type NotesDraft = { text: string; revision: string };
export function SpeakerNotes({
	board,
	draft,
	setDraft,
	onSave,
	onClose,
}: {
	draft?: NotesDraft;
	setDraft: (draft?: NotesDraft) => void;
	board: Board;
	onSave: (text: string, revision: string) => Promise<boolean>;
	onClose: () => void;
}) {
	const current = speakerNotes(board.content);

	const [saving, setSaving] = useState(false);
	const save = async () => {
		if (!draft || saving) return;
		setSaving(true);
		if (await onSave(draft.text, draft.revision)) setDraft(undefined);
		setSaving(false);
	};
	return (
		<section
			aria-label="Speaker notes"
			className="flex max-h-[32%] min-h-24 shrink-0 flex-col gap-1 border-t border-border bg-bg-surface p-2.5 @max-[300px]/design:min-h-18 @max-[300px]/design:p-1.5"
		>
			<div className="flex items-center gap-2 text-xs whitespace-nowrap text-fg-muted">
				<span className="mr-auto min-w-0 truncate">
					Speaker notes · {board.title}
				</span>
				{draft && (
					<>
						<button
							type="button"
							className="rounded px-2 py-1 hover:bg-bg-active"
							disabled={saving}
							onClick={() => setDraft(undefined)}
						>
							Discard
						</button>
						<button
							type="button"
							className="rounded bg-fg px-2 py-1 text-bg"
							disabled={saving}
							onClick={() => void save()}
						>
							Save notes
						</button>
					</>
				)}
				<button
					type="button"
					className="toolbar-button size-6!"
					disabled={saving}
					aria-label="Close speaker notes"
					onClick={onClose}
				>
					<X size={14} />
				</button>
			</div>
			<textarea
				aria-label="Speaker notes"
				placeholder="Add notes for this slide…"
				rows={3}
				className="min-h-0 w-full resize-none rounded-md bg-bg p-2 text-[13px] select-text"
				readOnly={saving}
				value={draft?.text ?? current}
				onChange={(event) =>
					setDraft(
						event.target.value === current
							? undefined
							: {
									text: event.target.value,
									revision: draft?.revision ?? board.revision,
								},
					)
				}
				onKeyDown={(event) => {
					if (
						(event.ctrlKey || event.metaKey) &&
						["s", "Enter"].includes(event.key)
					) {
						event.preventDefault();
						void save();
					}
				}}
			/>
		</section>
	);
}
