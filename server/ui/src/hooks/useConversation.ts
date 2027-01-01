import { useCallback, useLayoutEffect, useRef, useState } from "react";
import type { ComposerDraft } from "../state/composerDraft.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { base64PCM, openConversationAudio } from "./conversationAudio.ts";
import { meterLevel } from "./useVoiceInput.ts";

type Audio = Awaited<ReturnType<typeof openConversationAudio>>;
type Active = {
	abort: AbortController;
	socket?: WebSocket;
	audio?: Audio;
	onAudio?: (pcm: Uint8Array, amplitude: number) => void;
	timeout?: ReturnType<typeof setTimeout>;
	playback?: ReturnType<typeof setTimeout>;
};

// A worktree replaces the workspace and mounts a new composer. Hand off the
// microphone opened by the click, never a live socket or a persisted request.
const receivers = new WeakMap<ComposerDraft, (active: Active) => void>();
export type VoiceStart = {
	signal: AbortSignal;
	detach: () => (destination: ComposerDraft) => void;
};

export function useConversation({
	backend,
	owner,
	getSession,
	onError,
	onNotice,
}: {
	backend: string;
	owner: ComposerDraft;
	getSession: (voice: VoiceStart) => Promise<string | undefined>;
	onError: (error: Error) => void;
	onNotice: (message: string) => void;
}) {
	const [phase, setPhase] = useState<
		"idle" | "connecting" | "listening" | "speaking"
	>("idle");
	const [muted, setMuted] = useState(false);
	const level = useRef(0);
	const current = useRef<Active | null>(null);
	const callbacks = useRef({ getSession, onError, onNotice });
	useLayoutEffect(() => {
		callbacks.current = { getSession, onError, onNotice };
	});
	const stop = useCallback(() => {
		const active = current.current;
		current.current = null;
		clearTimeout(active?.timeout);
		clearTimeout(active?.playback);
		active?.abort.abort();
		active?.audio?.close();
		active?.socket?.close();
		setPhase("idle");
		setMuted(false);
	}, []);
	const start = useCallback(
		async (active: Active = { abort: new AbortController() }) => {
			if (current.current) {
				active.abort.abort();
				return;
			}
			current.current = active;
			setPhase("connecting");
			level.current = 0;
			const client = workspaceClient();
			let ready = false;
			const fail = (error: unknown) => {
				if (current.current !== active) return;
				stop();
				callbacks.current.onError(
					error instanceof Error ? error : new Error(String(error)),
				);
			};
			let detached = false;
			try {
				const audio =
					active.audio ??
					(await openConversationAudio(
						(pcm, amplitude) => active.onAudio?.(pcm, amplitude),
						active.abort.signal,
					));
				if (current.current !== active) {
					audio.close();
					return;
				}
				active.audio = audio;
				// Permission prompts are user-controlled and may stay open for
				// longer than the network connection timeout.
				active.timeout = setTimeout(
					() => fail(new Error("Voice conversation did not connect.")),
					30_000,
				);
				const session = await callbacks.current.getSession({
					signal: active.abort.signal,
					detach() {
						active.abort.signal.throwIfAborted();
						clearTimeout(active.timeout);
						current.current = null;
						detached = true;
						return (destination) => {
							const receive = receivers.get(destination);
							if (!receive || !detached) return;
							detached = false;
							receive(active);
						};
					},
				});
				if (current.current !== active) return;
				if (!session) return stop();
				active.onAudio = (pcm, amplitude) => {
					if (
						!ready ||
						current.current !== active ||
						active.socket?.readyState !== WebSocket.OPEN
					)
						return;
					if (active.socket.bufferedAmount > 1 << 20) {
						fail(new Error("Voice connection cannot keep up."));
						return;
					}
					active.socket.send(
						JSON.stringify({ type: "audio", audio: base64PCM(pcm) }),
					);
					level.current = meterLevel(amplitude);
				};
				const url = new URL(
					client.http.workspaceURL(
						`/api/v2/chats/${encodeURIComponent(session)}/conversation`,
					),
					location.href,
				);
				url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
				const socket = new WebSocket(url);
				active.socket = socket;
				socket.onmessage = (message) => {
					if (current.current !== active) return;
					try {
						const event = JSON.parse(message.data);
						switch (event.type) {
							case "ready":
								ready = true;
								clearTimeout(active.timeout);
								setPhase("listening");
								break;
							case "audio":
								if (!ready) return;
								clearTimeout(active.playback);
								audio.play(
									event.audio,
									event.item_id,
									event.content_index ?? 0,
								);
								setPhase("speaking");
								break;
							case "audio_done":
								active.playback = setTimeout(() => {
									if (current.current === active) setPhase("listening");
								}, audio.remainingMS());
								break;
							case "interrupted": {
								clearTimeout(active.playback);
								for (const position of audio.interrupt())
									socket.send(
										JSON.stringify({ type: "truncate", ...position }),
									);
								setPhase("listening");
								break;
							}
							case "error":
								fail(new Error(event.message));
								break;
							case "notice":
								callbacks.current.onNotice(event.message);
								break;
						}
					} catch (error) {
						fail(error);
					}
				};
				socket.onerror = () =>
					fail(new Error("Could not connect the voice conversation."));
				socket.onclose = () => {
					if (current.current === active)
						fail(new Error("Voice conversation disconnected."));
				};
			} catch (error) {
				fail(error);
			} finally {
				// Rendering could have failed between detaching and mounting the new chat.
				if (detached) active.abort.abort();
			}
		},
		[stop],
	);
	const toggleMuted = () =>
		setMuted((value) => {
			current.current?.audio?.mute(!value);
			return !value;
		});
	useLayoutEffect(() => {
		receivers.set(owner, start);
		return () => {
			receivers.delete(owner);
			stop();
		};
	}, [backend, owner, start, stop]);
	return { phase, muted, level, start, stop, toggleMuted };
}
