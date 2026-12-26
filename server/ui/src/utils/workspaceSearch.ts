import type { WorkspaceSearchMatch } from "../api/search";

export function workspaceSearchMatchID(
	path: string,
	match: WorkspaceSearchMatch,
): string {
	return `${path}\u0000${match.line}:${match.column}:${match.end_column}`;
}

export function searchSummary(count: number, files: number, truncated = false) {
	return (
		count +
		(truncated ? "+" : "") +
		(count === 1 && !truncated ? " match" : " matches") +
		" in " +
		files +
		(files === 1 ? " file" : " files")
	);
}
