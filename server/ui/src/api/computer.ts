import { queryOptions } from "@tanstack/react-query";
import { chatPath } from "../state/workspaceClient.ts";
import type { ComputerCall } from "../utils/computerFrames.ts";
import { fetchJSON, workspaceURL } from "./http.ts";
import { queryKeys } from "./query.ts";

const historyPath = (sessionId: string) =>
	`${chatPath(sessionId)}/computer/history`;

export const computerHistoryQuery = (sessionId: string) =>
	queryOptions({
		queryKey: queryKeys.computer(sessionId),
		queryFn: ({ signal }) =>
			fetchJSON<ComputerCall[]>(historyPath(sessionId), { signal }),
	});

export const computerScreenshotURL = (sessionId: string, callId: string) =>
	workspaceURL(`${historyPath(sessionId)}/${encodeURIComponent(callId)}`);
