import {
	Code,
	File,
	Image,
	StickyNote,
	Sheet,
	Presentation,
	FileText,
	FileJson,
} from "lucide-react";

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
			: /\.(csv|tsv|psv|parquet|parq|pq|xls[xm]?|xlt[xm]|ods)$/i.test(path)
				? Sheet
				: /\.(ppt[xm]?|pps[xm]|pot[xm]|odp)$/i.test(path)
					? Presentation
					: /\.(pdf|doc[xm]?|dot[xm]|rtf|odt|epub)$/i.test(path)
						? FileText
						: /\.(json[lc]?|ndjson|ndjon|jsonlines|geojson|topojson|ipynb)$/i.test(
									path,
							  )
							? FileJson
							: languageForPath(path) === "plaintext"
								? File
								: Code;
	return (
		<Icon size={size} className={`shrink-0 ${className}`} aria-hidden="true" />
	);
}
