import { Code, File, Image, StickyNote } from "lucide-react";
import { languageForPath } from "../../state/fileClient";

/** One quiet icon per kind of file, shared by every file list. */
export function FileIcon({
	path,
	size = 14,
	className = "text-fg-muted",
}: {
	path: string;
	size?: number;
	className?: string;
}) {
	const Icon = /\.(md|mdx|markdown|rst)$/i.test(path)
		? StickyNote
		: /\.(png|jpe?g|gif|webp|avif|bmp|ico|svg)$/i.test(path)
			? Image
			: languageForPath(path) === "plaintext"
				? File
				: Code;
	return (
		<Icon size={size} className={`shrink-0 ${className}`} aria-hidden="true" />
	);
}
