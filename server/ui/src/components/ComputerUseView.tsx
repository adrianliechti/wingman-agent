import {
	Check,
	CircleAlert,
	Loader2,
	MessageSquare,
	Monitor,
	RotateCw,
	Square,
} from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { workspaceURL } from "../api/http.ts";
import { chatPath } from "../state/workspaceClient.ts";
import { ImageViewer } from "./ui/ImageViewer.tsx";

const modes = {
	window: "Window",
	display: "Entire Display",
} as const;
type Mode = keyof typeof modes;

interface Update {
	status:
		| "ready"
		| "access"
		| "control"
		| "shared"
		| "review"
		| "running"
		| "done"
		| "failed"
		| "error";
	target?: string;
	desktop?: boolean;
	targets?: { kind: Mode; label: string; systemPicker?: boolean }[];
	selection?: number;
	access?: {
		panel: string;
		bundle?: string;
		app?: string;
		screen: boolean;
		control: boolean;
	};
	notice?: string;
	error?: string;
	actions?: string[];
	reviewId?: string;
	recipient?: string;
	windowControl?: boolean;
	markers?: { number: number; x: number; y: number }[];
	index?: number;
}

const button =
	"inline-flex shrink-0 items-center justify-center gap-1.5 rounded-md px-2 py-1 text-fg-muted hover:bg-bg-hover hover:text-fg";
const field =
	"mt-1.5 w-full rounded-md border border-border bg-bg-surface px-2.5 py-2 text-fg outline-none focus:border-fg-muted";
const primary =
	"flex w-full items-center justify-center gap-2 rounded-md bg-fg px-3 py-2 font-medium text-bg hover:bg-fg-muted disabled:opacity-50";

export function ComputerUseView({
	sessionId,
	onChat,
	onSharing,
}: {
	sessionId: string;
	onChat: () => void;
	onSharing: (status: "Sharing" | "Needs input" | undefined) => void;
}) {
	const socket = useRef<WebSocket | null>(null);
	const [attempt, setAttempt] = useState(0);
	const [options, setOptions] = useState<Update>();
	const [permissions, setPermissions] = useState<Update>();
	const [mode, setMode] = useState<Mode>("window");
	const [selection, select] = useState(0);
	const [windowControl, setWindowControl] = useState(false);
	const [starting, setStarting] = useState(false);
	const [target, setTarget] = useState("");
	const [frame, setFrame] = useState("");
	const [current, setCurrent] = useState<Update>();
	const [history, setHistory] = useState<Update[]>([]);
	const [error, setError] = useState("");
	const [ended, setEnded] = useState(false);
	const sharing = useEffectEvent(onSharing);

	useEffect(() => {
		const url = new URL(
			workspaceURL(`${chatPath(sessionId)}/computer`),
			location.href,
		);
		url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
		const ws = new WebSocket(url);
		socket.current = ws;
		let src = "";
		let active = false;
		const clear = () => {
			if (src) URL.revokeObjectURL(src);
			src = "";
			if (active) sharing(undefined);
			active = false;
		};
		ws.onmessage = ({ data }) => {
			if (data instanceof Blob) {
				if (src) URL.revokeObjectURL(src);
				src = URL.createObjectURL(data);
				setFrame(src);
				return;
			}
			const update: Update = JSON.parse(data);
			if (update.target) setTarget(update.target);
			switch (update.status) {
				case "ready":
					setOptions(update);
					setPermissions(undefined);
					select(0);
					setWindowControl(false);
					break;
				case "access":
					setPermissions(update);
					break;
				case "shared":
					setStarting(false);
					active = true;
					sharing("Sharing");
					setWindowControl(!!update.windowControl);
					break;
				case "control":
					setWindowControl(!!update.windowControl);
					break;
				case "review":
				case "running":
					sharing(update.status === "review" ? "Needs input" : "Sharing");
					setCurrent(update);
					break;
				case "done":
				case "failed":
					sharing("Sharing");
					setCurrent(undefined);
					setHistory((prev) => [update, ...prev].slice(0, 100));
					break;
				case "error":
					setError(update.error ?? "Unable to share this target.");
					break;
			}
		};
		ws.onclose = () => {
			clear();
			setFrame("");
			setStarting(false);
			setCurrent(undefined);
			setEnded(true);
			setError((prev) => prev || "Connection closed. Sharing is off.");
		};
		return () => {
			ws.onmessage = ws.onclose = null;
			ws.close();
			clear();
		};
	}, [sessionId, attempt]);

	function stop() {
		const ws = socket.current;
		if (ws) {
			ws.onmessage = null;
			ws.close();
		}
		setFrame("");
		setCurrent(undefined);
		setWindowControl(false);
		setEnded(true);
		setError("Sharing stopped.");
	}
	function restart() {
		setStarting(false);
		setCurrent(undefined);
		setEnded(false);
		setOptions(undefined);
		setTarget("");
		setHistory([]);
		setError("");
		setAttempt((n) => n + 1);
	}
	function checkAccess(id: number, type: "check" | "request" = "check") {
		const ws = socket.current;
		if (ws?.readyState === WebSocket.OPEN && id) {
			ws.send(JSON.stringify({ type, kind: mode, target: id }));
		}
	}
	function decide(action: "deny" | "once" | "window") {
		const ws = socket.current;
		if (!current?.reviewId || ws?.readyState !== WebSocket.OPEN) return;
		ws.send(
			JSON.stringify({ type: "review", reviewId: current.reviewId, action }),
		);
		setCurrent(undefined);
	}
	const review =
		current?.status === "review" ? (
			<div
				className="flex min-h-0 flex-col gap-2 border-t border-warning/40 bg-bg px-3 py-2 text-[12px] text-fg"
				role="group"
				aria-label="Review computer input"
			>
				<div className="truncate font-medium" title={current.recipient}>
					Allow input on {current.recipient}?
				</div>
				<ol className="min-h-0 overflow-auto text-fg-muted">
					{current.actions?.map((label, i) => (
						<li className="flex items-start gap-2 py-1" key={i}>
							<span className="flex size-4 shrink-0 items-center justify-center rounded-full bg-blue-700 text-[10px] text-white">
								{i + 1}
							</span>
							<span className="min-w-0 break-words whitespace-pre-wrap">
								{label}
							</span>
						</li>
					))}
				</ol>
				<div className="flex shrink-0 flex-wrap justify-end gap-1">
					<button className={button} onClick={() => decide("deny")}>
						Deny
					</button>
					{mode === "window" && (
						<button
							className={button + " border border-border"}
							onClick={() => decide("window")}
							title="Allow further input in this window until sharing stops"
						>
							Allow for this window
						</button>
					)}
					<button
						className={button + " bg-fg !text-bg hover:!bg-fg-muted"}
						onClick={() => decide("once")}
					>
						Allow once
					</button>
				</div>
			</div>
		) : null;
	const access =
		permissions?.selection === selection ? permissions?.access : undefined;
	const busy = starting || !!target;
	const choices =
		options?.targets
			?.map((t, i) => ({ ...t, id: i + 1 }))
			.filter((t) => t.kind === mode) ?? [];
	const systemPicker = choices.find((target) => target.systemPicker);
	const chosen = systemPicker?.id ?? selection;
	const ready = choices.some((target) => target.id === chosen);
	return (
		<div
			role="tabpanel"
			aria-label="Computer"
			className="flex h-full min-h-0 flex-col bg-bg text-[12px] text-fg"
		>
			{busy && !ended && (
				<div className="flex shrink-0 items-center gap-2 border-b border-border-subtle bg-bg-surface/50 px-2.5 py-1.5">
					{starting ? (
						<Loader2 size={13} className="animate-spin" />
					) : (
						<span className="size-2 shrink-0 rounded-full bg-success" />
					)}
					<span className="min-w-0 flex-1 truncate" title={target}>
						{target ||
							(systemPicker ? "Choose what to share in macOS…" : "Starting…")}
					</span>
					{windowControl && !starting && (
						<span className="text-[11px] text-success">Control on</span>
					)}
					<button
						className={button}
						onClick={onChat}
						title="Open chat"
						aria-label="Open chat"
					>
						<MessageSquare size={14} />
					</button>
					<button
						className={button + " hover:bg-danger/10 hover:text-danger"}
						onClick={stop}
					>
						<Square size={11} fill="currentColor" />
						Stop
					</button>
				</div>
			)}
			{ended ? (
				<div className="flex flex-wrap items-center justify-center gap-3 p-5 text-fg-muted">
					<span role="status" className="break-words">
						{error}
					</span>
					<button
						className={button + " border border-border"}
						onClick={() => {
							setMode("window");
							restart();
						}}
					>
						<RotateCw size={12} />
						Choose target
					</button>
				</div>
			) : !busy ? (
				<div className="flex flex-1 overflow-auto p-5">
					<form
						className="m-auto flex min-w-0 w-full max-w-sm flex-col gap-4"
						onSubmit={(event) => {
							event.preventDefault();
							const ws = socket.current;
							if (!options || !ready || ws?.readyState !== WebSocket.OPEN)
								return;
							setError("");
							setStarting(true);
							ws.send(
								JSON.stringify({
									type: "start",
									kind: mode,
									target: chosen,
									windowControl: mode === "window" && windowControl,
								}),
							);
						}}
					>
						<div>
							<h2 className="flex items-center gap-2 text-sm font-semibold">
								<Monitor size={17} />
								Computer
							</h2>
							<p className="mt-2 leading-relaxed text-fg-muted">
								{options && !options.desktop
									? "Open Wingman Agent on macOS to share a window or display."
									: "Share one app window or a display with this chat. The model can request screenshots, which stay in chat history. Review input below the screenshot."}
							</p>
						</div>
						{!options ? (
							<Loader2 size={16} className="animate-spin text-fg-muted" />
						) : options.desktop ? (
							<>
								<div
									role="group"
									aria-label="Share"
									className="flex flex-wrap gap-1 rounded-lg border border-border-subtle bg-bg-surface p-1"
								>
									{(Object.keys(modes) as Mode[])

										.map((k) => (
											<button
												type="button"
												key={k}
												aria-pressed={mode === k}
												className={
													"flex-1 whitespace-nowrap rounded-md px-2 py-1.5 text-[11.5px] font-medium " +
													(mode === k
														? "bg-bg-elevated text-fg shadow-sm ring-1 ring-border"
														: "text-fg-muted hover:bg-bg-hover")
												}
												onClick={() => {
													setMode(k);
													select(0);
													setWindowControl(false);
													setError("");
												}}
											>
												{modes[k]}
											</button>
										))}
								</div>
								{!systemPicker && (
									<div>
										<div className="flex items-center justify-between">
											<label htmlFor={`computer-${sessionId}`}>
												{mode === "window" ? "Application window" : "Display"}
											</label>
											<button
												type="button"
												className={button}
												onClick={restart}
											>
												<RotateCw size={12} />
												Refresh
											</button>
										</div>
										<select
											id={`computer-${sessionId}`}
											className={field}
											value={selection}
											onChange={(e) => {
												const id = Number(e.target.value);
												select(id);
												setWindowControl(false);
												checkAccess(id);
											}}
										>
											<option value={0} disabled>
												{mode === "window"
													? "Choose a window…"
													: "Choose a display…"}
											</option>
											{choices.map(({ id, label }) => (
												<option value={id} key={id}>
													{label}
												</option>
											))}
										</select>
									</div>
								)}
								{mode === "window" ? (
									<p className="leading-relaxed text-fg-muted">
										{systemPicker
											? "In the macOS sharing picker, choose the front window of the app you want to control."
											: "Only the front window of each app is listed. Bring the window forward, then refresh."}
									</p>
								) : (
									<p className="rounded-md border border-warning/25 bg-warning/5 p-3 leading-relaxed text-fg">
										Screenshots can include other apps and notifications. Hide
										private content first.{" "}
										{systemPicker
											? "Wingman may also be visible. Move it away from the area you want to control."
											: "Wingman windows are excluded."}
									</p>
								)}
								{access && (
									<div
										className="flex flex-col gap-2 rounded-md border border-border-subtle p-3 leading-relaxed text-fg-muted"
										role="status"
									>
										{!access.screen && (
											<p>
												macOS will ask for Screen Recording when you start
												sharing.
											</p>
										)}
										{access.app && access.control ? (
											<p className="flex items-center gap-1.5">
												<Check size={13} className="text-success" />
												Control of {access.app} allowed by macOS
											</p>
										) : (
											<>
												<p>
													In System Settings → Privacy &amp; Security →{" "}
													<strong className="font-medium text-fg">
														{access.panel}
													</strong>
													, add Wingman Agent and allow control of{" "}
													{access.app || "the apps you want to use"}.
												</p>
												{access.bundle && (
													<p>
														In the + picker, press ⌘⇧G and paste this path.
														<code className="mt-1 block select-all break-all text-[11px] text-fg">
															{access.bundle}
														</code>
													</p>
												)}
												{access.app && (
													<div className="flex flex-wrap gap-2">
														<button
															type="button"
															className={button + " border border-border"}
															onClick={() => checkAccess(selection, "request")}
														>
															Request access
														</button>
														<button
															type="button"
															className={button}
															onClick={() => checkAccess(selection)}
														>
															Check again
														</button>
													</div>
												)}
											</>
										)}
									</div>
								)}
								{options.notice && (
									<p className="text-fg-muted">{options.notice}</p>
								)}
								{mode === "window" && chosen > 0 && (
									<label className="flex items-start gap-2 leading-relaxed">
										<input
											className="mt-0.5"
											type="checkbox"
											checked={windowControl}
											onChange={(e) => setWindowControl(e.target.checked)}
										/>
										<span>
											Allow control of this window until I stop sharing
											<span className="block text-[11px] text-fg-muted">
												Wingman can click, type and use shortcuts without asking
												again, including actions that change files.
											</span>
										</span>
									</label>
								)}
								{error && (
									<p role="alert" className="text-danger">
										{error}
									</p>
								)}
								<button type="submit" className={primary} disabled={!ready}>
									{mode === "display"
										? systemPicker
											? "Choose display in macOS"
											: "Share entire display"
										: windowControl
											? "Share and allow control"
											: systemPicker
												? "Choose window in macOS"
												: "Start sharing"}
								</button>
								<p className="text-center text-[11px] text-fg-dim">
									Stop sharing at any time or close this tab.
								</p>
							</>
						) : null}
					</form>
				</div>
			) : (
				<div className="flex min-h-0 flex-1 items-center justify-center bg-bg-surface/50 p-2">
					{frame && (
						<Preview
							src={frame}
							markers={current?.markers}
							review={review}
							onStop={stop}
						/>
					)}
				</div>
			)}
			{review ? (
				<div className="flex max-h-[45%] min-h-0 flex-col">{review}</div>
			) : (
				(target || history.length > 0) && (
					<section
						aria-label="Actions"
						className="flex min-h-0 flex-col border-t border-border-subtle"
						style={{ height: ended ? "100%" : "35%" }}
					>
						<h3 className="flex items-center justify-between px-3 py-2 font-medium">
							Actions
						</h3>
						<ol
							className="min-h-0 overflow-y-auto px-3 pb-3 text-fg-muted"
							aria-live="polite"
						>
							{!current && !history.length && !ended && (
								<li>Send a message in the chat to get started.</li>
							)}
							{current?.status === "running" && (
								<li className="flex items-start gap-2 py-1">
									<Loader2 size={13} className="mt-0.5 shrink-0 animate-spin" />
									{current.actions?.[current.index ?? 0]}
								</li>
							)}
							{history.map((entry, i) => (
								<li
									key={i}
									className="border-t border-border-subtle py-1.5 first:border-0"
								>
									{entry.error ? (
										<div className="flex items-start gap-2">
											<CircleAlert
												size={13}
												className="mt-0.5 shrink-0 text-danger"
											/>
											<span className="break-words">{entry.error}</span>
										</div>
									) : (
										entry.actions?.map((label, index) => (
											<div
												key={index}
												className="flex items-start gap-2 py-0.5"
											>
												<Check
													size={13}
													className="mt-0.5 shrink-0 text-success"
												/>
												<span>{label}</span>
											</div>
										))
									)}
								</li>
							))}
						</ol>
					</section>
				)
			)}
		</div>
	);
}

function Preview({
	src,
	markers,
	review,
	onStop,
}: {
	src: string;
	markers: Update["markers"];
	review: React.ReactNode;
	onStop: () => void;
}) {
	const [zoom, setZoom] = useState(false);
	const [ratio, setRatio] = useState(1);
	const alt = "Latest computer screenshot";
	const picture = (
		<span className="flex h-full w-full items-center justify-center [container-type:size] pointer-events-none">
			<span
				className="relative block"
				style={{ width: `min(100%, ${ratio * 100}cqh)` }}
			>
				<img
					src={src}
					alt={alt}
					className="block w-full rounded ring-1 ring-border-subtle"
					onLoad={({ currentTarget: img }) =>
						setRatio(img.naturalWidth / img.naturalHeight)
					}
				/>
				{markers?.map(({ number, x, y }) => (
					<span
						key={number}
						data-action-marker={number}
						aria-hidden="true"
						className="absolute size-3 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-white bg-blue-600/60 shadow ring-1 ring-blue-700"
						style={{ left: `${x * 100}%`, top: `${y * 100}%` }}
					>
						<span
							className="absolute flex size-4 items-center justify-center rounded-full bg-blue-700 text-[10px] font-semibold text-white shadow ring-1 ring-white"
							style={{ left: x > 0.9 ? -17 : 8, top: y < 0.12 ? 8 : -17 }}
						>
							{number}
						</span>
					</span>
				))}
			</span>
		</span>
	);
	return (
		<>
			<button
				type="button"
				className="block h-full w-full cursor-zoom-in"
				onClick={() => setZoom(true)}
				aria-label="Enlarge screenshot"
			>
				{picture}
			</button>
			{zoom && (
				<ImageViewer src={src} alt={alt} onClose={() => setZoom(false)}>
					<div className="flex h-full w-full flex-col items-center">
						<div className="min-h-0 w-full flex-1">{picture}</div>
						{review && (
							<div className="mt-2 flex max-h-[40%] w-full max-w-2xl flex-col">
								{review}
							</div>
						)}
						<button
							className={
								button + " absolute top-3 left-3 bg-bg hover:text-danger"
							}
							onClick={onStop}
						>
							<Square size={11} fill="currentColor" />
							Stop sharing
						</button>
					</div>
				</ImageViewer>
			)}
		</>
	);
}
