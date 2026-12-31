import {
	ArrowLeft,
	ChevronLeft,
	ChevronRight,
	Expand,
	Minimize,
	Monitor,
	StickyNote,
} from "lucide-react";
import {
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
	type ReactNode,
} from "react";
import { useAudience } from "./useAudience";
import { DesignFrame } from "./DesignFrame";
import type { Board } from "../../state/designFolder";
import {
	addToHead,
	setSpeakerNotes,
	speakerNotes,
} from "../../state/designSource";
import { Choice } from "./controls";

/** Passes on the keys that turn pages, after a click moved the focus. */
const forwardKeys = `<script data-origin="${location.origin}">{const{origin}=document.currentScript.dataset;addEventListener("keydown",(event)=>{if(!event.defaultPrevented&&!event.target.closest("input,textarea,select,[contenteditable]"))parent.postMessage({type:"key",key:event.key},origin)})}</script>`;

/** Shows one artboard as a working page, without editing. */
export function Presenter({
	slides,
	audience,
	fullScreen,
	showNotes,
	onNotesChange,
	boards,
	path,
	assets,
	onPath,
	onClose,
}: {
	slides: boolean;
	audience?: string;
	fullScreen?: boolean;
	showNotes: boolean;
	onNotesChange: (value: boolean) => void;
	boards: Board[];
	path: string;
	assets: number;
	onPath: (path: string) => void;
	onClose: () => void;
}) {
	const [expanded, setExpanded] = useState(!!fullScreen);
	const stage = useRef<HTMLDivElement>(null);
	const [size, setSize] = useState({ width: 0, height: 0 });
	const [view, setView] = useState("fit");
	useEffect(() => {
		const element = stage.current!;
		const observer = new ResizeObserver(() =>
			setSize({ width: element.clientWidth, height: element.clientHeight }),
		);
		observer.observe(element);
		return () => observer.disconnect();
	}, [expanded]);
	// The page that had the focus is gone once another one is shown.
	useEffect(() => stage.current?.focus(), [path, expanded]);
	const index = Math.max(
		0,
		boards.findIndex((board) => board.path === path),
	);
	const board = boards[index];
	const show = (next: number) => {
		if (boards[next]) onPath(boards[next].path);
	};
	const press = (key: string) => {
		if (key === "ArrowRight" || key === "PageDown" || key === " ")
			show(index + 1);
		if (key === "ArrowLeft" || key === "PageUp") show(index - 1);
		if (key === "Home") show(0);
		if (key === "End") show(boards.length - 1);
		if (key === "Escape") {
			if (expanded) setExpanded(false);
			else onClose();
		}
	};
	useAudience(audience, board, assets, press);
	if (!board) return null;
	const noun = slides ? "slide" : "artboard";
	const scale = Math.min(size.width / board.width, size.height / board.height);
	const screen = (
		<div
			ref={stage}
			tabIndex={-1}
			className="relative flex min-h-0 flex-1 items-center justify-center overflow-hidden bg-bg outline-none!"
		>
			<DesignFrame
				key={`${board.path}:${board.version}:${assets}`}
				path={board.path}
				html={addToHead(setSpeakerNotes(board.content, ""), forwardKeys)}
				onMessage={({ data }) => {
					if (data.type === "key") press(String(data.key));
				}}
				title={board.title}
				className="shrink-0 border-0 bg-white"
				style={{
					colorScheme: "light",
					...(view === "fill"
						? { width: "100%", height: "100%" }
						: {
								width: board.width,
								height: board.height,
								transform: `scale(${scale})`,
							}),
				}}
			/>
		</div>
	);
	if (expanded)
		return (
			<FullScreen onKey={press} onExit={() => setExpanded(false)}>
				{screen}
			</FullScreen>
		);
	return (
		<div
			data-presenter
			className="@container/presenter flex h-full flex-col"
			onClick={(event) => {
				// A pointer click on a button leaves focus on the document in WebKit.
				if (event.detail && document.activeElement === document.body)
					stage.current?.focus({ preventScroll: true });
			}}
			onKeyDown={(event) => {
				if (event.key === " " && (event.target as Element).closest("button"))
					return;
				if (!event.ctrlKey && !event.metaKey && !event.altKey) press(event.key);
			}}
		>
			<div className="view-toolbar">
				<button
					type="button"
					className="toolbar-button"
					title="Back to the canvas"
					aria-label="Back to the canvas"
					onClick={onClose}
				>
					<ArrowLeft size={16} />
				</button>
				<span data-presentation-title className="min-w-0 flex-1 truncate">
					{board.title}
				</span>
				{audience && (
					<span title="Presenting in a separate window">
						<Monitor size={15} />
					</span>
				)}
				{boards.length > 1 && (
					<>
						<button
							type="button"
							className="toolbar-button"
							title={`Previous ${noun}`}
							aria-label={`Previous ${noun}`}
							disabled={index === 0}
							onClick={() => show(index - 1)}
						>
							<ChevronLeft size={16} />
						</button>
						<span className="text-fg-dim tabular-nums">
							{index + 1} / {boards.length}
						</span>
						<button
							type="button"
							className="toolbar-button"
							title={`Next ${noun}`}
							aria-label={`Next ${noun}`}
							disabled={index === boards.length - 1}
							onClick={() => show(index + 1)}
						>
							<ChevronRight size={16} />
						</button>
					</>
				)}
				{slides && (
					<button
						type="button"
						aria-pressed={showNotes}
						className="toolbar-button"
						title="Speaker notes"
						aria-label="Speaker notes"
						onClick={() => onNotesChange(!showNotes)}
					>
						<StickyNote size={15} />
					</button>
				)}
				<Choice
					label="Page width"
					value={view}
					options={[
						{ value: "fill", label: "Fill", title: "Fill the pane" },
						{ value: "fit", label: "Fit", title: "Fit the artboard" },
					]}
					onChange={setView}
				/>
				<button
					type="button"
					className="toolbar-button"
					title="Full screen"
					aria-label="Full screen"
					onClick={() => setExpanded(true)}
				>
					<Expand size={15} />
				</button>
			</div>
			{screen}
			{slides && showNotes && (
				<aside
					aria-label="Speaker notes"
					className="max-h-[32%] overflow-y-auto border-t border-border bg-bg-surface p-4 text-sm whitespace-pre-wrap select-text"
				>
					{speakerNotes(board.content) || (
						<span className="text-fg-dim">No notes on this slide</span>
					)}
				</aside>
			)}
		</div>
	);
}

/** A modal stage still fills the native window if its web view has no
 * Fullscreen API. Keep the controls and private notes outside the stage. */
function FullScreen({
	children,
	onKey,
	onExit,
}: {
	children: ReactNode;
	onKey: (key: string) => void;
	onExit: () => void;
}) {
	const dialog = useRef<HTMLDialogElement>(null);
	useLayoutEffect(() => {
		const modal = dialog.current!;
		modal.showModal();
		const screen = modal.firstElementChild!;
		if (document.fullscreenEnabled)
			void screen.requestFullscreen().catch(() => {});
		return () => modal.close();
	}, []);
	useEffect(() => {
		const change = () => {
			if (!document.fullscreenElement) onExit();
		};
		document.addEventListener("fullscreenchange", change);
		return () => document.removeEventListener("fullscreenchange", change);
	}, [onExit]);
	return (
		<dialog
			ref={dialog}
			aria-label="Slide show"
			aria-modal="true"
			className="fixed inset-0 m-0 h-dvh max-h-none w-screen max-w-none border-0 bg-bg p-0 text-fg"
			onKeyDown={(event) => {
				if (
					event.key !== "Escape" &&
					!(event.key === " " && (event.target as Element).closest("button"))
				)
					onKey(event.key);
			}}
			onCancel={(event) => {
				event.preventDefault();
				onExit();
			}}
		>
			<div className="relative flex h-full flex-col">
				{children}
				<button
					type="button"
					aria-label="Exit slide show"
					title="Exit slide show (Esc)"
					onClick={onExit}
					className="toolbar-button absolute bottom-3 right-3 bg-bg/80 opacity-0 transition-opacity hover:opacity-100 focus-visible:opacity-100"
				>
					<Minimize size={16} />
				</button>
			</div>
		</dialog>
	);
}
