import { useQuery } from "@tanstack/react-query";
import {
	ChevronLeft,
	ChevronRight,
	Loader2,
	Minus,
	Plus,
	Scaling,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";

import { fetchJSON, workspaceURL } from "../api/http";
import type { FileContent } from "../types/protocol";

type Size = { width: number; height: number };
type Manifest = { pages: Size[]; sheets?: string[]; tileSize: number };
type Position = { page: number; x: number; y: number };
type Tile = Size &
	Position & {
		image: string;
		text?: { x: number; y: number; w: number; h: number; value: string }[];
	};
const tileKey = ({ page, x, y }: Position) => [page, x, y].join("/");

export function PreviewStatus({ error }: { error?: string }) {
	return (
		<div className="flex h-full items-center justify-center p-6 text-center text-[12px] text-fg-muted">
			{error ? (
				<span role="status">{error}</span>
			) : (
				<Loader2
					size={16}
					className="animate-spin"
					aria-label="Loading preview"
				/>
			)}
		</div>
	);
}

// A file tab has its own Scout page. Keep the document on the host and ask
// for just the tiles in view, including when panning across a large sheet.
export function DocumentPreview({ file }: { file: FileContent }) {
	const { path, blob } = file;
	const socket = useRef<WebSocket | null>(null);
	const busy = useRef(false);
	const wanted = useRef(new Set<string>());
	const scroll = useRef<HTMLDivElement>(null);
	const [doc, setDoc] = useState<Manifest>();
	const [tiles, setTiles] = useState<Map<string, Tile>>(new Map());
	const [error, setError] = useState("");
	const [page, setPage] = useState(0);
	const [zoom, setZoom] = useState<number>();
	const [view, setView] = useState({ x: 0, y: 0, width: 0, height: 0 });
	useEffect(() => {
		const params = new URLSearchParams({ path });
		if (blob) params.set("upload", "1");
		const url = new URL(
			workspaceURL("/api/workspace/document?" + params),
			location.href,
		);
		url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
		const ws = new WebSocket(url);
		socket.current = ws;
		ws.onopen = () => {
			if (blob) ws.send(blob);
		};
		ws.onmessage = (event) => {
			const msg: Manifest | Tile | { error: string } = JSON.parse(event.data);
			busy.current = false;
			if ("error" in msg) setError(msg.error);
			else if ("pages" in msg) setDoc(msg);
			else {
				setDoc((d) => {
					if (!d) return d;
					const { width, height } = msg;
					if (
						d.pages[msg.page].width === width &&
						d.pages[msg.page].height === height
					)
						return d;
					return { ...d, pages: d.pages.with(msg.page, { width, height }) };
				});
				const keep = wanted.current;
				setTiles((previous) => {
					const next = new Map(previous);
					if (next.size > keep.size + 6) {
						for (const key of next.keys()) if (!keep.has(key)) next.delete(key);
					}
					return next.set(tileKey(msg), msg);
				});
			}
		};
		ws.onclose = () =>
			setError(
				(e) => e || "The document preview closed. Reopen the file to retry.",
			);
		return () => {
			ws.onclose = ws.onmessage = ws.onopen = null;
			ws.close();
			socket.current = null;
			busy.current = false;
		};
	}, [path, blob]);

	const ready = !!doc && !error;
	useEffect(() => {
		const el = scroll.current;
		if (!el || !ready) return;
		const measure = () =>
			setView({
				x: el.scrollLeft,
				y: el.scrollTop,
				width: el.clientWidth,
				height: el.clientHeight,
			});
		const resize = new ResizeObserver(measure);
		resize.observe(el);
		el.addEventListener("scroll", measure);
		return () => {
			resize.disconnect();
			el.removeEventListener("scroll", measure);
		};
	}, [ready]);

	const size = doc?.pages[page];
	const slide = /\.(ppt|pps|pot)[xm]$/i.test(path);
	const fit =
		size && !doc?.sheets
			? Math.min(
					1,
					(view.width - 32) / size.width,
					slide ? (view.height - 32) / size.height : 1,
				)
			: 1;
	const scale = zoom ?? Math.max(0.1, fit);
	const visible = useMemo(() => {
		const positions: Position[] = [];
		if (size && doc && view.width && view.height) {
			const step = doc.tileSize;
			const first = (n: number) =>
				Math.floor(Math.max(0, n - 16) / scale / step) * step;
			for (
				let y = first(view.y);
				y < Math.min(size.height, (view.y + view.height) / scale);
				y += step
			) {
				for (
					let x = first(view.x);
					x < Math.min(size.width, (view.x + view.width) / scale);
					x += step
				) {
					positions.push({ page, x, y });
				}
			}
		}
		return positions;
	}, [doc, view, size, page, scale]);
	// A single in-flight tile lets a fast scroll discard stale requests.
	useEffect(() => {
		wanted.current = new Set(visible.map(tileKey));
		const ws = socket.current;
		if (!ws || ws.readyState !== WebSocket.OPEN || busy.current || error)
			return;
		const request = visible.find((p) => !tiles.has(tileKey(p)));
		if (request) {
			busy.current = true;
			ws.send(JSON.stringify(request));
		}
	}, [visible, tiles, error]);

	if (error || !doc || !size) return <PreviewStatus error={error} />;
	const go = (index: number) => {
		scroll.current?.scrollTo(0, 0);
		setPage(Math.min(doc.pages.length - 1, Math.max(0, index)));
	};
	const noun = doc.sheets ? "sheet" : slide ? "slide" : "page";
	const button =
		"rounded p-1 text-fg-muted hover:bg-bg-hover hover:text-fg disabled:opacity-30";
	return (
		<section
			aria-label={`Preview of ${path}`}
			data-document-preview
			className="flex h-full min-h-0 flex-col"
		>
			<div className="flex shrink-0 flex-wrap items-center justify-center gap-1 border-b border-border-subtle bg-bg-surface px-2 py-1 text-[12px] tabular-nums">
				<button
					className={button}
					aria-label={`Previous ${noun}`}
					disabled={!page}
					onClick={() => go(page - 1)}
				>
					<ChevronLeft size={15} />
				</button>
				{doc.sheets ? (
					<select
						className="max-w-48 truncate rounded bg-bg px-1 py-0.5"
						aria-label="Sheet"
						value={page}
						onChange={(e) => go(Number(e.target.value))}
					>
						{doc.pages.map((_, i) => (
							<option key={i} value={i}>
								{doc.sheets?.[i] || `Sheet ${i + 1}`}
							</option>
						))}
					</select>
				) : (
					<form
						className="flex items-center gap-1"
						onSubmit={(e) => {
							e.preventDefault();
							const n = Number(new FormData(e.currentTarget).get("page"));
							if (Number.isInteger(n) && n >= 1 && n <= doc.pages.length)
								go(n - 1);
						}}
					>
						<input
							key={page}
							name="page"
							aria-label={slide ? "Slide" : "Page"}
							inputMode="numeric"
							defaultValue={page + 1}
							onBlur={(e) => {
								const n = Number(e.target.value);
								if (Number.isInteger(n) && n >= 1 && n <= doc.pages.length)
									go(n - 1);
								else e.target.value = String(page + 1);
							}}
							className="w-12 rounded border border-border-subtle bg-bg px-1 py-0.5 text-center"
						/>
						<span className="text-fg-muted">/ {doc.pages.length}</span>
					</form>
				)}
				<button
					className={button}
					aria-label={`Next ${noun}`}
					disabled={page === doc.pages.length - 1}
					onClick={() => go(page + 1)}
				>
					<ChevronRight size={15} />
				</button>
				<span className="mx-1 h-4 w-px bg-border" />
				<button
					className={button}
					aria-label="Zoom out"
					disabled={scale <= 0.25}
					onClick={() => setZoom(Math.max(0.25, scale / 1.25))}
				>
					<Minus size={14} />
				</button>
				<button
					className="w-11 rounded py-0.5 hover:bg-bg-hover"
					title="Actual size"
					onClick={() => setZoom(1)}
				>
					{Math.round(scale * 100)}%
				</button>
				<button
					className={button}
					aria-label="Zoom in"
					disabled={scale >= 3}
					onClick={() => setZoom(Math.min(3, scale * 1.25))}
				>
					<Plus size={14} />
				</button>
				<button
					className={button}
					title={doc.sheets ? "Reset zoom" : "Fit page"}
					onClick={() => setZoom(undefined)}
				>
					<Scaling size={14} />
				</button>
			</div>
			<div
				ref={scroll}
				tabIndex={0}
				className="min-h-0 flex-1 overflow-auto bg-black/10 p-4"
				onKeyDown={(e) => {
					if (
						e.key === "ArrowRight" &&
						!doc.sheets &&
						e.currentTarget.scrollWidth === e.currentTarget.clientWidth
					)
						go(page + 1);
					if (
						e.key === "ArrowLeft" &&
						!doc.sheets &&
						e.currentTarget.scrollWidth === e.currentTarget.clientWidth
					)
						go(page - 1);
				}}
			>
				<div
					className="relative mx-auto overflow-hidden bg-white shadow-md"
					style={{ width: size.width * scale, height: size.height * scale }}
				>
					{visible.map((pos) => {
						const key = tileKey(pos);
						const tile = tiles.get(key);
						const w = Math.min(doc.tileSize, size.width - pos.x),
							h = Math.min(doc.tileSize, size.height - pos.y);
						return (
							<div
								key={key}
								className="absolute grid place-items-center"
								style={{
									left: pos.x * scale,
									top: pos.y * scale,
									width: w * scale,
									height: h * scale,
								}}
							>
								{tile ? (
									<>
										<img
											className="absolute inset-0 h-full w-full select-none"
											alt=""
											draggable={false}
											src={"data:image/png;base64," + tile.image}
										/>
										<svg
											viewBox={`0 0 ${w} ${h}`}
											className="absolute inset-0 h-full w-full cursor-text select-text"
											fill="transparent"
										>
											{tile.text?.map((t, i) => (
												<text
													key={i}
													x={t.x}
													y={t.y + t.h * 0.84}
													fontSize={t.h * 0.9}
													textLength={t.w}
													lengthAdjust="spacingAndGlyphs"
												>
													{t.value}
												</text>
											))}
										</svg>
									</>
								) : (
									<Loader2
										size={18}
										className="animate-spin text-neutral-400"
										aria-label="Loading page"
									/>
								)}
							</div>
						);
					})}
				</div>
			</div>
		</section>
	);
}

export function ExtractedPreview({ file }: { file: FileContent }) {
	const query = useQuery({
		queryKey: ["extracted-document", file.path, file.revision],
		queryFn: ({ signal }) =>
			fetchJSON<{ text: string; truncated: boolean }>(
				"/api/workspace/extract?" + new URLSearchParams({ path: file.path }),
				{
					method: file.blob ? "POST" : "GET",
					body: file.blob,
					signal,
				},
			),
		gcTime: 0,
		retry: false,
	});
	if (!query.data) return <PreviewStatus error={query.error?.message} />;
	return (
		<section className="flex h-full min-h-0 flex-col">
			<div className="border-b border-border-subtle px-4 py-2 text-[11px] text-fg-dim">
				Extracted text{query.data.truncated && " · First 2 MB"}
			</div>
			<pre className="min-h-0 flex-1 overflow-auto p-5 font-sans text-[13px] leading-relaxed whitespace-pre-wrap select-text">
				{query.data.text}
			</pre>
		</section>
	);
}
