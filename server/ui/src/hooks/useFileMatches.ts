import { useEffect, useMemo, useState } from "react";
import type { FileSearch } from "../api/search";
import {
	findInFile,
	type FindResult,
	type Occurrence,
} from "../utils/findInFile";

// Large files and user-supplied regexes run off the UI thread. Stop the
// worker on a query change, timeout, or close, including a slow RegExp.
export function useFileMatches(
	content: string,
	find: FileSearch | null,
	line?: number,
	column?: number,
) {
	const asyncSearch = !!find?.query && (find.regex || content.length > 160_000);
	const [last, setLast] = useState<{
		content: string;
		find: FileSearch;
		result: FindResult;
	}>();
	useEffect(() => {
		if (!asyncSearch || !find) return;
		const worker = new Worker(
			new URL("../utils/find.worker.ts", import.meta.url),
			{ type: "module" },
		);
		function stop() {
			clearTimeout(timeout);
			worker.terminate();
		}
		const finish = (result: FindResult) => {
			stop();
			setLast({ content, find, result });
		};
		const timeout = window.setTimeout(
			() => finish({ hits: [], error: "Search timed out" }),
			1500,
		);
		worker.onmessage = (event: MessageEvent<FindResult>) => finish(event.data);
		worker.onerror = () =>
			finish({ hits: [], error: "Could not search this file" });
		worker.postMessage({ content, find });
		return stop;
	}, [asyncSearch, content, find]);
	return useMemo(() => {
		let result: FindResult | undefined = !find?.query
			? { hits: [] }
			: asyncSearch
				? last?.content === content && last.find === find
					? last.result
					: undefined
				: findInFile(content, find);
		// The workspace uses Go regex syntax. If the browser cannot reproduce
		// the selected result, show that exact range until the query is edited.
		let workspaceOnly = false;
		const endColumn = find?.endColumn;
		if (
			result &&
			find?.regex &&
			line &&
			column &&
			endColumn &&
			!result.hits.some(
				(hit) =>
					hit.line === line &&
					hit.start === column - 1 &&
					hit.end === endColumn - 1,
			)
		) {
			workspaceOnly = true;
			result = { hits: [{ line, start: column - 1, end: endColumn - 1 }] };
		}
		const lines = new Map<number, Occurrence[]>();
		for (const hit of result?.hits ?? []) {
			let group = lines.get(hit.line);
			if (!group) lines.set(hit.line, (group = []));
			group.push(hit);
		}
		return {
			...result,
			hits: result?.hits ?? [],
			pending: !result,
			lines,
			workspaceOnly,
		};
	}, [asyncSearch, content, find, last, line, column]);
}
