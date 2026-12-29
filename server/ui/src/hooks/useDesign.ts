import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef } from "react";
import { isWorkspaceFileConflict } from "../api/files";
import { queryKeys } from "../api/query";
import { useToast } from "../components/ui/Feedback";
import { type Design, loadDesign, withFile } from "../state/designFolder";
import { structure } from "../state/designSource";
import { workspaceClient } from "../state/workspaceClient";
import { errorText } from "../utils/errorText";

interface Step {
	path: string;
	before: string;
	after: string;
}

interface EditOptions {
	live?: boolean;
	mode?: "edit" | "placement" | "replay";
	version?: number;
	revision?: string;
}

/** One design folder, kept current while the user and the agent both edit it. */
export function useDesign(path: string, visible: boolean) {
	const client = useQueryClient();
	const files = workspaceClient().files;
	const toast = useToast();
	const queryKey = queryKeys.files.design(path);
	const snapshot = () => client.getQueryData<Design>(queryKey);
	const query = useQuery({
		queryKey,
		enabled: visible,
		queryFn: ({ signal }) => loadDesign(path, snapshot(), signal),
		staleTime: 0,
		refetchInterval: 1500,
	});
	const queue = useRef<Promise<unknown>>(Promise.resolve());
	const history = useRef<{ done: Step[]; undone: Step[] }>({
		done: [],
		undone: [],
	});

	const enqueue = (work: () => Promise<boolean>) => {
		const run = queue.current.then(work).catch((error) => {
			toast({
				title: "Could not edit the design",
				description: errorText(error),
				tone: "error",
			});
			return false;
		});
		queue.current = run;
		return run;
	};
	const fileAt = (file: string) => {
		const design = snapshot();
		return design?.tokens?.path === file
			? design.tokens
			: design?.boards.find((board) => board.path === file);
	};

	/** Element ids belong to a rendered version. A delayed token change also
	 * belongs to the stylesheet the user saw when they moved the control. */
	const save = async (
		file: string,
		update: (source: string) => string,
		{ live = false, mode = "edit", version, revision }: EditOptions = {},
	) => {
		const current = fileAt(file);
		if (
			!current ||
			(version !== undefined &&
				(!("version" in current) || current.version !== version)) ||
			(revision !== undefined && current.revision !== revision)
		) {
			toast({ title: "The file just changed, so your edit was not saved." });
			return false;
		}
		const content = update(current.content);
		if (content === current.content) return true;
		try {
			const saved = await files.write({
				path: file,
				content,
				revision: current.revision,
			});
			// A load that began before the save would restore the old version.
			await client.cancelQueries({ queryKey });
			const keepFrame =
				live &&
				(!("version" in current) ||
					structure(content) === structure(current.content));
			// A completed refresh may have already seen this write, or even a
			// subsequent agent edit. Keep its content and file stamps together.
			if (fileAt(file)?.revision === current.revision)
				client.setQueryData<Design>(
					queryKey,
					(latest) =>
						latest &&
						withFile(
							latest,
							{ path: file, content, revision: saved.revision },
							keepFrame,
						),
				);
			if (mode === "edit") {
				history.current.done.push({
					path: file,
					before: current.content,
					after: content,
				});
				history.current.undone = [];
			} else if (mode === "placement") {
				// Saving the initial automatic position isn't a user edit. Carry
				// it through prior text/style edits so they can still be undone.
				for (const stack of [history.current.done, history.current.undone]) {
					for (const step of stack) {
						if (step.path !== file) continue;
						step.before = update(step.before);
						step.after = update(step.after);
					}
				}
			}
			return true;
		} catch (error) {
			const conflict = isWorkspaceFileConflict(error);
			toast({
				title: conflict
					? "This file just changed, so your edit was not saved."
					: "Could not save the design",
				description: conflict ? undefined : errorText(error),
				tone: "error",
			});
			// Remove the unsaved live preview without restoring stale source over
			// a newer version the watcher may already have loaded.
			client.setQueryData<Design>(queryKey, (latest) =>
				latest && fileAt(file)?.revision === current.revision
					? withFile(latest, current, false)
					: latest,
			);
			await client.invalidateQueries({ queryKey });
			return false;
		}
	};
	const change = (
		file: string,
		update: (source: string) => string,
		options?: EditOptions,
	) => enqueue(() => save(file, update, options));

	// Pick the step and move it between stacks inside the same queue as writes.
	// A failed undo must not become a successful redo.
	const step = (from: "done" | "undone", to: "done" | "undone") =>
		enqueue(async () => {
			const last = history.current[from].at(-1);
			if (!last) return false;
			const [expected, wanted] =
				from === "done" ? [last.after, last.before] : [last.before, last.after];
			if (fileAt(last.path)?.content !== expected) {
				history.current[from].pop();
				toast({ title: "The file has changed since that edit." });
				return false;
			}
			if (!(await save(last.path, () => wanted, { mode: "replay" })))
				return false;
			history.current[from].pop();
			history.current[to].push(last);
			return true;
		});

	return {
		design: query.data,
		source: (file: string) => fileAt(file)?.content ?? "",
		boardAt: (file: string) =>
			snapshot()?.boards.find((board) => board.path === file),
		error: query.error,
		change,
		saved: () => queue.current,
		undo: () => step("done", "undone"),
		redo: () => step("undone", "done"),
		refresh: () => client.invalidateQueries({ queryKey }),
	};
}
