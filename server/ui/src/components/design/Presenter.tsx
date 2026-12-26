import { ArrowLeft, ChevronLeft, ChevronRight, Expand } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { workspaceFilePreviewURL } from "../../api/files";
import type { Board } from "../../state/designFolder";
import { Choice } from "./controls";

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
	const [size, setSize] = useState({ width: 0, height: 0 });
	const [view, setView] = useState("fit");
	useEffect(() => {
		const element = stage.current!;
		const observer = new ResizeObserver(() =>
			setSize({ width: element.clientWidth, height: element.clientHeight }),
		);
		observer.observe(element);
		element.focus();
		return () => observer.disconnect();
	}, []);
	const index = Math.max(
		0,
		boards.findIndex((board) => board.path === path),
	);
	const board = boards[index];
	if (!board) return null;
	const show = (next: number) => {
		if (boards[next]) onPath(boards[next].path);
	};
	const scale = Math.min(size.width / board.width, size.height / board.height);
	return (
		<div
			className="flex h-full flex-col"
			onKeyDown={(event) => {
				if (event.key === "ArrowRight") show(index + 1);
				if (event.key === "ArrowLeft") show(index - 1);
				if (event.key === "Escape") onClose();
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
				className="relative flex min-h-0 flex-1 items-center justify-center overflow-hidden bg-bg"
			>
				<iframe
					key={`${board.path}:${board.version}:${assets}`}
					src={workspaceFilePreviewURL(board.path)}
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
