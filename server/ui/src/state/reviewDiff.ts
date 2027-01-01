import { queryOptions } from "@tanstack/react-query";
import type { TurnFileChange } from "../api/turnReviews";
import { queryKeys } from "../api/query";
import type { DiffLayer, DiffSummary, GitFileStatus } from "../types/protocol";
import { unifiedDiff } from "./unifiedDiff";
import { workspaceClient } from "./workspaceClient";

export interface ReviewFile extends DiffSummary {
	key: string;
	git?: GitFileStatus;
	layer?: DiffLayer;
	recorded?: TurnFileChange;
}

export function reviewQuery(file: ReviewFile, channel?: string) {
	const { path } = file;
	const layer = file.git?.conflict ? undefined : file.layer;
	return queryOptions({
		queryKey: channel
			? ["comparison-file", channel, path]
			: queryKeys.diffs.list(layer, path),
		enabled: !file.recorded && !file.binary,
		gcTime: 30_000,
		queryFn: ({ signal }) => {
			const client = workspaceClient().changesets;
			return client.files(channel ?? client.layer(layer), path, true, signal);
		},
	});
}

export function recordedDiff(path: string, recorded: TurnFileChange) {
	const { before, after, beforeExists, afterExists, movedFrom } = recorded;
	return {
		original: before,
		modified: after,
		patch: unifiedDiff(
			beforeExists ? { path: movedFrom ?? path, content: before } : undefined,
			afterExists ? { path, content: after } : undefined,
		),
	};
}
