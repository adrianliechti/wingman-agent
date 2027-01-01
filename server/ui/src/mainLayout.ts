import type { FileSearch } from "./api/search";
import type { TerminalLaunch } from "./api/terminals";
import type { CompareMode, DiffLayer } from "./types/protocol";
import type { TabDisposition } from "./types/tabs";

export interface TurnReference {
	sessionId: string;
	id: string;
	path?: string;
}

export interface WorkspaceTab {
	id: string;
	type:
		| "files"
		| "changes"
		| "tasks"
		| "file"
		| "diff"
		| "compare"
		| "terminal"
		| "browser"
		| "computer"
		| "design"
		| "task";
	label: string;
	path?: string;
	diffLayer?: DiffLayer;
	compareBase?: string;
	compareHead?: string;
	compareMode?: CompareMode;
	line?: number;
	column?: number;
	navigationKey?: number;
	find?: FileSearch;

	sessionId?: string;
	terminalId?: string;
	terminalLaunch?: TerminalLaunch;
	taskId?: string;
	changes?: TurnReference;
	/** The Changes tab can show all worktrees ("") or review a named one. */
	worktree?: string;
	preview?: boolean;
	/** The agent controls a window or display through this tab. */
	sharing?: boolean;
}

export function tabSession(tab: WorkspaceTab) {
	return tab.changes?.sessionId ?? tab.sessionId;
}

export type WorkspaceMode = "closed" | "launcher" | "split" | "fullscreen";

// Keep the original draft record shape and IDs for existing IndexedDB entries.
// The composer keeps this identity when the server allocates a session ID.
export interface SessionTarget {
	id: string;
	type: "chat";
	label: string;
	backendId?: string;
	sessionId?: string;
}

export const sessionDraftId = (sessionId: string) => `chat:${sessionId}`;

export function draftSession(
	backendId = "wingman",
	nonce: string = crypto.randomUUID(),
): SessionTarget {
	return {
		id: `draft:${backendId}:${nonce}`,
		type: "chat",
		label: "New session",
		backendId,
		sessionId: "",
	};
}

export function placeWorkspaceTab(
	current: WorkspaceTab[],
	candidate: WorkspaceTab,
	disposition: TabDisposition,
): { tabs: WorkspaceTab[]; replaced?: WorkspaceTab } {
	const existingIndex = current.findIndex((tab) => tab.id === candidate.id);
	if (existingIndex >= 0) {
		const existing = current[existingIndex];
		if (disposition !== "keep" || !existing.preview) return { tabs: current };
		const tabs = [...current];
		tabs[existingIndex] = { ...existing, preview: undefined };
		return { tabs };
	}

	const placed: WorkspaceTab = {
		...candidate,
		preview: disposition === "preview" || undefined,
	};
	// Files stands in for a document until one opens, which takes its place.
	const standsIn = (tab: WorkspaceTab) =>
		candidate.type === "file" && tab.type === "files";
	const add = (tabs: WorkspaceTab[]) =>
		tabs.some(standsIn)
			? tabs.map((tab) => (standsIn(tab) ? placed : tab))
			: [...tabs, placed];
	if (disposition === "keep") return { tabs: add(current) };

	const previewIndex = current.findIndex((tab) => tab.preview);
	if (previewIndex < 0) return { tabs: add(current) };
	const previous = current[previewIndex];
	const tabs = [...current];
	tabs[previewIndex] = placed;
	return { tabs: tabs.filter((tab) => !standsIn(tab)), replaced: previous };
}

// Reorders a tab to the given strip position; the target index is expressed
// against the pre-removal list, as drop indicators report it.
export function moveTab(
	current: WorkspaceTab[],
	tabId: string,
	index: number,
): WorkspaceTab[] {
	const from = current.findIndex((tab) => tab.id === tabId);
	if (from < 0) return current;
	let to = Math.max(0, Math.min(index, current.length));
	if (from < to) to -= 1;
	if (to === from) return current;
	const next = [...current];
	const [tab] = next.splice(from, 1);
	next.splice(to, 0, tab);
	return next;
}
