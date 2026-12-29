import { fetchJSON, workspaceURL } from "./http.ts";
import { queryOptions } from "@tanstack/react-query";
import type { FileContent } from "../types/protocol";
import { queryKeys } from "./query.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { resourceErrorCode } from "../state/fileClient.ts";

export interface FileHit {
	path: string;
	name: string;
}

export function workspaceFilePreviewURL(path: string): string {
	// The preview server of another computer listens only there.
	const kind = workspaceClient().scope.device ? "content" : "preview";
	return workspaceURL(`/${kind}?path=${encodeURIComponent(path)}`);
}

/** An empty page at the file's address that shows the HTML its canvas sends. */
export function designPreviewURL(path: string): string {
	return workspaceURL(`/preview?design=1&path=${encodeURIComponent(path)}`);
}

export function workspaceFileDownloadURL(path: string): string {
	return workspaceURL(`/content?path=${encodeURIComponent(path)}`);
}

/** Adds a file, or a folder if the path ends in a slash. Returns its path, which
 * has a suffix if the name was taken.
 */
export async function addWorkspaceFile(
	path: string,
	content?: File,
): Promise<string> {
	const added = await fetchJSON<{ path: string }>(
		`/content?path=${encodeURIComponent(path)}`,
		{ method: "POST", body: content },
	);
	return added.path;
}

export function isWorkspaceFileConflict(error: unknown): boolean {
	return [-32010, -32011].includes(resourceErrorCode(error) ?? 0);
}

export interface CreateFileOptions {
	content?: string;
	directory?: boolean;
}

export async function deleteWorkspaceFile(path: string): Promise<void> {
	await workspaceClient().files.delete(path);
}
export async function moveWorkspaceFile(
	from: string,
	to: string,
): Promise<void> {
	await workspaceClient().files.move(from, to);
}
export async function copyWorkspaceFile(
	from: string,
	to: string,
): Promise<void> {
	await workspaceClient().files.copy(from, to);
}
export function getAbsoluteWorkspacePath(path: string): Promise<string> {
	return workspaceClient().files.absolutePath(path);
}
export async function revealWorkspaceFile(path: string): Promise<void> {
	await workspaceClient().files.reveal(path);
}
export const fileQueries = {
	tree: (path: string, directory?: string) =>
		queryOptions({
			queryKey: queryKeys.files.tree(path, directory),
			queryFn: ({ signal }) =>
				workspaceClient().files.list(path, signal, directory),
			...(directory ? { staleTime: 0, gcTime: 0, retry: false } : {}),
		}),
	search: (query: string) =>
		queryOptions({
			queryKey: queryKeys.files.search(query),
			queryFn: ({ signal }) => workspaceClient().files.search(query, signal),
		}),
};
export function createWorkspaceFile(
	path: string,
	options: CreateFileOptions = {},
): Promise<FileContent | null> {
	return workspaceClient().files.create(path, options);
}
