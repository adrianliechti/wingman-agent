import {
	type ComponentPropsWithRef,
	type Ref,
	useEffect,
	useEffectEvent,
	useImperativeHandle,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { designPreviewURL } from "../../api/files";
import { embeddedPage } from "../../state/embeddedPage";
import { workspaceClient } from "../../state/workspaceClient";
import { addToHead } from "../../state/designSource";
import { offline } from "../../state/embeddedPage";
import { errorText } from "../../utils/errorText";

export interface DesignFrameHandle {
	post: (message: object) => boolean;
	focus: () => void;
}

export function DesignFrame({
	path,
	html,
	onMessage,
	ref,
	...props
}: Pick<
	ComponentPropsWithRef<"iframe">,
	"title" | "style" | "className" | "tabIndex" | "loading"
> & {
	path: string;
	html: string;
	onMessage?: (event: MessageEvent, problems: string[]) => void;
	ref?: Ref<DesignFrameHandle>;
}) {
	const frame = useRef<HTMLIFrameElement>(null);
	// Only this workspace's isolated preview origin may request the HTML.
	// Older hosts without an origin use the offline sandbox.
	const origin = workspaceClient().scope.designPreview;
	const hosted =
		typeof origin === "string" && !!origin && origin !== location.origin;
	const [page, setPage] = useState<{ html: string; problems: string[] }>();
	useEffect(() => {
		if (hosted) return;
		let current = true;
		embeddedPage(path, html).then(
			(result) => {
				if (current) setPage(result);
			},
			(error) => {
				if (current)
					setPage({
						html: addToHead(html, offline),
						problems: [errorText(error)],
					});
			},
		);
		return () => {
			current = false;
		};
	}, [hosted, path, html]);

	const receive = useEffectEvent((event: MessageEvent) => {
		const target = frame.current?.contentWindow;
		if (!target || event.source !== target || !event.data) return;
		if (hosted) {
			if (event.origin !== origin) return;
			if (event.data.type === "load") {
				target.postMessage({ html }, origin);
				return;
			}
		} else if (event.origin !== "null") return;
		onMessage?.(event, page?.problems ?? []);
	});
	useLayoutEffect(() => {
		const listen = (event: MessageEvent) => receive(event);
		window.addEventListener("message", listen);
		return () => window.removeEventListener("message", listen);
	}, []);
	useImperativeHandle(
		ref,
		() => ({
			focus: () => frame.current?.focus(),
			post: (message) => {
				const target = frame.current?.contentWindow;
				if (!target) return false;
				target.postMessage(message, hosted ? origin : "*");
				return true;
			},
		}),
		[hosted, origin],
	);

	if (!hosted && !page) return null;
	return (
		<iframe
			{...props}
			ref={frame}
			src={hosted ? designPreviewURL(path) : undefined}
			srcDoc={page?.html}
			sandbox={hosted ? "allow-scripts allow-same-origin" : "allow-scripts"}
			referrerPolicy="no-referrer"
		/>
	);
}
