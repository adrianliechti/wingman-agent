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
