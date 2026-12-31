import {
	ArrowLeft,
	ArrowRight,
	Eye,
	EyeOff,
	Globe,
	Loader2,
	RotateCw,
} from "lucide-react";
import {
	useEffect,
	useEffectEvent,
	useRef,
	useState,
	type KeyboardEvent,
	type MouseEvent,
	type WheelEvent,
} from "react";
import { workspaceURL } from "../api/http.ts";
import { chatPath } from "../state/workspaceClient.ts";
import { overlaysOpen, watchOverlays } from "../utils/nativeSurface.ts";
import { BrowserMenu, type BrowserSize } from "./BrowserMenu";
import { PanelEmptyState } from "./ui/EmptyState";

interface LocationInfo {
	url: string;
	title: string;
	back: boolean;
	forward: boolean;
	loading: boolean;
	/** The chat's agent can read the tab, and control it unless it is view only. */
	shared: boolean;
	native?: boolean;
	error?: string;
	failedUrl?: string;
}

function address(value: string) {
	const raw = value.trim();
	if (/^[a-z][\w+.-]*:\/\//i.test(raw)) return raw;
	const local = /^(localhost|\[::1\]|\d+\.\d+\.\d+\.\d+)([:/?#]|$)/i.test(raw);
	return (local ? "http://" : "https://") + raw;
}

function modifiers(e: MouseEvent | KeyboardEvent) {
	return (
		Number(e.altKey) +
		2 * Number(e.ctrlKey) +
		4 * Number(e.metaKey) +
		8 * Number(e.shiftKey)
	);
}

export function BrowserView({
	sessionId,
	viewOnly,
	onTitle,
}: {
	sessionId: string;
	viewOnly?: boolean;
	onTitle?: (title: string) => void;
}) {
	const [muted, setMuted] = useState(false);
	const handleTitle = useEffectEvent((title: string) =>
		onTitle?.(title.trim().slice(0, 120) || "Browser"),
	);
	const restoreSound = useEffectEvent(() => {
		if (muted) send({ type: "mute", muted: true });
	});
	const socket = useRef<WebSocket | null>(null);
	const [size, setSize] = useState<BrowserSize>();
	const fixed = useRef<BrowserSize | undefined>(undefined);
	const lastImage = useRef<Blob | undefined>(undefined);
	const [hasImage, setHasImage] = useState(false);
	const chooseSize = (next?: BrowserSize) => {
		fixed.current = next;
		setSize(next);
	};
	function saveScreenshot() {
		const photo = lastImage.current;
		if (!photo) return;
		const url = URL.createObjectURL(photo.slice(0, photo.size, "image/jpeg"));
		const link = document.createElement("a");
		link.href = url;
		link.download = "browser-screenshot.jpg";
		link.click();
		window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
	}
	const viewport = useRef<HTMLDivElement>(null);
	const image = useRef<HTMLImageElement>(null);
	const input = useRef<HTMLInputElement>(null);
	const [page, setPage] = useState<LocationInfo>();
	const [draft, setDraft] = useState<string>();
	const [disconnected, setDisconnected] = useState("");
	const [attempt, setAttempt] = useState(0);
	const [invalid, setInvalid] = useState("");

	function send(event: object) {
		const ws = socket.current;
		if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify(event));
	}

	useEffect(() => {
		const host = viewport.current!;
		const frame = image.current!;
		const path = window.shell
			? `/app/browser/${encodeURIComponent(sessionId)}`
			: `${chatPath(sessionId)}/browser`;
		const url = new URL(workspaceURL(path), location.href);
		const surface = !!window.shell;
		if (surface) {
			url.searchParams.set("surface", "1");
			const id = sessionStorage.getItem("wingman.window");
			if (id) url.searchParams.set("window", id);
		}
		url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
		const ws = new WebSocket(url);
		socket.current = ws;
		let src = "";
		let animation = 0;
		let previous = "";
		let checkOverlays = true;
		let covered = false;
		let releaseOverlays = () => {};
		const resize = () => {
			const width = host.clientWidth,
				height = host.clientHeight;
			const { left, top } = host.getBoundingClientRect();
			// Shell surfaces sit above the web view, including its dialogs.
			// Use inline frames while Wingman needs to draw over the page.
			if (surface && checkOverlays) {
				checkOverlays = false;
				covered = overlaysOpen();
			}
			const next = JSON.stringify(
				width && height && !document.hidden
					? {
							type: "resize",
							width: fixed.current?.width ?? width,
							height: fixed.current?.height ?? height,
							left,
							top,
							ratio: devicePixelRatio,
							// Use inline frames for emulation. Native surfaces occupy
							// their device-space rectangle and cannot be CSS scaled.
							covered: covered || !!fixed.current,
						}
					: { type: "hidden" },
			);
			if (next !== previous && ws.readyState === WebSocket.OPEN) {
				ws.send(next);
				previous = next;
			}
		};
		// A pane can move without resizing when it changes sides. Track the
		// window coordinates only for the visible native surface.
		const track = () => {
			resize();
			if (surface && host.clientWidth && !document.hidden)
				animation = requestAnimationFrame(track);
		};
		const restart = () => {
			cancelAnimationFrame(animation);
			track();
		};
		const observer = new ResizeObserver(restart);
		// The page receives wheel gestures through Scout. Without a native
		// non-passive listener WebKit would scroll the surrounding chat too.
		const keepWheel = (event: globalThis.WheelEvent) => {
			if (
				event.cancelable &&
				host.closest("[data-workspace-stack]") &&
				event.target !== host
			)
				event.preventDefault();
		};
		host.addEventListener("wheel", keepWheel, { passive: false });
		const stop = () => {
			host.removeEventListener("wheel", keepWheel);
			observer.disconnect();
			releaseOverlays();
			cancelAnimationFrame(animation);
			document.removeEventListener("visibilitychange", restart);
		};
		ws.onopen = () => {
			restoreSound();
			if (surface)
				releaseOverlays = watchOverlays(() => {
					checkOverlays = true;
				});
			restart();
			observer.observe(host);
			document.addEventListener("visibilitychange", restart);
		};
		let currentURL = "",
			currentTitle = "";
		ws.onmessage = (event) => {
			if (typeof event.data === "string") {
				const location: LocationInfo = JSON.parse(event.data);
				if (currentTitle !== location.title) {
					currentTitle = location.title;
					handleTitle(currentTitle);
				}
				if (currentURL !== location.url || location.native) {
					currentURL = location.url;
					lastImage.current = undefined;
					setHasImage(false);
				}
				setPage(location);
				return;
			}
			if (src) URL.revokeObjectURL(src);
			lastImage.current = event.data;
			setHasImage(true);
			src = URL.createObjectURL(event.data);
			frame.src = src;
		};
		ws.onclose = (event) => {
			stop();
			setDisconnected(event.reason || "The browser connection closed.");
		};
		return () => {
			stop();
			ws.onclose = ws.onmessage = ws.onopen = null;
			socket.current = null;
			ws.close();
			if (src) URL.revokeObjectURL(src);
			frame.removeAttribute("src");
		};
	}, [sessionId, attempt]);

	function pointer(type: string, event: MouseEvent, dx = 0, dy = 0) {
		const img = image.current!;
		const rect = viewport.current!.getBoundingClientRect();
		const width = page?.native
			? viewport.current!.clientWidth
			: img.naturalWidth;
		const height = page?.native
			? viewport.current!.clientHeight
			: img.naturalHeight;
		if (!rect.width || !rect.height || !width || !height) return;
		send({
			type,
			mouse: {
				x: ((event.clientX - rect.left) * width) / rect.width,
				y: ((event.clientY - rect.top) * height) / rect.height,
				button: event.button,
				buttons: event.buttons,
				clickCount: Math.max(1, event.detail),
				modifiers: modifiers(event),
				deltaX: dx,
				deltaY: dy,
			},
		});
	}
	function wheel(event: WheelEvent) {
		const scale =
			event.deltaMode === 1
				? 16
				: event.deltaMode === 2
					? viewport.current!.clientHeight
					: 1;
		pointer("mouseWheel", event, event.deltaX * scale, event.deltaY * scale);
	}
	function key(type: string, event: KeyboardEvent) {
		if (event.defaultPrevented || event.nativeEvent.isComposing) return;
		const paste =
			(event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "v";
		if (event.metaKey || event.ctrlKey) {
			if (event.key.toLowerCase() === "l") {
				event.preventDefault();
				input.current?.select();
				return;
			}
			if (
				["w", "r"].includes(event.key.toLowerCase()) ||
				(paste && !window.shell)
			)
				return;
		}
		if (event.key === "Escape") {
			input.current?.focus();
			return;
		}
		if (!paste) event.preventDefault();
		send({
			type,
			key: {
				key: event.key,
				code: event.code,
				keyCode: event.keyCode,
				text: Array.from(event.key).length === 1 ? event.key : "",
				modifiers: modifiers(event),
				location: event.location,
				repeat: event.repeat,
			},
		});
	}
	const message = invalid || page?.error;
	const ready = !!page && !disconnected;
	return (
		<div
			className="flex h-full min-h-0 flex-col bg-bg"
			role="tabpanel"
			aria-label="Browser"
		>
			<form
				className="view-toolbar @container/browser pl-2!"
				onSubmit={(event) => {
					event.preventDefault();
					const value = input.current!.value.trim();
					if (!ready || !value) return;
					const url = address(value);
					if (!URL.canParse(url) || !/^https?:\/\//i.test(url)) {
						setInvalid("Enter an HTTP or HTTPS address.");
						return;
					}
					setInvalid("");
					setDraft(undefined);
					input.current?.blur();
					send({ type: "navigate", url });
				}}
			>
				<button
					type="button"
					className="toolbar-button"
					title="Back"
					aria-label="Back"
					disabled={!ready || !page.back}
					onClick={() => send({ type: "back" })}
				>
					<ArrowLeft size={16} />
				</button>
				<button
					type="button"
					className="toolbar-button"
					title="Forward"
					aria-label="Forward"
					disabled={!ready || !page.forward}
					onClick={() => send({ type: "forward" })}
				>
					<ArrowRight size={16} />
				</button>
				<button
					type="button"
					className="toolbar-button"
					title="Reload"
					aria-label="Reload"
					disabled={!ready || (!page.url && !page.failedUrl)}
					onClick={() => send({ type: "reload" })}
				>
					{page?.loading ? (
						<Loader2 className="animate-spin" size={16} />
					) : (
						<RotateCw size={15} />
					)}
				</button>
				<input
					ref={input}
					type="text"
					inputMode="url"
					aria-label="Browser address"
					disabled={!ready}
					placeholder="Type a URL"
					autoComplete="off"
					spellCheck={false}
					autoCorrect="off"
					autoCapitalize="off"
					className="ml-1 h-7 min-w-0 flex-1 rounded-lg bg-bg-surface px-3 text-[13px] text-fg outline-none placeholder:text-fg-dim focus:bg-bg-hover"
					value={draft ?? (page?.url || page?.failedUrl || "")}
					onChange={(event) => {
						setDraft(event.target.value);
						setInvalid("");
					}}
					onFocus={(event) => event.target.select()}
					onKeyDown={(event) => {
						if (event.key === "Escape") {
							setDraft(undefined);
							setInvalid("");
							event.currentTarget.blur();
						}
					}}
				/>
				{page?.shared === false && (
					<span
						className="mx-2 flex shrink-0 items-center gap-1 text-xs text-fg-dim"
						title="Agents cannot read or control this tab"
					>
						<EyeOff size={13} aria-hidden />
						<span className="@max-[418px]/browser:sr-only">
							No agent access
						</span>
					</span>
				)}
				{page?.shared && viewOnly && (
					<span
						className="mx-2 flex shrink-0 items-center gap-1 text-xs text-fg-dim"
						title="The agent can read this tab but cannot open pages, click or type"
					>
						<Eye size={13} aria-hidden />
						<span className="@max-[418px]/browser:sr-only">View only</span>
					</span>
				)}
				{window.shell && (
					<BrowserMenu
						muted={muted}
						onMute={() => {
							send({ type: "mute", muted: !muted });
							setMuted(!muted);
						}}
						url={page?.url ?? ""}
						size={size}
						onSize={chooseSize}
						onSave={hasImage && ready && page.url ? saveScreenshot : undefined}
					/>
				)}
			</form>
			{message && !disconnected && (
				<div
					role="alert"
					className="flex items-center gap-2 border-b border-border-subtle px-3 py-2 text-xs text-warning"
				>
					<span
						className="max-h-16 flex-1 overflow-auto break-words"
						title={page?.failedUrl}
					>
						{message}
					</span>
					{!invalid && page?.failedUrl && (
						<button
							type="button"
							className="shrink-0 rounded px-1.5 py-1 text-fg-muted hover:bg-bg-hover"
							onClick={() => send({ type: "reload" })}
						>
							Try again
						</button>
					)}
				</div>
			)}
			<div className="flex min-h-0 flex-1 items-center justify-center overflow-hidden [container-type:size]">
				<div
					ref={viewport}
					data-browser-viewport={size?.label ?? "Responsive"}
					className="relative overflow-hidden"
					style={
						size && ready && page.url
							? {
									width: `min(100%, ${size.width}px, ${(100 * size.width) / size.height}cqh)`,
									aspectRatio: `${size.width} / ${size.height}`,
								}
							: { width: "100%", height: "100%" }
					}
				>
					<div
						aria-label={
							page?.native ? page.title || "Scout browser viewport" : undefined
						}
						role={page?.native ? "img" : undefined}
						className={
							ready && page.url
								? "block size-full select-none bg-white outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-accent"
								: "hidden"
						}
						tabIndex={0}
						onPointerDown={(e) =>
							e.currentTarget.setPointerCapture(e.pointerId)
						}
						onMouseDown={(e) => {
							e.preventDefault();
							e.currentTarget.focus();
							pointer("mousePressed", e);
						}}
						onMouseUp={(e) => pointer("mouseReleased", e)}
						onMouseMove={(e) => pointer("mouseMoved", e)}
						onWheel={wheel}
						onKeyDown={(e) => key("keyDown", e)}
						onKeyUp={(e) => key("keyUp", e)}
						onCopy={(e) => {
							if (window.shell && e.isTrusted) {
								e.preventDefault();
								send({ type: "copy" });
							}
						}}
						onCut={(e) => {
							if (window.shell && e.isTrusted) {
								e.preventDefault();
								send({ type: "cut" });
							}
						}}
						onPaste={(e) => {
							if (!e.isTrusted) return;
							e.preventDefault();
							send(
								window.shell
									? { type: "paste" }
									: {
											type: "paste",
											text: e.clipboardData.getData("text/plain"),
										},
							);
						}}
						onContextMenu={(e) => e.preventDefault()}
					>
						<img
							ref={image}
							alt={page?.title || "Scout browser viewport"}
							draggable={false}
							className={page?.native ? "hidden" : "block size-full"}
						/>
					</div>
					{(!ready || !page.url) && (
						<div className="absolute inset-0">
							{disconnected ? (
								<PanelEmptyState
									icon={Globe}
									title="Browser disconnected"
									hint={<span role="alert">{disconnected}</span>}
								>
									<button
										type="button"
										className="h-8 rounded-lg bg-bg-hover px-3 text-[13px] text-fg hover:bg-bg-active"
										onClick={() => {
											setPage(undefined);
											setDisconnected("");
											setAttempt((n) => n + 1);
										}}
									>
										Reconnect
									</button>
								</PanelEmptyState>
							) : (
								<PanelEmptyState
									icon={Globe}
									title="Browse the web"
									hint={
										!page
											? "Connecting…"
											: page.loading
												? "Loading…"
												: "Type a URL to open a site."
									}
								/>
							)}
						</div>
					)}
				</div>
			</div>
		</div>
	);
}
