import { isAbsolutePath, workspaceFileTarget } from "./workspacePath.ts";

const scheme = /^[a-z][a-z0-9+.-]*:/i;

// Preserve spaces in <file paths> and allow local file URIs through to our
// workspace resolver. Never pass file: or drive paths to the browser itself.
export function markdownUrl(
	raw: string,
	kind: "image" | "link",
	sanitized: string,
) {
	if (/^file:\//i.test(raw) || isAbsolutePath(raw)) return raw;
	// A line suffix on a root-level source file looks like a URI scheme.
	if (/^[\w.-]+\.\w+:\d+(?::\d+)?$/.test(raw)) return "./" + raw;
	if (
		kind === "image" &&
		/^data:image\/(?:png|jpeg|gif|webp|avif);base64,[a-z0-9+/]+={0,2}$/i.test(
			raw,
		)
	)
		return raw;
	if (!sanitized) return null;
	return scheme.test(sanitized) ? sanitized : raw;
}

export interface MarkdownFile {
	path: string;
	line?: number;
	column?: number;
}

// Web links and in-document anchors stay with the browser (undefined).
// A local path that cannot be resolved must not become a request to the
// app's own origin (null).
export function markdownFile(
	url: string,
	root: string,
	documentPath = "",
	origin = "",
): MarkdownFile | null | undefined {
	if (!url || url.startsWith("#") || url.startsWith("//")) return undefined;
	// A path copied from an older chat may already include this app's origin.
	const copied = !!origin && url.startsWith(origin + "/");
	if (copied) url = url.slice(origin.length);
	else if (/^file:/i.test(url)) {
		const local = /^file:(?:\/\/(?:localhost)?)?(\/[^/].*)$/i.exec(url);
		if (!local) return null;
		url = local[1];
	} else if (scheme.test(url) && !isAbsolutePath(url)) return undefined;

	// Parse location syntax before decoding so %23 and %3A in a filename
	// remain part of the filename.
	const [pathname, fragment = ""] = url.split("#", 2);
	const encoded = pathname.split("?", 1)[0];
	const suffix = /:(\d+)(?::(\d+))?$/.exec(encoded);
	let path: string;
	try {
		path = decodeURIComponent(encoded.slice(0, suffix?.index)).replaceAll(
			"\\",
			"/",
		);
	} catch {
		return null;
	}
	if (!path || path.includes("\0") || path.startsWith("//")) return null;
	if (/^\/[a-z]:\//i.test(path)) path = path.slice(1);
	if (!isAbsolutePath(path)) {
		const directory = documentPath.slice(0, documentPath.lastIndexOf("/") + 1);
		path = root + "/" + directory + path;
	}
	const target = workspaceFileTarget(path, root);
	if (!root || target.external || !target.path)
		return copied ? undefined : null;
	// Codex uses both file.ts:12:5 and file.ts#L12 for source locations.
	const location = /^L(\d+)(?:C(\d+))?(?:-L?\d+)?$/i.exec(fragment) ?? suffix;
	return {
		path: target.path,
		line: location ? Number(location[1]) : undefined,
		column: location?.[2] ? Number(location[2]) : undefined,
	};
}
