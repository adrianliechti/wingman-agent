import {
	ArrowLeft,
	ArrowRight,
	Bot,
	Globe2,
	Loader2,
	RotateCw,
} from "lucide-react";
import {
	useEffect,
	useRef,
	useState,
	type KeyboardEvent,
	type MouseEvent,
	type WheelEvent,
} from "react";
import { workspaceURL } from "../api/http.ts";
import { chatPath } from "../state/workspaceClient.ts";

interface LocationInfo {
	url: string;
	title: string;
	back: boolean;
	forward: boolean;
	loading: boolean;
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

const buttonStyle =
	"flex size-7 shrink-0 items-center justify-center rounded text-fg-muted hover:bg-bg-hover hover:text-fg disabled:opacity-35 disabled:hover:bg-transparent";

export function BrowserView({
	sessionId,
	chatLabel,
	onChat,
}: {
	sessionId: string;
	chatLabel: string;
	onChat: () => void;
}) {
	const socket = useRef<WebSocket | null>(null);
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
		const surface =
			!!window.shell && !sessionStorage.getItem("wingman.secondaryWindow");
		if (surface) url.searchParams.set("surface", "1");
		url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
		const ws = new WebSocket(url);
		socket.current = ws;
		let src = "";
		let animation = 0;
		let previous = "";
		let checkOverlays = true;
		let covered = false;
		const overlays = new MutationObserver(() => {
			checkOverlays = true;
		});
		const resize = () => {
			const width = host.clientWidth,
				height = host.clientHeight;
			const { left, top } = host.getBoundingClientRect();
			// Shell surfaces sit above the web view, including its dialogs.
			// Use inline frames while Wingman needs to draw over the page.
			if (surface && checkOverlays) {
				checkOverlays = false;
				covered = !!document.querySelector(
					'body > [aria-live="polite"] > *, [role="dialog"], [role="menu"], [role="listbox"]',
				);
			}
			const next = JSON.stringify(
				width && height && !document.hidden
					? {
							type: "resize",
							width,
							height,
							left,
							top,
							ratio: devicePixelRatio,
							covered,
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
		const stop = () => {
			observer.disconnect();
			overlays.disconnect();
			cancelAnimationFrame(animation);
			document.removeEventListener("visibilitychange", restart);
		};
		ws.onopen = () => {
			if (surface)
				overlays.observe(document.body, {
					childList: true,
					subtree: true,
					attributeFilter: ["role"],
				});
			restart();
			observer.observe(host);
			document.addEventListener("visibilitychange", restart);
		};
		ws.onmessage = (event) => {
			if (typeof event.data === "string") {
				setPage(JSON.parse(event.data));
				return;
			}
			if (src) URL.revokeObjectURL(src);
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
				className="flex shrink-0 items-center gap-0.5 border-b border-border-subtle bg-bg-surface/50 px-2 py-1.5"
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
					className={buttonStyle}
					title="Back"
					aria-label="Back"
					disabled={!ready || !page.back}
					onClick={() => send({ type: "back" })}
				>
					<ArrowLeft size={14} />
				</button>
				<button
					type="button"
					className={buttonStyle}
					title="Forward"
					aria-label="Forward"
					disabled={!ready || !page.forward}
					onClick={() => send({ type: "forward" })}
				>
					<ArrowRight size={14} />
				</button>
				<button
					type="button"
					className={buttonStyle}
					title="Reload"
					aria-label="Reload"
					disabled={!ready || (!page.url && !page.failedUrl)}
					onClick={() => send({ type: "reload" })}
				>
					{page?.loading ? (
						<Loader2 className="animate-spin" size={14} />
					) : (
						<RotateCw size={13} />
					)}
				</button>
				<input
					ref={input}
					type="text"
					inputMode="url"
					aria-label="Browser address"
					placeholder="Enter a URL"
					autoComplete="off"
					spellCheck={false}
					autoCapitalize="off"
					className="mx-1 h-7 min-w-0 flex-1 rounded-md border border-border-subtle bg-bg px-2.5 text-xs text-fg outline-none placeholder:text-fg-dim focus:border-accent"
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
				{ready && page.shared && (
					<button
						type="button"
						onClick={onChat}
						className="flex h-7 shrink-0 items-center gap-1 rounded px-1.5 text-[11px] text-accent hover:bg-bg-hover"
						title={`Shared with ${chatLabel}. Open chat`}
					>
						<Bot size={14} />
						Shared
					</button>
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
			<div ref={viewport} className="relative min-h-0 flex-1 overflow-hidden">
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
					onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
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
					<div className="absolute inset-0 flex flex-col items-center justify-center gap-2 px-5 text-center text-xs text-fg-dim">
						<Globe2 size={26} strokeWidth={1.4} />
						<span className="text-sm font-medium text-fg-muted">Scout</span>
						{disconnected ? (
							<>
								<span role="alert">{disconnected}</span>
								<button
									type="button"
									className="rounded bg-bg-hover px-3 py-1.5 text-fg"
									onClick={() => {
										setPage(undefined);
										setDisconnected("");
										setAttempt((n) => n + 1);
									}}
								>
									Reconnect
								</button>
							</>
						) : !page ? (
							"Connecting…"
						) : page.loading ? (
							"Loading…"
						) : page.shared ? (
							"Enter a URL or ask Wingman to open a page."
						) : (
							"Enter a URL to browse. Agent control is unavailable in this chat."
						)}
					</div>
				)}
			</div>
		</div>
	);
}
