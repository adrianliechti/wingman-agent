import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef } from "react";
import { isWorkspaceFileConflict } from "../api/files";
import { queryKeys } from "../api/query";
import { useToast } from "../components/ui/Feedback";
import {
	type Design,
	loadDesign,
	saveFile,
	withFile,
} from "../state/designFolder";
import { structure } from "../state/designSource";
import { errorText } from "../utils/errorText";

interface Step {
	path: string;
	before: string;
	after: string;
}

/** One design folder, kept current while the user and the agent both edit it. */
export function useDesign(path: string) {
	const client = useQueryClient();
	const toast = useToast();
	const queryKey = queryKeys.files.design(path);
	const query = useQuery({
		queryKey,
		queryFn: ({ signal }) =>
			loadDesign(path, client.getQueryData<Design>(queryKey), signal),
		staleTime: 0,
		refetchInterval: 1500,
	});
	const queue = useRef<Promise<unknown>>(Promise.resolve());
	const history = useRef<{ done: Step[]; undone: Step[] }>({
		done: [],
		undone: [],
	});

	/** Saves a change based on the version on screen, one after the other. */
	const change = (
		file: string,
		update: (source: string) => string,
		{
			live = false,
			record = true,
			version,
		}: { live?: boolean; record?: boolean; version?: number } = {},
	): Promise<void> => {
		const run = queue.current.then(async () => {
			const design = client.getQueryData<Design>(queryKey);
			const current = [design?.tokens, ...(design?.boards ?? [])].find(
				(item) => item?.path === file,
			);
			if (!current) return;
			// Element ids belong to the version they were read from.
			if (
				version !== undefined &&
				"version" in current &&
				current.version !== version
			) {
				toast({ title: "The page just changed, so your edit was not saved." });
				return;
			}
			const content = update(current.content);
			if (content === current.content) return;
			try {
				const { revision } = await saveFile(current, content);
				// A load that began before the save would restore the old version.
				await client.cancelQueries({ queryKey });
				client.setQueryData<Design>(
					queryKey,
					(latest) =>
						latest &&
						withFile(
							latest,
							{ path: file, content, revision },
							live && structure(content) === structure(current.content),
						),
				);
				if (record) {
					history.current.done.push({
						path: file,
						before: current.content,
						after: content,
					});
					history.current.undone = [];
				}
			} catch (error) {
				toast({
					title: isWorkspaceFileConflict(error)
						? "This file just changed, so your edit was not saved."
						: "Could not save the design",
					description: isWorkspaceFileConflict(error)
						? undefined
						: errorText(error),
					tone: "error",
				});
				// The artboard still shows the edit that was not saved.
				client.setQueryData<Design>(
					queryKey,
					(latest) => latest && withFile(latest, { ...current }, false),
				);
				await client.invalidateQueries({ queryKey });
			}
		});
		queue.current = run;
		return run;
	};

	const step = async (from: "done" | "undone", to: "done" | "undone") => {
		await queue.current;
		const last = history.current[from].pop();
		if (!last) return;
		const [expected, wanted] =
			from === "done" ? [last.after, last.before] : [last.before, last.after];
		let applied = false;
		await change(
			last.path,
			(source) => {
				applied = source === expected;
				return applied ? wanted : source;
			},
			{ record: false },
		);
		if (applied) history.current[to].push(last);
		else toast({ title: "The file has changed since that edit." });
	};

	return {
		design: query.data,
		/** The saved source, also right after a change. */
		source: (file: string) =>
			client
				.getQueryData<Design>(queryKey)
				?.boards.find((board) => board.path === file)?.content ?? "",
		error: query.error,
		change,
		undo: () => step("done", "undone"),
		redo: () => step("undone", "done"),
		refresh: () => client.invalidateQueries({ queryKey }),
	};
}
export type DesignEditor = ReturnType<typeof useDesign>;
