import {
	type Ref,
	useEffect,
	useImperativeHandle,
	useRef,
	useState,
} from "react";
import { designPreviewURL } from "../../api/files";
import type { PlacedBoard } from "../../state/designFolder";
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
	editing,
	onLayout,
	onText,
	ref,
}: {
	board: PlacedBoard;
	assets: number;
	editing: boolean;
	/** `loaded` is set the first time a new version reports. */
	onLayout: (layout: PageLayout, loaded: boolean) => void;
	onText: (id: number, text: string, changed: boolean) => void;
	ref: Ref<ArtboardHandle>;
}) {
	const key = `${board.version}:${assets}`;
	const [frames, setFrames] = useState<Frame[]>([]);
	// The previous page stays visible until the next one has loaded.
	if (frames.at(-1)?.key !== key)
		setFrames([...frames.slice(-1), { key, html: pageFor(board.content) }]);

	const windows = useRef(new Map<string, HTMLIFrameElement>());
	const target = useRef<{ key: string; origin: string } | null>(null);
	const replies = useRef(new Map<number, (e: PageElement | null) => void>());
	const nextRequest = useRef(1);

	useEffect(() => {
		const receive = ({ source, origin, data }: MessageEvent) => {
			const frame = frames.find(
				({ key }) => windows.current.get(key)?.contentWindow === source,
			);
			if (!frame || !source || !data) return;
			switch (data.type) {
				case "load":
					(source as Window).postMessage({ html: frame.html }, origin);
					break;
				case "layout": {
					const height = Math.min(Number(data.height) || 0, 20_000);
					const loaded = target.current?.key !== frame.key;
					target.current = { key: frame.key, origin };
					setFrames((current) =>
						current
							.slice(current.findIndex(({ key }) => key === frame.key))
							.map((item) =>
								item.key === frame.key ? { ...item, height } : item,
							),
					);
					onLayout({ height, problems: data.problems.map(String) }, loaded);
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
		window.addEventListener("message", receive);
		return () => window.removeEventListener("message", receive);
	}, [frames, onLayout, onText]);

	useImperativeHandle(ref, () => {
		const post = (message: object) => {
			const to = target.current;
			const page = to && windows.current.get(to.key)?.contentWindow;
			if (page) page.postMessage(message, to.origin);
			return !!page;
		};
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
				windows.current.get(target.current?.key ?? "")?.focus();
				post({ type: "edit", id });
			},
		};
	}, []);

	return frames.map((frame, index) => (
		<iframe
			key={frame.key}
			ref={(element) => {
				if (element) windows.current.set(frame.key, element);
				return () => void windows.current.delete(frame.key);
			}}
			src={designPreviewURL(board.path)}
			title={board.title}
			sandbox="allow-scripts allow-same-origin"
			referrerPolicy="no-referrer"
			tabIndex={-1}
			className="absolute top-0 left-0 border-0 bg-white outline-none! shadow-[0_0_0_calc(1px/var(--canvas-zoom))_var(--color-border-strong)]"
			style={{
				colorScheme: "light",
				width: board.width,
				height: Math.max(board.height, frame.height ?? 0),
				pointerEvents: editing ? "auto" : "none",
				visibility:
					index > 0 && frame.height === undefined ? "hidden" : "visible",
			}}
		/>
	));
}
