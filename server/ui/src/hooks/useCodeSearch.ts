import { useEffect, useMemo, useState } from "react";
import {
	streamWorkspaceSearch,
	type WorkspaceSearchFile,
	type WorkspaceSearchRequest,
} from "../api/search";
import type { ServerMessage } from "../types/protocol";

type Subscribe = (handler: (message: ServerMessage) => void) => () => void;

interface Results {
	request: WorkspaceSearchRequest;
	files: WorkspaceSearchFile[];
	loading: boolean;
	truncated?: boolean;
	error?: string;
}

// The dialog asks for a small sample. The file tree can show the full stream.
// Match the entire request before exposing hits, including during debounce.
export function useCodeSearch(
	{
		query,
		case_sensitive,
		whole_word,
		regex,
		include,
		exclude,
		limit,
	}: WorkspaceSearchRequest,
	subscribe: Subscribe,
) {
	const request = useMemo(
		() => ({
			query,
			case_sensitive,
			whole_word,
			regex,
			include,
			exclude,
			limit,
		}),
		[query, case_sensitive, whole_word, regex, include, exclude, limit],
	);
	const [result, setResult] = useState<Results>();
	useEffect(() => {
		if (!request.query) return;
		let controller: AbortController | undefined;
		let timer: number;
		function schedule() {
			controller?.abort();
			window.clearTimeout(timer);
			timer = window.setTimeout(() => {
				controller = new AbortController();
				const { signal } = controller;
				const files: WorkspaceSearchFile[] = [];
				let frame: number | undefined;
				const publish = (state: Partial<Results>) => {
					if (frame !== undefined) cancelAnimationFrame(frame);
					frame = undefined;
					if (!signal.aborted)
						setResult({
							request,
							files: files.slice(),
							loading: false,
							...state,
						});
				};
				void streamWorkspaceSearch(
					request,
					(file) => {
						files.push(file);
						// Thousands of files can arrive in one network chunk.
						// Copy the accumulated list at most once per paint.
						frame ??= requestAnimationFrame(() => publish({ loading: true }));
					},
					signal,
				)
					.then(({ truncated }) => publish({ truncated }))
					.catch((error: unknown) =>
						publish({
							error: error instanceof Error ? error.message : String(error),
						}),
					);
			}, 180);
		}
		schedule();
		const unsubscribe = subscribe((message) => {
			if (message.type === "files_changed") schedule();
		});
		return () => {
			window.clearTimeout(timer);
			controller?.abort();
			unsubscribe();
		};
	}, [request, subscribe]);
	const current: Results =
		result?.request === request
			? result
			: { request, files: [], loading: !!query };
	return current;
}
