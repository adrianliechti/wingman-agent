import type { FileContent } from "../types/protocol";
import { markdownFile } from "./markdownFiles.ts";

const assetTypes: Record<string, string> = {
	png: "image/png",
	jpg: "image/jpeg",
	jpeg: "image/jpeg",
	gif: "image/gif",
	webp: "image/webp",
	avif: "image/avif",
	svg: "image/svg+xml",
	ico: "image/x-icon",
	woff: "font/woff",
	woff2: "font/woff2",
	ttf: "font/ttf",
	otf: "font/otf",
	css: "text/css",
};

export function assetType(path: string): string | undefined {
	const ext = path.split(".").pop()?.toLowerCase() ?? "";
	return Object.hasOwn(assetTypes, ext) ? assetTypes[ext] : undefined;
}

export function sessionAssetPath(value: string, source: string) {
	if (!value || /^(?:[a-z][\w+.-]*:|\/\/|#)|[\\\p{Cc}]/iu.test(value)) return;
	const path = markdownFile(
		value.startsWith("/") ? "/workspace" + value : value,
		"/workspace",
		source,
	)?.path;
	if (path && assetType(path)) return path;
}

export function svgURL(file: FileContent) {
	return assetType(file.path) === "image/svg+xml" && file.content
		? "data:image/svg+xml;charset=utf-8," + encodeURIComponent(file.content)
		: "";
}
