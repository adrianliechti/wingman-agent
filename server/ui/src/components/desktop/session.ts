import { createContext } from "react";
import type { WorkspaceInfo } from "../../api/workspace";
import type { SessionFields } from "../../state/sessionStore";
import type { GitStatus } from "../../types/protocol";

// Only native windows have a project picker and a host spanning multiple folders.
// Keep transcript updates in the chat subtree, outside the window layout.
export interface DesktopSession {
	git?: GitStatus | null;
	hasConversation: boolean;
	usage: SessionFields["usage"];
	projectFolder: boolean;
	onChanges: () => void;
	onDesign?: (path: string) => void;
	onWorktrees: () => void;
	onTerminal: () => void;
	worktree?: WorkspaceInfo["worktree"];
	onReturn: (review?: boolean) => void;
	onIntegrations: () => void;
	onFork?: (turnId: string) => void;
}

export const DesktopSessionContext = createContext<DesktopSession | null>(null);
