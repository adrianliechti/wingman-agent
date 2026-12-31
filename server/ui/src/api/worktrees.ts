import { fetchJSON } from "./http.ts";

const path = "/api/workspace/worktrees";

export type Worktree = {
	name: string;
	description?: string;
	path: string;
	branch: string;
	head: string;
	agent: boolean;
	inUse: boolean;
	current?: boolean;
	open?: boolean;
	changes: number;
	created: string;
};
export type WorktreeList = { origin?: string; items: Worktree[] };
export type WorktreeFile = {
	path: string;
	status: "A" | "M" | "D";
	before: string;
	after: string;
	beforeMode?: number;
	afterMode?: number;
	conflict?: string;
	identical?: boolean;
	omitted?: string;
};
export type WorktreePreview = {
	base: string;
	head: string;
	revision: string;
	outside: number;
	files: WorktreeFile[];
};
type ApplyResult = {
	applied: string[];
	conflicts?: { path: string; reason: string }[];
	warning?: string;
};

function post<T>(action: string, body: object, signal?: AbortSignal) {
	return fetchJSON<T>(`${path}/${action}`, {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(body),
		signal,
	});
}

export const listWorktrees = (signal?: AbortSignal) =>
	fetchJSON<WorktreeList>(path, { signal });

export const openWorktree = (name: string) =>
	post<{ path: string }>("open", { name });
export type NewWorktree = { name: string; base: string };
export const createWorktree = (
	{ name, base }: NewWorktree,
	attempt?: string,
	signal?: AbortSignal,
) =>
	post<{ path: string; instanceId: string }>(
		"create",
		{ name, base, attempt },
		signal,
	);
export const removeWorktree = (name: string) => post("remove", { name });
export const previewWorktree = (
	{ name, agent }: Worktree,
	signal?: AbortSignal,
) => post<WorktreePreview>("preview", { name, agent }, signal);
export const applyWorktree = (
	{ name, agent }: Worktree,
	revision: string,
	paths: string[],
) => post<ApplyResult>("apply", { name, agent, revision, paths });
export const discardWorktree = (name: string, head: string) =>
	post("discard", { name, head });
