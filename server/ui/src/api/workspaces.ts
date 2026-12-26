import { fetchJSON, fetchOK } from "./http.ts";

export function listRecentFolders(
	signal?: AbortSignal,
): Promise<string[] | null> {
	return fetchJSON("/app/workspaces", { signal });
}

export function removeRecentFolder(path: string): Promise<string[] | null> {
	return fetchJSON("/app/workspaces/remove", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ path }),
	});
}

export async function openSessionFolder(signal?: AbortSignal): Promise<string> {
	const { path } = await fetchJSON<{ path: string }>("/app/workspaces/new", {
		method: "POST",
		signal,
	});
	return path;
}

export async function chooseWorkspaceFolder(
	signal?: AbortSignal,
): Promise<string | undefined> {
	const result = await fetchJSON<{ path?: string }>("/app/folder", {
		signal,
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: "{}",
	});
	return result.path;
}

/** Opens another desktop window with a fresh session. */
export async function openNewWindow(): Promise<void> {
	await fetchOK("/app/window", { method: "POST" });
}

/** Opens a folder in the desktop app's host, beside the folders already open. */
export async function openWorkspace(
	path: string,
	signal?: AbortSignal,
): Promise<void> {
	await fetchOK("/app/workspaces/open", {
		signal,
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ path }),
	});
}
