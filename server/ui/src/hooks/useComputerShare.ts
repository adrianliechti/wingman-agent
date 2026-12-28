import { useEffect, useEffectEvent, useRef, useState } from "react";
import { workspaceURL } from "../api/http.ts";
import { chatPath } from "../state/workspaceClient.ts";
import type { ComputerCall } from "../utils/computerFrames.ts";

export interface ComputerAccess {
	panel: string;
	app?: string;
	control: boolean;
	screen?: boolean;
}

export interface ComputerSource {
	kind: "window" | "display";
	title: string;
	detail?: string;
	image?: string;
}

interface Update extends ComputerCall {
	status:
		| "ready"
		| "choose"
		| "cancelled"
		| "blocked"
		| "shared"
		| "running"
		| "done"
		| "failed"
		| "error";
	kind?: "window" | "display";
	access?: ComputerAccess;
	sources?: ComputerSource[];
	viewOnly?: boolean;
}

export interface ComputerShare {
	phase:
		| "connecting"
		| "ready"
		| "picking"
		| "choosing"
		| "blocked"
		| "shared"
		| "closed";
	sources?: ComputerSource[];
	chosen?: number;
	target?: string;
	kind?: Update["kind"];
	since?: number;
	access?: ComputerAccess;
	running?: ComputerCall;
	error?: string;
}

const maxLiveScreenshots = 30;

/** Shares a window or display with the chat for as long as it is mounted. */
export function useComputerShare(sessionId: string, onReady: () => void) {
	const socket = useRef<WebSocket | null>(null);
	const screenshots = useRef<string[]>([]);
	const [attempt, setAttempt] = useState(0);
	const [share, setShare] = useState<ComputerShare>({ phase: "connecting" });
	/** The agent sees what is shared but cannot click or type. */
	const [viewOnly, setViewOnly] = useState(false);
	const [calls, setCalls] = useState<ComputerCall[]>([]);
	const ready = useEffectEvent(onReady);

	useEffect(() => {
		const kept = screenshots.current;
		return () => {
			for (const src of kept.splice(0)) URL.revokeObjectURL(src);
		};
	}, []);

	useEffect(() => {
		const url = new URL(
			workspaceURL(`${chatPath(sessionId)}/computer`),
			location.href,
		);
		url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
		const ws = new WebSocket(url);
		socket.current = ws;
		let error = "";
		let pending: Update | undefined;
		const keep = (image: Blob) => {
			const src = URL.createObjectURL(image);
			screenshots.current.push(src);
			if (screenshots.current.length > maxLiveScreenshots) {
				const old = screenshots.current.shift()!;
				URL.revokeObjectURL(old);
				setCalls((prev) =>
					prev.map((call) =>
						call.src === old ? { ...call, src: undefined } : call,
					),
				);
			}
			return src;
		};
		const add = (call: ComputerCall) => setCalls((prev) => [...prev, call]);
		ws.onmessage = ({ data }) => {
			if (data instanceof Blob) {
				if (!pending) return;
				const { status, kind, access: _, sources: __, ...call } = pending;
				pending = undefined;
				const src = keep(data);
				if (status === "shared") {
					add({ ...call, id: src, screenshot: true, src, preview: true });
					setShare({
						phase: "shared",
						target: call.target,
						kind,
						since: Date.parse(call.time ?? ""),
					});
				} else {
					add({ ...call, screenshot: true, src });
					setShare((prev) => ({
						...prev,
						target: call.target,
						running: undefined,
					}));
				}
				return;
			}
			const update: Update = JSON.parse(data);
			switch (update.status) {
				case "ready":
					setViewOnly(!!update.viewOnly);
					setShare({ phase: "ready" });
					ready();
					break;
				case "choose":
					setShare({ phase: "choosing", sources: update.sources ?? [] });
					break;
				case "cancelled":
					setAttempt((n) => n + 1);
					break;
				case "blocked":
					setShare({
						phase: "blocked",
						target: update.target,
						kind: update.kind,
						access: update.access,
					});
					break;
				case "shared":
				case "done":
					pending = update; // its screenshot follows
					break;
				case "running":
					setShare((prev) => ({
						...prev,
						running: { ...update, running: true },
					}));
					break;
				case "failed":
					add(update);
					setShare((prev) => ({ ...prev, running: undefined }));
					break;
				case "error":
					error = update.error ?? "";
					break;
			}
		};
		ws.onclose = () => {
			setCalls((prev) => prev.filter((call) => !call.preview));
			setShare({
				phase: "closed",
				error: error || "The connection closed. Sharing is off.",
			});
		};
		return () => {
			ws.onmessage = ws.onclose = null;
			ws.close();
			setCalls((prev) => prev.filter((call) => !call.preview));
			setShare({ phase: "connecting" });
		};
	}, [sessionId, attempt]);

	const send = (
		type: "pick" | "choose" | "system" | "check",
		source?: number,
	) => {
		const ws = socket.current;
		if (ws?.readyState === WebSocket.OPEN)
			ws.send(JSON.stringify({ type, source }));
	};
	return {
		share,
		viewOnly,
		calls,
		pick: () => {
			setShare({ phase: "picking" });
			send("pick");
		},
		choose: (source: number) => {
			setShare((prev) => ({ ...prev, chosen: source }));
			send("choose", source);
		},
		/** Picks with the system's own picker, which needs no screen access. */
		pickWithSystem: () => {
			setShare({ phase: "picking" });
			send("system");
		},
		check: () => send("check"),
		/** A new connection ends the share or pick and starts over. */
		reset: () => setAttempt((n) => n + 1),
	};
}
