import { useQuery } from "@tanstack/react-query";
import { queryKeys } from "../api/query";
import type { FileContent } from "../types/protocol";
import { workspaceClient } from "../state/workspaceClient";
import { sessionAssetPath, assetType } from "../utils/sessionFiles";

// An opaque sandbox cannot load the parent origin's blob URLs. Only inside
// the temporary HTML document, embed the allowed assets as data URLs.
function inlineAsset(item: FileContent) {
	const type = assetType(item.path);
	const blob =
		item.blob?.slice(0, item.size, type) ??
		new Blob([item.content ?? ""], { type });
	return new Promise<string>((resolve, reject) => {
		const reader = new FileReader();
		reader.onload = () => resolve(String(reader.result));
		reader.onerror = () => reject(reader.error);
		reader.readAsDataURL(blob);
	});
}

// A relay session has no local preview server. Resolve its static assets in
// a detached document, then render with an opaque origin and no scripts.
async function sessionHTML(
	directory: string,
	file: FileContent,
	signal: AbortSignal,
) {
	const files = workspaceClient().files;
	const doc = document.implementation.createHTMLDocument("");
	doc.documentElement.innerHTML = file.content ?? "";
	doc
		.querySelectorAll(
			"script,base,meta,iframe,frame,object,embed,link:not([rel~=stylesheet]),template",
		)
		.forEach((node) => node.remove());
	doc
		.querySelectorAll("[href]:not(link),[srcset],[ping],[action]")
		.forEach((node) => {
			for (const name of ["href", "srcset", "ping", "action"])
				node.removeAttribute(name);
		});

	// Bound both the number of relay reads and the expanded HTML size.
	let remaining = 24 * 1024 * 1024;
	const seen = new Map<string, string>();
	async function asset(
		raw: string,
		source: string,
		depth = 0,
	): Promise<string> {
		if (/^(data:|#)/i.test(raw)) return raw;
		const path = sessionAssetPath(raw.trim(), source);
		if (!path || depth > 4 || remaining <= 0) return "";
		signal.throwIfAborted();
		if (!seen.has(path)) {
			if (seen.size >= 64) return "";
			seen.set(path, "");
			try {
				const item = await files.read(path, signal, undefined, directory);
				if (item.size > remaining) return "";
				if (/\.css$/i.test(path) && item.content)
					item.content = await css(item.content, path, depth + 1);
				seen.set(path, await inlineAsset(item));
			} catch {
				signal.throwIfAborted();
				// A missing asset should not hide the rest of the document.
			}
		}
		const url = seen.get(path) ?? "";
		remaining -= url.length;
		return remaining < 0 ? "" : url;
	}

	async function css(text: string, source: string, depth: number) {
		const references =
			/url\(\s*(?:"([^"]*)"|'([^']*)'|([^)'"]+))\s*\)|@import\s+["']([^"']+)["']/gi;
		let result = "",
			offset = 0;
		for (const match of text.matchAll(references)) {
			const url = await asset(
				match[1] ?? match[2] ?? match[3] ?? match[4],
				source,
				depth,
			);
			result += text.slice(offset, match.index);
			result +=
				(match[4] ? "@import " : "") +
				'url("' +
				url.replaceAll('"', "%22") +
				'")';
			offset = match.index + match[0].length;
		}
		return result + text.slice(offset);
	}

	for (const element of doc.querySelectorAll(
		"link[href],img[src],style,[style]",
	)) {
		const attr = element.localName === "link" ? "href" : "src";
		const src = element.getAttribute(attr);
		if (src) {
			const url = await asset(src, file.path);
			if (url) element.setAttribute(attr, url);
			else element.removeAttribute(attr);
		}
		if (element.localName === "style")
			element.textContent = await css(element.textContent ?? "", file.path, 0);
		const style = element.getAttribute("style");
		if (style) element.setAttribute("style", await css(style, file.path, 0));
	}
	const policy = doc.createElement("meta");
	policy.httpEquiv = "Content-Security-Policy";
	policy.content =
		"default-src 'none'; style-src 'unsafe-inline' data:; img-src data:; font-src data:; base-uri 'none'; form-action 'none'";
	doc.head.prepend(policy);
	return "<!doctype html>" + doc.documentElement.outerHTML;
}

export function SessionHTML({
	directory,
	file,
}: {
	directory: string;
	file: FileContent;
}) {
	const preview = useQuery({
		queryKey: [
			...queryKeys.files.content(file.path, directory),
			"preview",
			file.revision,
		],
		queryFn: ({ signal }) => sessionHTML(directory, file, signal),
		gcTime: 0,
	});
	if (!preview.data)
		return (
			<p role="status" className="p-4 text-[13px] text-fg-muted">
				{preview.error?.message || "Loading preview…"}
			</p>
		);
	return (
		<iframe
			srcDoc={preview.data}
			title={"Preview of " + file.path}
			sandbox=""
			referrerPolicy="no-referrer"
			className="h-full w-full border-0 bg-white"
		/>
	);
}
