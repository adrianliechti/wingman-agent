import { ArrowLeft, ChevronLeft, ChevronRight, Expand } from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { designPreviewURL } from "../../api/files";
import type { Board } from "../../state/designFolder";
import { addToHead } from "../../state/designSource";
import { Choice } from "./controls";

/** Passes on the keys that turn pages, after a click moved the focus. */
const forwardKeys = `<script data-origin="${location.origin}">{const{origin}=document.currentScript.dataset;addEventListener("keydown",(event)=>{if(!event.defaultPrevented&&!event.target.closest("input,textarea,select,[contenteditable]"))parent.postMessage({type:"key",key:event.key},origin)})}</script>`;

/** Shows one artboard as a working page, without editing. */
export function Presenter({
	boards,
	path,
	assets,
	onPath,
	onClose,
}: {
	boards: Board[];
	path: string;
	assets: number;
	onPath: (path: string) => void;
	onClose: () => void;
}) {
	const stage = useRef<HTMLDivElement>(null);
	const page = useRef<HTMLIFrameElement>(null);
	const [size, setSize] = useState({ width: 0, height: 0 });
	const [view, setView] = useState("fit");
	useEffect(() => {
		const element = stage.current!;
		const observer = new ResizeObserver(() =>
			setSize({ width: element.clientWidth, height: element.clientHeight }),
		);
		observer.observe(element);
		return () => observer.disconnect();
	}, []);
	// The page that had the focus is gone once another one is shown.
	useEffect(() => stage.current?.focus(), [path]);
	const index = Math.max(
		0,
		boards.findIndex((board) => board.path === path),
	);
	const board = boards[index];
	const show = (next: number) => {
		if (boards[next]) onPath(boards[next].path);
	};
	const press = (key: string) => {
		if (key === "ArrowRight" || key === "PageDown") show(index + 1);
		if (key === "ArrowLeft" || key === "PageUp") show(index - 1);
		if (key === "Escape") onClose();
	};
	const receive = useEffectEvent(({ source, origin, data }: MessageEvent) => {
		const target = page.current?.contentWindow;
		if (!target || source !== target || !board) return;
		if (data?.type === "load")
			target.postMessage(
				{ html: addToHead(board.content, forwardKeys) },
				origin,
			);
		if (data?.type === "key") press(String(data.key));
	});
	useEffect(() => {
		const listen = (event: MessageEvent) => receive(event);
		window.addEventListener("message", listen);
		return () => window.removeEventListener("message", listen);
	}, []);
	if (!board) return null;
	const scale = Math.min(size.width / board.width, size.height / board.height);
	return (
		<div
			className="flex h-full flex-col"
			onKeyDown={(event) => press(event.key)}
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
				<span className="min-w-0 flex-1 truncate">{board.title}</span>
				{boards.length > 1 && (
					<>
						<button
							type="button"
							className="toolbar-button"
							title="Previous artboard"
							aria-label="Previous artboard"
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
							title="Next artboard"
							aria-label="Next artboard"
							disabled={index === boards.length - 1}
							onClick={() => show(index + 1)}
						>
							<ChevronRight size={16} />
						</button>
					</>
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
					onClick={() => void stage.current?.requestFullscreen()}
				>
					<Expand size={15} />
				</button>
			</div>
			<div
				ref={stage}
				tabIndex={-1}
				className="relative flex min-h-0 flex-1 items-center justify-center overflow-hidden bg-bg outline-none!"
			>
				<iframe
					key={`${board.path}:${board.version}:${assets}`}
					ref={page}
					src={designPreviewURL(board.path)}
					title={board.title}
					sandbox="allow-scripts allow-same-origin"
					referrerPolicy="no-referrer"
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
		</div>
	);
}
