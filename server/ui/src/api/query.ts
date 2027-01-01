import { QueryClient, type QueryKey } from "@tanstack/react-query";
import type { ServerMessage } from "../types/protocol";

export const queryKeys = {
	all: ["server"] as const,
	workspace: ["server", "workspace"] as const,
	worktrees: ["server", "worktrees"] as const,
	settings: ["server", "settings"] as const,
	usage: {
		desktop: ["server", "usage", "desktop"] as const,
		chat: (id: string) => ["server", "usage", "chat", id] as const,
	},
	skills: {
		all: ["server", "skills"] as const,
		list: ["server", "skills", "list"] as const,
	},
	chatCommands: {
		all: ["server", "chat-commands"] as const,
		list: (sessionId?: string, inline = false) =>
			["server", "chat-commands", sessionId ?? "", inline] as const,
	},
	mcp: ["server", "mcp"] as const,
	missingLogin: (agent: string) => ["server", "missing-login", agent] as const,
	terminals: {
		all: ["server", "terminals"] as const,
		list: ["server", "terminals", "list"] as const,
	},
	diffs: {
		all: ["server", "diffs"] as const,
		list: (layer?: string, path?: string) =>
			["server", "diffs", "list", layer ?? "", path ?? ""] as const,
	},
	git: {
		all: ["server", "git"] as const,
		status: ["server", "git", "status"] as const,
		history: ["server", "git", "history"] as const,
		branches: ["server", "git", "branches"] as const,
		compare: (base: string, head: string, mode: string) =>
			["server", "git", "compare", base, head, mode] as const,
		comparisons: ["server", "git", "compare"] as const,
	},
	files: {
		all: ["server", "files"] as const,
		content: (path: string, directory?: string) =>
			["server", "files", "content", path, directory] as const,
		tree: (path: string, directory?: string) =>
			["server", "files", "tree", path, directory] as const,
		search: (query: string) => ["server", "files", "search", query] as const,
		designs: ["server", "files", "designs"] as const,
		design: (path: string) => ["server", "files", "design", path] as const,
	},
	/** Project scans are refreshed explicitly, never by file events or reconnects. */
	taggedDesigns: ["tagged-designs"] as const,
	computer: (sessionId: string) => ["server", "computer", sessionId] as const,
	tasks: {
		all: ["server", "tasks"] as const,
		session: (sessionId: string) => ["server", "tasks", sessionId] as const,
		list: (sessionId: string) =>
			["server", "tasks", sessionId, "list"] as const,
		schedules: (sessionId: string) =>
			["server", "tasks", sessionId, "schedules"] as const,
		detail: (sessionId: string, taskId: string) =>
			["server", "tasks", sessionId, "detail", taskId] as const,
	},
} satisfies Record<
	string,
	QueryKey | Record<string, unknown> | ((...args: never[]) => QueryKey)
>;

export const createServerQueryClient = () =>
	new QueryClient({
		defaultOptions: {
			queries: {
				// The WebSocket bridge invalidates normal server changes. Infinity keeps
				// fresh data quiet while TanStack's focus/reconnect defaults can still
				// recover queries that were explicitly invalidated or use staleTime: 0.
				staleTime: Infinity,
				// Expected HTTP errors should surface immediately. Volatile reads use
				// polling, focus, reconnect, or WebSocket invalidation for recovery.
				retry: false,
			},
		},
	});

export function invalidateAllServerQueries(client: QueryClient): void {
	void client.invalidateQueries({ queryKey: queryKeys.all });
}

export async function invalidateGitIndexQueries(
	client: QueryClient,
): Promise<void> {
	// Status drives the Changes panel. Refresh it first, and reuse an in-flight
	// request when both the mutation and its WebSocket event reach this client.
	await client.invalidateQueries(
		{ queryKey: queryKeys.git.status },
		{ cancelRefetch: false },
	);
	void client.invalidateQueries(
		{ queryKey: queryKeys.diffs.all },
		{ cancelRefetch: false },
	);
	void client.invalidateQueries(
		{
			queryKey: queryKeys.git.comparisons,
			predicate: ({ queryKey }) => queryKey.includes(":worktree"),
		},
		{ cancelRefetch: false },
	);
}

export function invalidateForServerMessage(
	client: QueryClient,
	message: ServerMessage,
): void {
	const invalidate = (queryKey: QueryKey) => {
		void client.invalidateQueries({ queryKey });
	};

	switch (message.type) {
		case "settings_changed":
			invalidate(queryKeys.settings);
			break;
		case "workspace_changed":
			invalidate(queryKeys.workspace);
			break;
		case "skills_changed":
			invalidate(queryKeys.skills.all);
			invalidate(queryKeys.chatCommands.all);
			break;
		case "mcp_changed":
			invalidate(queryKeys.mcp);
			break;
		case "terminals_changed":
			invalidate(queryKeys.terminals.all);
			break;
		case "diffs_changed":
			invalidate(queryKeys.diffs.all);
			invalidate(queryKeys.git.all);
			break;
		case "git_index_changed":
			void invalidateGitIndexQueries(client);
			break;
		case "files_changed":
			invalidate(queryKeys.files.all);
			break;
		case "tasks_changed":
			invalidate(
				message.session?.startsWith("ahp-chat:")
					? queryKeys.tasks.session(message.session)
					: queryKeys.tasks.all,
			);
			break;
	}
}
