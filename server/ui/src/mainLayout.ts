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
	external?: boolean;
	sessionId?: string;
	terminalId?: string;
	taskId?: string;
	changes?: "insights" | TurnReference;
	preview?: boolean;
}

export function tabSession(tab: WorkspaceTab) {
	return typeof tab.changes === "object"
		? tab.changes.sessionId
		: tab.sessionId;
}

export type WorkspaceMode = "closed" | "split" | "fullscreen";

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
	dirtyPaths: ReadonlySet<string>,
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
	if (disposition === "keep") return { tabs: [...current, placed] };

	const previewIndex = current.findIndex((tab) => tab.preview);
	if (previewIndex < 0) return { tabs: [...current, placed] };
	const previous = current[previewIndex];
	if (
		previous.type === "file" &&
		previous.path &&
		dirtyPaths.has(previous.path)
	) {
		const tabs = current.map((tab, index) =>
			index === previewIndex ? { ...tab, preview: undefined } : tab,
		);
		return { tabs: [...tabs, placed] };
	}
	const tabs = [...current];
	tabs[previewIndex] = placed;
	return { tabs, replaced: previous };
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
