import type { Bootstrap } from "../state/workspaceClient.ts";
import type { ShellEntry } from "../types/protocol.ts";
import { queryOptions } from "@tanstack/react-query";
import { fetchJSON } from "./http.ts";
import { queryKeys } from "./query.ts";

export interface WorkspaceInfo extends Bootstrap {
	name: string;
	path: string;
	shells: ShellEntry[];
	"window.terminal.position": "tab" | "bottom";
	"window.sidebar.position": "left" | "right";
	platform: string;
	/** A temporary chat's, which the host removes once no window shows it. */
	temporary?: boolean;
}

export const workspaceQuery = queryOptions({
	queryKey: queryKeys.workspace,
	queryFn: ({ signal }) =>
		fetchJSON<WorkspaceInfo>("/api/workspace", { signal }),
});
