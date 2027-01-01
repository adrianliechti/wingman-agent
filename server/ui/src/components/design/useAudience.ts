import { useEffect, useEffectEvent, useRef } from "react";
import type { Board } from "../../state/designFolder";
import { setSpeakerNotes } from "../../state/designSource";
import { embeddedPage } from "../../state/embeddedPage";

export function useAudience(
	id: string | undefined,
	board: Board | undefined,
	assets: number,
	navigate: (key: string) => void,
) {
	const channel = useRef<BroadcastChannel | null>(null);
	const press = useEffectEvent(navigate);
	useEffect(() => {
		if (!id) return;
		const bus = new BroadcastChannel("wingman-audience-" + id);
		channel.current = bus;
		const end = () => bus.postMessage("end");
		window.addEventListener("pagehide", end);
		return () => {
			window.removeEventListener("pagehide", end);
			end();
			bus.close();
			channel.current = null;
		};
	}, [id]);
	const path = board?.path,
		content = board?.content,
		width = board?.width,
		height = board?.height;
	useEffect(() => {
		const bus = channel.current;
		if (!bus || !path || !width || !height || !content) return;
		let active = true;
		let slide:
			| { html: string; width: number; height: number }
			| "error"
			| undefined;
		bus.onmessage = ({ data }) => {
			if (data === "ready" && slide) bus.postMessage(slide);
			if (typeof data?.key === "string") press(data.key);
		};
		embeddedPage(path, setSpeakerNotes(content, "")).then(
			({ html }) => {
				if (active) bus.postMessage((slide = { html, width, height }));
			},
			() => {
				if (active) bus.postMessage((slide = "error"));
			},
		);
		return () => {
			active = false;
			bus.onmessage = null;
		};
	}, [id, path, content, width, height, assets]);
}
