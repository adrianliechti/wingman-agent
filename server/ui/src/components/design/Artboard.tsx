import { type Ref, useImperativeHandle, useRef, useState } from "react";
import { DesignFrame, type DesignFrameHandle } from "./DesignFrame";
import type { Board } from "../../state/designFolder";
import {
	addToHead,
	annotate,
	type StyleChange,
} from "../../state/designSource";
import bridge from "./bridge.js?raw";

/** A rendered element as the page reports it, in artboard pixels. */
export interface PageElement {
	id: number;
	tag: string;
	/** The markup inside, when it holds nothing but text. */
	text: string;
	x: number;
	y: number;
	width: number;
	height: number;
	insetX: number;
	insetY: number;
	style: Record<string, string>;
}
type PageRequest =
	| { type: "at"; x: number; y: number }
	| { type: "get"; id: number }
	| { type: "style"; id: number; style: StyleChange };
export interface ArtboardHandle {
	request: (message: PageRequest) => Promise<PageElement | null>;
	setVariable: (name: string, value: string) => void;
	edit: (id: number) => void;
}

interface Frame {
	key: string;
	html: string;
	height?: number;
}

export interface PageLayout {
	height: number;
	problems: string[];
}

const pageFor = (content: string) =>
	addToHead(
		annotate(content),
		`<script data-origin="${location.origin}">${bridge}</script>`,
	);

export function Artboard({
	board,
	assets,
	fixedHeight,
	editing,
	onLayout,
	onText,
	ref,
}: {
	board: Board;
	assets: number;
	/** Slides keep the same dimensions on the canvas, in print and on screen. */
	fixedHeight?: boolean;
	editing: boolean;
	/** `loaded` is set the first time a new version reports. */
	onLayout: (layout: PageLayout, loaded: boolean) => void;
	onText: (id: number, text: string, changed: boolean) => void;
	ref: Ref<ArtboardHandle>;
}) {
	const key = `${board.version}:${assets}`;
	const [frames, setFrames] = useState<Frame[]>([]);
	// The previous page stays visible until the next one has loaded.
	// Let a text edit finish in the document it started in. Its save checks
	// that version, then the latest document can safely replace the frame.
	if (!editing && frames.at(-1)?.key !== key)
		setFrames([...frames.slice(-1), { key, html: pageFor(board.content) }]);

	const frame = useRef<DesignFrameHandle>(null);
	const replies = useRef(new Map<number, (e: PageElement | null) => void>());
	const nextRequest = useRef(1);
	const current = frames.at(-1);
	const receive = ({ data }: MessageEvent, problems: string[]) => {
		if (!current) return;
		switch (data.type) {
			case "layout": {
				if (!Array.isArray(data.problems)) return;
				const height = fixedHeight
					? board.height
					: Math.min(Number(data.height) || 0, 20_000);
				const loaded = current.height === undefined;
				setFrames([{ ...current, height }]);
				onLayout(
					{ height, problems: [...problems, ...data.problems.map(String)] },
					loaded,
				);
				break;
			}
			case "element":
				replies.current.get(data.request)?.(data.element ?? null);
				break;
			case "text":
				onText(Number(data.id), String(data.text), data.changed === true);
				break;
		}
	};

	useImperativeHandle(ref, () => {
		const post = (message: object) => frame.current?.post(message) ?? false;
		return {
			request: (message) =>
				new Promise((resolve) => {
					const request = nextRequest.current++;
					const finish = (element: PageElement | null) => {
						window.clearTimeout(timer);
						replies.current.delete(request);
						resolve(element);
					};
					const timer = window.setTimeout(finish, 1000, null);
					replies.current.set(request, finish);
					if (!post({ ...message, request })) finish(null);
				}),
			setVariable: (name, value) => post({ type: "variable", name, value }),
			edit: (id) => {
				frame.current?.focus();
				post({ type: "edit", id });
			},
		};
	}, []);

	return frames.map((item, index) => (
		<DesignFrame
			key={item.key}
			ref={item === current ? frame : undefined}
			onMessage={item === current ? receive : undefined}
			path={board.path}
			html={item.html}
			title={board.title}
			tabIndex={-1}
			className="absolute top-0 left-0 border-0 bg-white outline-none! shadow-[0_0_0_calc(1px/var(--canvas-zoom))_var(--color-border-strong)]"
			style={{
				colorScheme: "light",
				width: board.width,
				height: Math.max(board.height, item.height ?? 0),
				pointerEvents: editing ? "auto" : "none",
				visibility:
					index > 0 && item.height === undefined ? "hidden" : "visible",
			}}
		/>
	));
}
