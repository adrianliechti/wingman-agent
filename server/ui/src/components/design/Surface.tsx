import {
	type PointerEvent as ReactPointerEvent,
	type Ref,
	useRef,
	useState,
} from "react";
import type { PlacedBoard } from "../../state/designFolder";
import { movedBy, type StyleChange } from "../../state/designSource";
import type { ArtboardHandle, PageElement } from "./Artboard";

export type Tool = "select" | "hand" | "comment" | "text" | "rectangle";
type Axis = "x" | "y" | "both";
interface Point {
	x: number;
	y: number;
}
interface Box extends Point {
	width: number;
	height: number;
}
interface Drag extends Point {
	kind: "move" | "resize" | "draw";
	axis?: Axis;
	element?: PageElement;
	moved: boolean;
}

/** Inline boxes ignore size and translation. */
const adjustable = ({ style, tag }: PageElement) =>
	tag !== "body" && !/^(inline|contents)$/.test(style.display);

const handles: { axis: Axis; className: string }[] = [
	{
		axis: "x",
		className: "top-1/2 left-full -translate-1/2 cursor-ew-resize",
	},
	{
		axis: "y",
		className: "top-full left-1/2 -translate-1/2 cursor-ns-resize",
	},
	{
		axis: "both",
		className: "top-full left-full -translate-1/2 cursor-nwse-resize",
	},
];

/** Takes the pointer in place of the page, which stays inert while editing. */
export function Surface({
	board,
	height,
	tool,
	page,
	selected,
	selectionRef,
	onSelect,
	onEditText,
	onStyle,
	onInsert,
}: {
	board: PlacedBoard;
	height: number;
	tool: Tool;
	page: () => ArtboardHandle | undefined;
	selected?: PageElement;
	selectionRef: Ref<HTMLDivElement>;
	onSelect: (element: PageElement | null) => void;
	onEditText: (element: PageElement) => void;
	onStyle: (style: StyleChange) => void;
	onInsert: (box: Box, sized: boolean) => void;
}) {
	const root = useRef<HTMLDivElement>(null);
	const drag = useRef<Drag | null>(null);
	const hovering = useRef(false);
	const [hovered, setHovered] = useState<PageElement | null>(null);
	const [drawn, setDrawn] = useState<Box | null>(null);

	const locate = (event: { clientX: number; clientY: number }) => {
		const rect = root.current!.getBoundingClientRect();
		const scale = rect.width / board.width;
		return {
			x: (event.clientX - rect.left) / scale,
			y: (event.clientY - rect.top) / scale,
			scale,
		};
	};
	const pick = async ({ x, y }: Point) =>
		(await page()?.request({ type: "at", x, y })) ?? null;

	const begin = (event: ReactPointerEvent, next: Omit<Drag, "moved">) => {
		drag.current = { ...next, moved: false };
		root.current!.setPointerCapture(event.pointerId);
	};
	const down = async (event: ReactPointerEvent) => {
		if (event.button !== 0) return;
		const point = locate(event);
		if (tool === "text")
			return onInsert({ ...point, width: 0, height: 0 }, false);
		if (tool === "rectangle") return begin(event, { ...point, kind: "draw" });
		const inside =
			selected &&
			point.x >= selected.x &&
			point.y >= selected.y &&
			point.x <= selected.x + selected.width &&
			point.y <= selected.y + selected.height;
		if (tool === "select" && inside && adjustable(selected))
			return begin(event, { ...point, kind: "move", element: selected });
		// A key pressed before the page answers must not act on the old element.
		onSelect(null);
		onSelect(await pick(point));
	};
	const move = async (event: ReactPointerEvent) => {
		const point = locate(event);
		const active = drag.current;
		if (!active) {
			if (hovering.current || (tool !== "select" && tool !== "comment")) return;
			hovering.current = true;
			setHovered(await pick(point));
			hovering.current = false;
			return;
		}
		const [dx, dy] = [point.x - active.x, point.y - active.y];
		if (!active.moved && Math.hypot(dx, dy) * point.scale < 4) return;
		active.moved = true;
		setHovered(null);
		if (active.kind === "draw")
			setDrawn({
				x: Math.min(active.x, point.x),
				y: Math.min(active.y, point.y),
				width: Math.abs(dx),
				height: Math.abs(dy),
			});
		else if (active.kind === "move")
			onStyle(movedBy(active.element!.style, dx, dy));
		else {
			const { width, height, insetX, insetY } = active.element!;
			const size = (value: number) => `${Math.max(1, Math.round(value))}px`;
			onStyle({
				...(active.axis !== "y" && { width: size(width + dx - insetX) }),
				...(active.axis !== "x" && { height: size(height + dy - insetY) }),
			});
		}
	};
	const up = async (event: ReactPointerEvent) => {
		const active = drag.current;
		drag.current = null;
		if (!active) return;
		if (active.kind === "draw") {
			setDrawn(null);
			onInsert(
				drawn ?? { x: active.x, y: active.y, width: 160, height: 120 },
				true,
			);
		} else if (active.kind === "move" && !active.moved)
			onSelect(await pick(locate(event)));
	};

	const outline = (box: Box) => ({
		left: box.x,
		top: box.y,
		width: box.width,
		height: box.height,
		outlineWidth: "calc(1.5px / var(--canvas-zoom))",
	});
	return (
		<div
			ref={root}
			data-design-surface={board.name}
			className="absolute top-0 left-0 touch-none"
			style={{
				width: board.width,
				height,
				cursor: tool === "select" ? "default" : "crosshair",
			}}
			onPointerDown={(event) => void down(event)}
			onPointerMove={(event) => void move(event)}
			onPointerUp={(event) => void up(event)}
			onPointerCancel={() => {
				drag.current = null;
				setDrawn(null);
			}}
			onPointerLeave={() => setHovered(null)}
			onDoubleClick={async (event) => {
				if (tool !== "select") return;
				const element = await pick(locate(event));
				if (element?.text) onEditText(element);
			}}
		>
			{hovered && hovered.id !== selected?.id && (
				<div
					className="pointer-events-none absolute outline outline-info/60"
					style={outline(hovered)}
				/>
			)}
			{drawn && (
				<div
					className="pointer-events-none absolute bg-info/20 outline outline-info"
					style={outline(drawn)}
				/>
			)}
			{selected && (
				<div
					ref={selectionRef}
					data-design-selection={selected.tag}
					className="pointer-events-none absolute outline outline-info"
					style={outline(selected)}
				>
					{tool === "select" &&
						adjustable(selected) &&
						handles.map(({ axis, className }) => (
							<div
								key={axis}
								data-design-handle={axis}
								className={`pointer-events-auto absolute border-info bg-white ${className}`}
								style={{
									width: "calc(9px / var(--canvas-zoom))",
									height: "calc(9px / var(--canvas-zoom))",
									borderWidth: "calc(1.5px / var(--canvas-zoom))",
									borderRadius: "calc(2px / var(--canvas-zoom))",
								}}
								onPointerDown={(event) => {
									event.stopPropagation();
									if (event.button !== 0) return;
									begin(event, {
										...locate(event),
										kind: "resize",
										axis,
										element: selected,
									});
								}}
							/>
						))}
				</div>
			)}
		</div>
	);
}
