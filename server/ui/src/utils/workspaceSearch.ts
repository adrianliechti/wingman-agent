import type { WorkspaceSearchMatch } from "../api/search";

export function workspaceSearchMatchID(
	path: string,
	match: WorkspaceSearchMatch,
): string {
	return `${path}\u0000${match.line}:${match.column}:${match.end_column}`;
}
