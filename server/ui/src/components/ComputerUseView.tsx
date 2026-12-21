import {
	Check,
	CircleAlert,
	Loader2,
	MessageSquare,
	Square,
} from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { workspaceURL } from "../api/http.ts";
import { chatPath } from "../state/workspaceClient.ts";
import { ImageViewer } from "./ui/ImageViewer.tsx";

interface Update {
	status:
		| "ready"
		| "cancelled"
		| "blocked"
		| "shared"
		| "running"
		| "done"
		| "failed"
		| "error";
	target?: string;
	access?: { panel: string; app?: string; control: boolean };
	error?: string;
	actions?: string[];
	index?: number;
}

const iconButton =
	"flex h-6 w-7 shrink-0 items-center justify-center rounded text-fg-dim hover:bg-bg-hover hover:text-fg";
const textButton =
	"flex h-6 shrink-0 items-center gap-1 rounded px-2 text-[11px] text-fg-muted hover:bg-bg-hover hover:text-fg";
const primary =
	"flex h-7 items-center gap-1.5 self-start rounded-md bg-accent px-3 text-[10.5px] font-medium text-bg disabled:opacity-40";

export function ComputerUseView({
	sessionId,
	onChat,
	onSharing,
}: {
	sessionId: string;
	onChat: () => void;
	onSharing: (status: "Sharing" | undefined) => void;
}) {
	const socket = useRef<WebSocket | null>(null);
	const [attempt, setAttempt] = useState(0);
	const [ready, setReady] = useState(false);
	const [picking, setPicking] = useState(false);
	const [blocked, setBlocked] = useState<Update>();
	const [target, setTarget] = useState("");
	const [frame, setFrame] = useState("");
	const [current, setCurrent] = useState<Update>();
	const [history, setHistory] = useState<Update[]>([]);
	const [closed, setClosed] = useState("");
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
		let error = "";
		ws.onmessage = ({ data }) => {
			if (data instanceof Blob) {
				if (src) URL.revokeObjectURL(src);
				src = URL.createObjectURL(data);
				setFrame(src);
				return;
			}
			const update: Update = JSON.parse(data);
			switch (update.status) {
				case "ready":
					setReady(true);
					break;
				case "cancelled":
					setAttempt((n) => n + 1);
					break;
				case "blocked":
					setPicking(false);
					setBlocked(update);
					break;
				case "shared":
					setPicking(false);
					setBlocked(undefined);
					setTarget(update.target ?? "");
					sharing("Sharing");
					break;
				case "running":
					setCurrent(update);
					break;
				case "done":
				case "failed":
					setCurrent(undefined);
					setHistory((prev) => [update, ...prev].slice(0, 100));
					break;
				case "error":
					error = update.error ?? "";
					break;
			}
		};
		ws.onclose = () =>
			setClosed(error || "The connection closed. Sharing is off.");
		return () => {
			ws.onmessage = ws.onclose = null;
			ws.close();
			if (src) URL.revokeObjectURL(src);
			sharing(undefined);
			setReady(false);
			setPicking(false);
			setBlocked(undefined);
			setTarget("");
			setFrame("");
			setCurrent(undefined);
			setHistory([]);
			setClosed("");
		};
	}, [sessionId, attempt]);

	// A new connection ends the previous share or pick and starts over.
	const reset = () => setAttempt((n) => n + 1);
	function send(message: object) {
		const ws = socket.current;
		if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify(message));
	}
	function pick() {
		setPicking(true);
		send({ type: "pick" });
	}
	const check = () => send({ type: "check" });

	const status = closed
		? "Not shared"
		: target ||
			blocked?.target ||
			(picking ? "Choose in the macOS picker…" : "Not shared");
	return (
		<div
			role="tabpanel"
			aria-label="Computer"
			className="flex h-full min-h-0 flex-col bg-bg text-[11px] text-fg"
		>
			<div className="flex h-9 shrink-0 items-center gap-1.5 border-b border-border-subtle px-3">
				{picking && !closed ? (
					<Loader2 size={12} className="shrink-0 animate-spin text-fg-dim" />
				) : (
					<span
						className={`size-1.5 shrink-0 rounded-full ${target && !closed ? "bg-success" : "bg-fg-dim/50"}`}
					/>
				)}
				<span
					className={`min-w-0 flex-1 truncate ${target && !closed ? "text-fg" : "text-fg-muted"}`}
					title={status}
				>
					{status}
				</span>
				{target && !closed && (
					<button
						type="button"
						className={iconButton}
						onClick={onChat}
						title="Open chat"
						aria-label="Open chat"
					>
						<MessageSquare size={12} />
					</button>
				)}
				{(target || picking) && !closed && (
					<button
						type="button"
						className={textButton + " hover:bg-danger/10 hover:text-danger"}
						onClick={reset}
					>
						{target ? (
							<>
								<Square size={9} fill="currentColor" />
								Stop
							</>
						) : (
							"Cancel"
						)}
					</button>
				)}
			</div>
			{closed ? (
				<div className="flex flex-col gap-2 p-3">
					<Message kind="error">{closed}</Message>
					<button type="button" className={primary} onClick={reset}>
						Reconnect
					</button>
				</div>
			) : target ? (
				<>
					<div className="flex min-h-0 flex-1 items-center justify-center bg-bg-surface/50 p-2">
						{frame && <Preview src={frame} />}
					</div>
					<Actions current={current} history={history} />
				</>
			) : (
				<div className="flex min-h-0 flex-1 flex-col gap-2.5 overflow-y-auto p-3">
					<p className="leading-5 text-fg-muted">
						Share a window or display with this chat.
					</p>
					<Warning />
					{!ready ? (
						<Loader2 size={12} className="animate-spin text-fg-dim" />
					) : blocked?.access ? (
						<Permission access={blocked.access} onCheck={check} />
					) : (
						<button
							type="button"
							className={primary}
							disabled={picking}
							onClick={pick}
						>
							{picking && <Loader2 size={11} className="animate-spin" />}
							Choose window or display
						</button>
					)}
				</div>
			)}
		</div>
	);
}

function Warning() {
	return (
		<div
			role="note"
			aria-label="Before you share"
			className="rounded bg-warning/10 px-2 py-1.5 text-[10.5px] leading-4"
		>
			<p className="font-medium text-warning">
				Wingman gets full control of what you share
			</p>
			<ul className="mt-1 list-disc space-y-0.5 pl-3.5 text-fg-muted">
				<li>
					It clicks, types and uses shortcuts without asking. That can send
					messages, delete files or change settings.
				</li>
				<li>
					A shared display exposes everything on it, including other apps,
					notifications and Wingman itself.
				</li>
				<li>
					Screenshots go to the chat&rsquo;s model and stay in its history.
				</li>
				<li>Stop or close this tab to end control.</li>
			</ul>
		</div>
	);
}

function Message({
	kind,
	children,
}: {
	kind: "error" | "notice";
	children: React.ReactNode;
}) {
	return (
		<div
			role={kind === "error" ? "alert" : "status"}
			className={`rounded px-2 py-1.5 text-[10.5px] leading-4 break-words ${kind === "error" ? "bg-danger/10 text-danger" : "bg-bg-surface text-fg-muted"}`}
		>
			{children}
		</div>
	);
}

// Returning from System Settings checks again, so the share starts without
// another click once macOS allows input.
function Permission({
	access,
	onCheck,
}: {
	access: NonNullable<Update["access"]>;
	onCheck: () => void;
}) {
	const refresh = useEffectEvent(onCheck);
	useEffect(() => {
		const focus = () => refresh();
		window.addEventListener("focus", focus);
		return () => window.removeEventListener("focus", focus);
	}, []);
	return (
		<>
			<Message kind="notice">
				macOS doesn&rsquo;t allow Wingman Agent to control{" "}
				{access.app ? (
					<strong className="font-medium text-fg">{access.app}</strong>
				) : (
					"this display"
				)}{" "}
				yet. Allow it in System Settings → Privacy &amp; Security →{" "}
				<strong className="font-medium text-fg">{access.panel}</strong>.
			</Message>
			<button type="button" className={primary} onClick={onCheck}>
				Check again
			</button>
		</>
	);
}

function Actions({
	current,
	history,
}: {
	current?: Update;
	history: Update[];
}) {
	return (
		<section
			aria-label="Actions"
			className="flex h-[35%] min-h-0 flex-col border-t border-border-subtle"
		>
			<h3 className="flex h-7 shrink-0 items-center px-3 text-[10.5px] font-medium text-fg-dim">
				Actions
			</h3>
			<ol className="min-h-0 overflow-y-auto px-3 pb-2" aria-live="polite">
				{!current && !history.length && (
					<li className="text-fg-dim">
						Send a message in the chat to get started.
					</li>
				)}
				{current && (
					<li className="flex items-start gap-1.5 py-0.5 text-fg-muted">
						<Loader2 size={11} className="mt-0.5 shrink-0 animate-spin" />
						{current.actions?.[current.index ?? 0]}
					</li>
				)}
				{history.map((entry, i) =>
					entry.error ? (
						<li
							key={i}
							className="flex items-start gap-1.5 py-0.5 text-fg-muted"
						>
							<CircleAlert size={11} className="mt-0.5 shrink-0 text-danger" />
							<span className="min-w-0 break-words">{entry.error}</span>
						</li>
					) : (
						entry.actions?.map((label, index) => (
							<li
								key={`${i}-${index}`}
								className="flex items-start gap-1.5 py-0.5 text-fg-muted"
							>
								<Check size={11} className="mt-0.5 shrink-0 text-success" />
								<span className="min-w-0 break-words">{label}</span>
							</li>
						))
					),
				)}
			</ol>
		</section>
	);
}

function Preview({ src }: { src: string }) {
	const [zoom, setZoom] = useState(false);
	const alt = "Latest computer screenshot";
	return (
		<>
			<button
				type="button"
				className="flex h-full w-full cursor-zoom-in items-center justify-center"
				onClick={() => setZoom(true)}
				aria-label="Enlarge screenshot"
			>
				<img src={src} alt={alt} className="size-full object-contain" />
			</button>
			{zoom && (
				<ImageViewer src={src} alt={alt} onClose={() => setZoom(false)} />
			)}
		</>
	);
}
