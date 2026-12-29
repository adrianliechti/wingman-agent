export type DataFormat =
	| "json"
	| "jsonc"
	| "jsonl"
	| "yaml"
	| "toml"
	| "xml"
	| "csv"
	| "tsv"
	| "psv";

export type TextPreviewKind = "html" | "markdown" | "svg" | DataFormat;
export type FileView = "code" | "preview";

export function textPreviewKind(path: string): TextPreviewKind | null {
	const extension = /\.([^./]+)$/.exec(path)?.[1].toLowerCase();
	switch (extension) {
		case "html":
		case "htm":
			return "html";
		case "md":
		case "markdown":
			return "markdown";
		case "geojson":
		case "topojson":
		case "ipynb":
			return "json";
		case "ndjon":
		case "ndjson":
		case "jsonlines":
			return "jsonl";
		case "svg":
		case "json":
		case "jsonc":
		case "jsonl":
		case "toml":
		case "xml":
		case "csv":
		case "tsv":
		case "psv":
			return extension;
		case "yaml":
		case "yml":
			return "yaml";
		default:
			return null;
	}
}
export function isDelimited(
	kind: TextPreviewKind | null,
): kind is "csv" | "tsv" | "psv" {
	return kind === "csv" || kind === "tsv" || kind === "psv";
}
export function defaultFileView(path: string): FileView {
	const kind = textPreviewKind(path);
	return kind === "svg" ||
		kind === "markdown" ||
		kind === "jsonl" ||
		isDelimited(kind)
		? "preview"
		: "code";
}
export function previewLabel(kind: TextPreviewKind) {
	switch (kind) {
		case "html":
			return "Show browser preview";
		case "markdown":
			return "Show Markdown preview";
		case "svg":
			return "Show image preview";
		default:
			return isDelimited(kind) || kind === "jsonl"
				? "Show table preview"
				: "Show data preview";
	}
}
export function binaryPreviewKind(
	path: string,
	mime: string,
	extensions?: string[],
) {
	const extension = /\.([^./]+)$/.exec(path)?.[1].toLowerCase() ?? "";
	if (
		extensions &&
		(extensions.includes(extension) || mime === "application/pdf")
	)
		return "document";
	if (
		["parquet", "parq", "pq"].includes(extension) ||
		mime === "application/vnd.apache.parquet"
	)
		return "parquet";
	if (["odt", "ods", "odp", "rtf", "epub", "eml", "msg"].includes(extension))
		return "extract";
	return null;
}
