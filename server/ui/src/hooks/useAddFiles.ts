import { useQueryClient } from "@tanstack/react-query";
import { useToast } from "../components/ui/Feedback";
import { addWorkspaceFile } from "../api/files";
import { composerGitQuery } from "../api/git";
import { queryKeys } from "../api/query";
import { hiddenFile } from "../state/fileClient";
import type { DroppedItem } from "../utils/fileDrag";

/** Copies dropped files and folders into a workspace folder. Returns the paths
 * they got, which differ from their names where those were taken.
 */
export function useAddFiles() {
	const toast = useToast();
	const queryClient = useQueryClient();
	return async (items: DroppedItem[], folder = ""): Promise<string[]> => {
		const added: string[] = [];
		try {
			for (const item of items) added.push(await addItem(item, folder));
		} catch (error) {
			toast({
				title: "Could not add files",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
		}
		if (added.length)
			void queryClient.invalidateQueries({
				queryKey: composerGitQuery.queryKey,
			});
		await queryClient.invalidateQueries({ queryKey: queryKeys.files.all });
		return added;
	};
}

async function addItem({ entry, file }: DroppedItem, folder: string) {
	const name = entry?.name ?? file!.name;
	const path = folder ? `${folder}/${name}` : name;
	if (!entry?.isDirectory)
		return addWorkspaceFile(path, file ?? (await entryFile(entry!)));
	const added = await addWorkspaceFile(`${path}/`);
	const reader = (entry as FileSystemDirectoryEntry).createReader();
	for (;;) {
		const batch = await new Promise<FileSystemEntry[]>((resolve, reject) =>
			reader.readEntries(resolve, reject),
		);
		if (!batch.length) return added;
		for (const child of batch)
			if (!hiddenFile(child.name)) await addItem({ entry: child }, added);
	}
}

function entryFile(entry: FileSystemEntry) {
	return new Promise<File>((resolve, reject) =>
		(entry as FileSystemFileEntry).file(resolve, reject),
	);
}
