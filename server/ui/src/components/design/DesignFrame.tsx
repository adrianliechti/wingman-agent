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
import { standalone } from "../../state/designExport";
import { parentFolder, readAssets } from "../../state/designFolder";
import { addToHead } from "../../state/designSource";
import { workspaceClient } from "../../state/workspaceClient";
import { errorText } from "../../utils/errorText";

export interface DesignFrameHandle {
	post: (message: object) => boolean;
	focus: () => void;
}

// A desktop window can share an older host while other sessions are active.
// Its /preview returns the saved HTML and never asks for the annotated page.
// Render the same bundle as an HTML download in an opaque, offline sandbox.
const offline = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline' data:; style-src 'unsafe-inline' data:; img-src data:; font-src data:; media-src data:; base-uri 'none'; form-action 'none'">`;

async function embeddedPage(path: string, html: string) {
	const read = readAssets(parentFolder(path));
	const problems = new Set<string>();
	const page = await standalone(html, async (file, as) => {
		try {
			return await read(file, as);
		} catch {
			problems.add(file + " could not be loaded.");
			return as === "text" ? "" : "data:,";
		}
	});
	return { html: addToHead(page, offline), problems: [...problems] };
}

// Only the local preview server can request the HTML. The embedded fallback
// receives it directly via srcDoc and never shares the application's origin.
const previewOrigin = /^http:\/\/(?:127\.0\.0\.1|localhost|\[::1\]):\d+$/;

export function DesignFrame({
	path,
	html,
	onMessage,
	ref,
	...props
}: Pick<
	ComponentPropsWithRef<"iframe">,
	"title" | "style" | "className" | "tabIndex"
> & {
	path: string;
	html: string;
	onMessage?: (event: MessageEvent, problems: string[]) => void;
	ref?: Ref<DesignFrameHandle>;
}) {
	const frame = useRef<HTMLIFrameElement>(null);
	const hosted = workspaceClient().scope.designPreview;
	const origin = useRef<string | undefined>(undefined);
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
			if (event.origin === location.origin || !previewOrigin.test(event.origin))
				return;
			if (event.data.type === "load") {
				origin.current = event.origin;
				target.postMessage({ html }, event.origin);
				return;
			}
			if (event.origin !== origin.current) return;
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
				const to = hosted ? origin.current : "*";
				if (!target || !to) return false;
				target.postMessage(message, to);
				return true;
			},
		}),
		[hosted],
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
