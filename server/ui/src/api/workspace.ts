import type { Bootstrap } from "../state/workspaceClient.ts";
import { queryOptions } from "@tanstack/react-query";
import { fetchJSON } from "./http.ts";
import { queryKeys } from "./query.ts";

export interface WorkspaceInfo extends Bootstrap {
	name: string;
	path: string;
	"window.sidebar.position": "left" | "right";
	platform: string;
	/** A private working directory that is saved and deleted with its session. */
	sessionFolder?: boolean;
	/** The host can share a window or display with a chat. */
	computer?: boolean;
	/** This computer can join the user's other devices. */
	relay?: boolean;
	/** Chats can open a browser tab. */
	browser?: boolean;
	/** Agents read the browser tab but do not control it. */
	browserViewOnly?: boolean;
}

export const workspaceQuery = queryOptions({
	queryKey: queryKeys.workspace,
	queryFn: ({ signal }) =>
		fetchJSON<WorkspaceInfo>("/api/workspace", { signal }),
});
