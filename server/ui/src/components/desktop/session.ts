import { createContext } from "react";
import type { WorkspaceInfo } from "../../api/workspace";
import type { SessionFields } from "../../state/sessionStore";
import type { GitStatus, TaskEntry } from "../../types/protocol";

// Only native windows have a project picker and a host spanning multiple folders.
// Keep transcript updates in the chat subtree, outside the window layout.
export interface DesktopSession {
	git?: GitStatus | null;
	usage: SessionFields["usage"];
	tasks: TaskEntry[];
	onOpenFolder: () => void;
	onInstructions?: () => void;
	onSearch: () => void;
	onChanges: () => void;
	onDesign?: (path: string) => void;
	onWorktrees: () => void;
	onTerminal: () => void;
	worktree?: WorkspaceInfo["worktree"];
	onReturn: (review?: boolean) => void;
	onIntegrations: () => void;
	onTask: (task: TaskEntry) => void;
	onFork?: (turnId: string) => void;
}

export const DesktopSessionContext = createContext<DesktopSession | null>(null);
