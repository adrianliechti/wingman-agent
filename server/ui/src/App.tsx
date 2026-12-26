import type { MessageAttachment } from "@microsoft/agent-host-protocol";
import { gitStatusQuery } from "./api/git";
import { useMobileLayout } from "./hooks/useMobileLayout.ts";
import { useAgents } from "./hooks/useAgents.ts";
import { useNarrowPanel } from "./hooks/useNarrowPanel";
import { WorkspaceBody, type NavigatorView } from "./components/WorkspaceBody";
import {
	WorkspaceControls,
	WorkspaceLauncher,
	type WorkspaceAction,
} from "./components/WorkspaceViews";
import { MobileNavigation } from "./components/MobileNavigation";
import {
	useWorkspace,
	useSessionSettings,
	draftSettingsKey,
} from "./state/workspaceContext.ts";
import { useSessionNavigation } from "./hooks/useSessionNavigation";
import { hasComposerContent } from "./state/composerDraft.ts";
import { canonicalChatURI, draftKey, isDraft } from "./state/sessionStore.ts";
import {
	type ChangeProject,
	workspaceClient,
} from "./state/workspaceClient.ts";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	AppWindow,
	Bot,
	ArrowLeft,
	ChartColumn,
	Compass,
	Code2,
	Eye,
	FileText,
	FilePlus,
	FoldVertical,
	FolderOpen,
	GitCompare,
	GitCompareArrows,
	GitFork,
	Globe2,
	History,
	Inbox,
	Loader2,
	SquarePen,
	Maximize2,
	Minimize2,
	MessageSquare,
	MessageSquarePlus,
	Menu as MenuIcon,
	PanelLeftClose,
	PanelLeftOpen,
	PanelRightOpen,
	Plus,
	Search,
	Save,
	SaveAll,
	SquareTerminal,
	Wrench,
} from "lucide-react";
import {
	Activity,
	type CSSProperties,
	type ErrorInfo,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
	useSyncExternalStore,
	lazy,
	Suspense,
	useEffectEvent,
} from "react";
import {
	Group,
	Panel,
	type PanelSize,
	Separator,
	usePanelRef,
} from "react-resizable-panels";
import { createWorkspaceFile } from "./api/files";
import { queryKeys } from "./api/query";
import { deleteSession, forkSession } from "./api/sessions";
import { setWindowSidebarPosition } from "./api/settings";
import { listSchedules, listTasks } from "./api/tasks";
import {
	deleteTerminal,
	getTerminal,
	startTerminal,
	terminalQueries,
} from "./api/terminals";
import { errorText } from "./utils/errorText.ts";
import { readStored, writeStored } from "./utils/storage.ts";
import { openNewWindow } from "./api/workspaces";
import { TurnChanges } from "./components/chat/TurnChanges";
import { SessionChatPanel } from "./components/SessionChatPanel";
import { TabStrip } from "./components/TabStrip";
import {
	tabSession,
	type WorkspaceTab,
	type WorkspaceMode,
	type SessionTarget,
	draftSession,
	moveTab,
	placeWorkspaceTab,
} from "./mainLayout";
import { formatAgentName } from "./utils/agents";
import {
	CommandPalette,
	type PaletteAction,
	type PaletteSkill,
} from "./components/CommandPalette";
import { DiffsPanel } from "./components/DiffsPanel";

import { ErrorBoundary } from "./components/ErrorBoundary";
import { ErrorPanel } from "./components/ErrorScreen";
import type {
	EditorSelectionContext,
	FileTabHandle,
} from "./components/FileTab";
import { InsightsView } from "./components/InsightsView";
import { TasksPanel } from "./components/TasksPanel";
import { TaskTab } from "./components/TaskTab";
import { WorktreesDialog } from "./components/WorktreesDialog";
import { BrowserView } from "./components/BrowserView";
import { TerminalView } from "./components/TerminalView";
import { WorkspaceFilesPanel } from "./components/WorkspaceFilesPanel";
import {
	Dialog,
	dialogButtonClass,
	dialogPrimaryButtonClass,
	useToast,
} from "./components/ui/Feedback";
import { FloatingMenu, FloatingSurface } from "./components/ui/Floating";
import { SessionsPanel, SessionsToolbar } from "./components/SessionsPanel";
import {
	currentFleet,
	useFleet,
	useFleetNotifications,
	useHere,
	useMarkShownRead,
	useNeedsInputCount,
	useSessionTitle,
	useTitleCount,
} from "./hooks/useFleet.ts";
import { nextAttention } from "./state/fleet.ts";
import { useWorkspaceInfo } from "./hooks/useWorkspaceInfo";
import { isAbsolutePath, workspaceFileTarget } from "./utils/workspacePath";
import { useAutoHidingScrollbars } from "./hooks/useAutoHidingScrollbars";
import { type OpenDocument, useOpenDocuments } from "./hooks/useOpenDocuments";
import { useServerQueryInvalidation } from "./hooks/useServerQueryInvalidation";
import { useSessions } from "./hooks/useSessions";
import { useCanCompact } from "./hooks/useChatCommands";
import type {
	CompareMode,
	DiffLayer,
	TaskEntry,
	TerminalEntry,
	TurnInputIntent,
} from "./types/protocol";
import type { TabDisposition } from "./types/tabs";
import {
	defaultFileView,
	type FileView,
	textPreviewKind,
} from "./utils/filePreview";
import {
	summarizeWorkspaceEdit,
	type WorkspaceEditEnvelope,
	type WorkspaceEditSummary,
} from "./workspaceEdit";
import {
	contextRemainingPercent,
	formatTokens,
	shouldShowContextIndicator,
} from "./utils/usage";
const FileTab = lazy(async () => {
	await import("./monacoRuntime");
	return { default: (await import("./components/FileTab")).FileTab };
});
const DiffTab = lazy(async () => {
	await import("./monacoRuntime");
	return { default: (await import("./components/DiffTab")).DiffTab };
});
type CloseRequest = { kind: "file" | "terminal"; tab: WorkspaceTab } | null;
type SaveConflictRequest = { path: string; closeTabId?: string } | null;
type WorkspaceEditRequest = {
	envelope: WorkspaceEditEnvelope;
	label: string;
	summary: WorkspaceEditSummary;
	resolve: (applied: boolean) => void;
	applying: boolean;
} | null;
type SessionDeleteRequest = { id: string; title: string } | null;
type FilePathRequest = {
	path: string;
	sourcePath: string;
	sourceTabId: string;
	content: string;
	untitled: boolean;
	closeAfterSave?: boolean;
	submitting: boolean;
	error?: string;
};
const WORKSPACE_SPLIT_KEY = "wingman.workspace.width";
function readWorkspaceWidth() {
	const width = Number(readStored("local", WORKSPACE_SPLIT_KEY));
	return width >= 15 && width <= 85 ? width : 58;
}
const CENTER_PANEL_MIN_SIZE = 320;
const SESSIONS_PANEL_MIN_SIZE = 200;
const SESSIONS_PANEL_DEFAULT_SIZE = 256;
const SESSIONS_PANEL_MAX_SIZE = 420;
const SESSIONS_LAYOUT_KEY = "wingman.sessions";
type SessionsLayout = { open: boolean; width: number };

/** How this browser last left the session list: open or not, and how wide. */
function readSessionsLayout(): SessionsLayout {
	try {
		const saved = JSON.parse(readStored("local", SESSIONS_LAYOUT_KEY) ?? "{}");
		const width = Math.round(Number(saved?.width));
		return {
			open: saved?.open === true,
			width:
				width >= SESSIONS_PANEL_MIN_SIZE && width <= SESSIONS_PANEL_MAX_SIZE
					? width
					: SESSIONS_PANEL_DEFAULT_SIZE,
		};
	} catch {
		return { open: false, width: SESSIONS_PANEL_DEFAULT_SIZE };
	}
}
const EMPTY_USAGE = {
	inputTokens: 0,
	cachedTokens: 0,
	outputTokens: 0,
	lastInputTokens: 0,
	contextWindow: 0,
};

const IS_MAC =
	window.shell?.platform === "macos" ||
	(!window.shell && /Mac|iPhone|iPad/.test(navigator.platform));
const TERMINAL_SHORTCUT = IS_MAC ? "⌃⌥T" : "Ctrl+Alt+T";

function markdownFenceFor(text: string): string {
	const fenceFor = (marker: "`" | "~") => {
		let longest = 0;
		let current = 0;
		for (const character of text) {
			if (character === marker) {
				current++;
				longest = Math.max(longest, current);
			} else {
				current = 0;
			}
		}
		return marker.repeat(Math.max(3, longest + 1));
	};
	const backticks = fenceFor("`");
	const tildes = fenceFor("~");
	return backticks.length <= tildes.length ? backticks : tildes;
}

function moveWorkspacePath(path: string, from: string, to: string): string {
	return path === from || path.startsWith(`${from}/`)
		? `${to}${path.slice(from.length)}`
		: path;
}

function shortRevision(revision: string): string {
	if (revision === ":worktree") return "Working tree";
	if (revision === ":empty") return "Empty tree";
	const last = revision.split("/").pop() || revision;
	return /^[0-9a-f]{12,}$/i.test(last) ? last.slice(0, 7) : last;
}

function moveWorkspaceTab(
	tab: WorkspaceTab,
	from: string,
	to: string,
): WorkspaceTab {
	if (!tab.path) return tab;
	const path = moveWorkspacePath(tab.path, from, to);
	if (path === tab.path) return tab;
	const name = path.split("/").pop() || path;
	return {
		...tab,
		id:
			tab.type === "file"
				? `file:${path}`
				: tab.type === "diff"
					? `diff:${tab.diffLayer ?? "combined"}:${path}`
					: tab.id,
		path,
		label: tab.diffLayer ? `${name} · ${tab.diffLayer}` : name,
	};
}

async function terminalCloseState(terminalId: string) {
	for (let attempt = 0; attempt < 2; attempt++) {
		const terminal = await getTerminal(terminalId);
		if (!terminal) return "gone";
		if (!terminal.busy) return "idle";
		if (attempt === 0) {
			await new Promise((resolve) => window.setTimeout(resolve, 100));
		}
	}
	return "busy";
}

export default function App({
	changeProject,
}: {
	changeProject: ChangeProject;
}) {
	useAutoHidingScrollbars();
	const mobile = useMobileLayout();
	const {
		backend: agentId,
		selectBackend,
		drafts,
		composerDrafts,
	} = useWorkspace();
	const [client] = useState(workspaceClient);
	const agents = useAgents();
	const draftStorageError = useSyncExternalStore(
		composerDrafts.subscribe,
		composerDrafts.getError,
	);
	const [session, setSession] = useState<SessionTarget>(() => {
		const sid = decodeURIComponent(
			location.pathname.split("/").filter(Boolean)[1] ?? "",
		);
		if (sid) {
			// Links before chat URIs carried the native session id.
			const key = sid.startsWith("ahp-chat:")
				? sid
				: canonicalChatURI(agentId, sid);
			return composerDrafts.forSession(key, agentId);
		}
		return composerDrafts.openDrafts()[0] ?? draftSession(agentId);
	});

	const { connected, sessions, sendChat, act, dismissError, subscribe } =
		useSessions();
	useServerQueryInvalidation(subscribe, connected);
	const queryClient = useQueryClient();
	const toast = useToast();
	const {
		documents,
		dirtyPaths,
		openDocument,
		openCreatedDocument,
		openUntitledDocument,
		updateDraft,
		saveDocument,
		discardDocument,
		reloadDocument,
		closeDocument,
		moveDocuments,
		applyWorkspaceEdit,
	} = useOpenDocuments(client);
	const workspace = useWorkspaceInfo();
	const [workspaceSearching, setWorkspaceSearching] = useState(false);
	const [searchFocusKey, setSearchFocusKey] = useState(0);
	const [fileToolbar, setFileToolbar] = useState<HTMLDivElement | null>(null);
	const sidebarPosition = workspace?.["window.sidebar.position"] ?? "right";
	const sidebarOnRight = sidebarPosition === "right";
	const [splitRef, narrowCenter] = useNarrowPanel(660);
	const [initialWidth] = useState(readWorkspaceWidth);
	const compact = mobile || narrowCenter;
	// The session list belongs to the window, not to a tab: it stays at the
	// left whatever the center shows. Phones have their own navigation.
	const [savedSessions] = useState(readSessionsLayout);
	const [sessionsOpen, setSessionsOpen] = useState(savedSessions.open);
	const sessionsDocked = sessionsOpen && !mobile;
	const sessionsPanelRef = usePanelRef();
	const sessionsLayoutRef = useRef(savedSessions);
	const appRef = useRef<HTMLDivElement>(null);
	const terminalsQuery = useQuery({
		...terminalQueries.list(),
	});
	const terminalCreatingRef = useRef(false);

	const [tabs, setTabs] = useState<WorkspaceTab[]>([]);
	const [selectedId, setSelectedId] = useState("");
	const [workspaceMode, setWorkspaceMode] = useState<WorkspaceMode>("closed");
	const activeTab = tabs.find((tab) => tab.id === selectedId) ?? tabs[0];
	const activeTabId = activeTab?.id ?? "";
	const activateTabId = (id: string) => {
		setSelectedId(id);
		setWorkspaceMode((current) => (current === "closed" ? "split" : current));
	};
	const activateTab = (tab: WorkspaceTab) => activateTabId(tab.id);

	const fileTabHandlesRef = useRef(new Map<string, FileTabHandle>());
	const [dragTabId, setDragTabId] = useState<string | null>(null);
	const workspaceOpen = workspaceMode !== "closed";
	const fullscreen = workspaceMode === "fullscreen";
	const split = workspaceOpen && !fullscreen && !compact;
	const sessionVisible = !workspaceOpen || split;
	const showWorkspace = () => setWorkspaceMode("split");
	const hideWorkspace = () => setWorkspaceMode("closed");
	const toggleFullscreen = () =>
		setWorkspaceMode(fullscreen ? "split" : "fullscreen");
	const [fileViews, setFileViews] = useState<Record<string, FileView>>({});
	const [worktrees, setWorktrees] = useState<string | null>(null);
	const [paletteOpen, setPaletteOpen] = useState(false);
	const gitState = useQuery({
		...gitStatusQuery,
		enabled: paletteOpen || worktrees !== null || activeTab?.type === "task",
	});
	const [paletteEditorActions, setPaletteEditorActions] =
		useState<FileTabHandle | null>(null);
	const [composerSeed, setComposerSeed] = useState<{
		text: string;
		attachments?: MessageAttachment[];
		files?: string[];
		append?: boolean;
		nonce: number;
	} | null>(null);
	const [closeRequest, setCloseRequest] = useState<CloseRequest>(null);
	const [pendingTabCloses, setPendingTabCloses] = useState<string[]>([]);
	const checkingTabCloseRef = useRef<string | null>(null);
	const cancelTabClose = () => {
		setPendingTabCloses([]);
		setCloseRequest(null);
	};
	const [saveConflict, setSaveConflict] = useState<SaveConflictRequest>(null);
	const [workspaceEditRequest, setWorkspaceEditRequest] =
		useState<WorkspaceEditRequest>(null);
	const [sessionDelete, setSessionDelete] =
		useState<SessionDeleteRequest>(null);
	const [filePathRequest, setFilePathRequest] =
		useState<FilePathRequest | null>(null);
	const {
		opening,
		workspaceSwitching,
		discardRequest,
		cancelNavigation,
		requestFolderChange,
		switchProject,
		switchChat,
	} = useSessionNavigation(changeProject, dirtyPaths.size > 0);

	const openWorkspaceEditFiles = (paths: readonly string[]) => {
		if (paths.length === 0) return;
		const activeFile = tabs.find(
			(tab) => tab.id === activeTabId && tab.type === "file",
		);
		const keepActive = !!activeFile?.path && paths.includes(activeFile.path);
		const firstExisting = tabs.find(
			(tab) => tab.type === "file" && tab.path === paths[0],
		);
		setTabs((current) => {
			const next = [...current];
			for (const path of paths) {
				const index = next.findIndex(
					(tab) => tab.type === "file" && tab.path === path,
				);
				if (index >= 0) {
					if (next[index].preview) {
						next[index] = { ...next[index], preview: undefined };
					}
					continue;
				}
				next.push({
					id: `file:${path}`,
					type: "file",
					label: path.split("/").pop() || path,
					path,
				});
			}
			return next;
		});
		// Keep the initiating editor focused. In particular, promoting a preview
		// tab must not create and activate a second editor for the same file.
		if (!keepActive) activateTabId(firstExisting?.id ?? `file:${paths[0]}`);
	};

	const runWorkspaceEdit = async (
		envelope: WorkspaceEditEnvelope,
		label: string,
	) => {
		const result = await applyWorkspaceEdit(envelope);
		if (!result.ok) {
			toast({
				title: `${label} failed`,
				description: result.error,
				tone: "error",
			});
		} else {
			openWorkspaceEditFiles(result.paths ?? []);
		}
		return result.ok;
	};

	const requestWorkspaceEdit = (
		envelope: WorkspaceEditEnvelope,
		label: string,
	): Promise<boolean> => {
		let summary: WorkspaceEditSummary;
		try {
			summary = summarizeWorkspaceEdit(envelope);
		} catch (error) {
			toast({
				title: `${label} failed`,
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
			return Promise.resolve(false);
		}
		if (!summary.requiresConfirmation) {
			return runWorkspaceEdit(envelope, label);
		}
		return new Promise<boolean>((resolve) => {
			setWorkspaceEditRequest({
				envelope,
				label,
				summary,
				resolve,
				applying: false,
			});
		});
	};

	const closeWorkspaceEditPreview = () => {
		if (workspaceEditRequest?.applying) return;
		workspaceEditRequest?.resolve(false);
		setWorkspaceEditRequest(null);
	};

	const confirmWorkspaceEdit = async () => {
		const request = workspaceEditRequest;
		if (!request || request.applying) return;
		setWorkspaceEditRequest({ ...request, applying: true });
		const applied = await runWorkspaceEdit(request.envelope, request.label);
		request.resolve(applied);
		setWorkspaceEditRequest((current) =>
			current?.resolve === request.resolve ? null : current,
		);
	};

	const createTerminal = async () => {
		if (terminalCreatingRef.current) return;
		terminalCreatingRef.current = true;
		let entry: TerminalEntry;
		try {
			entry = await startTerminal();
		} catch (error) {
			toast({
				title: "Could not create terminal",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
			terminalCreatingRef.current = false;
			return;
		}
		terminalCreatingRef.current = false;
		queryClient.setQueryData<TerminalEntry[]>(
			queryKeys.terminals.list,
			(current = []) =>
				current.some((terminal) => terminal.id === entry.id)
					? current
					: [...current, entry],
		);
		const tab: WorkspaceTab = {
			id: `terminal:${entry.id}`,
			type: "terminal",
			label: entry.title,
			terminalId: entry.id,
		};
		setTabs((prev) =>
			prev.some((item) => item.id === tab.id) ? prev : [...prev, tab],
		);
		activateTabId(tab.id);
	};

	useEffect(() => {
		if (!terminalsQuery.data) return;
		const entries = terminalsQuery.data;
		const ids = new Set(entries.map((entry) => entry.id));
		setTabs((prev) => {
			const next = prev.filter(
				(tab) => tab.type !== "terminal" || ids.has(tab.terminalId ?? ""),
			);
			const known = new Set(
				next.flatMap((tab) => (tab.terminalId ? [tab.terminalId] : [])),
			);
			for (const entry of entries) {
				if (known.has(entry.id)) continue;
				next.push({
					id: `terminal:${entry.id}`,
					type: "terminal",
					label: entry.title,
					terminalId: entry.id,
				});
			}
			return next;
		});
	}, [terminalsQuery.data, setTabs]);

	const handleShortcutKey = useEffectEvent((e: KeyboardEvent) => {
		// Ctrl/Cmd+P matches the TUI command center (and suppresses the
		// browser print dialog); Cmd+K stays as the web-app convention.
		if ((e.metaKey || e.ctrlKey) && ["k", "p"].includes(e.key.toLowerCase())) {
			e.preventDefault();
			e.stopPropagation();
			if (paletteOpen) {
				setPaletteOpen(false);
				setPaletteEditorActions(null);
			} else {
				const editorActions = workspaceOpen
					? fileTabHandlesRef.current.get(activeTabId)
					: undefined;
				setPaletteEditorActions(
					editorActions?.hasSelection() ? editorActions : null,
				);
				setPaletteOpen(true);
			}
			return;
		}
		// Match on e.code: with Alt held macOS reports the composed character
		// in e.key, and Backquote sits on a dead key in several EU layouts.
		if (
			e.ctrlKey &&
			!e.metaKey &&
			((e.altKey && e.code === "KeyT") || (!e.altKey && e.code === "Backquote"))
		) {
			e.preventDefault();
			void createTerminal();
		}
		if (e.ctrlKey && e.altKey && !e.metaKey && !e.shiftKey) {
			const action = new Map<string, () => void>([
				["KeyN", goToNextAttention],
				["KeyB", () => void openBrowser()],
				["KeyD", () => showNavigator("changes")],
				["KeyF", () => showNavigator("files")],
				["KeyW", workspaceOpen ? hideWorkspace : showWorkspace],
			]).get(e.code);
			if (action) {
				e.preventDefault();
				e.stopPropagation();
				if (!e.repeat) action();
			}
		}
	});
	useEffect(() => {
		const onKey = (e: KeyboardEvent) => handleShortcutKey(e);
		// Capture the palette shortcut before embedded editors can consume it as
		// the start of one of their own key chords.
		window.addEventListener("keydown", onKey, true);
		return () => window.removeEventListener("keydown", onKey, true);
	}, []);

	const sessionId = session.sessionId || draftKey(session.backendId ?? agentId);
	const activeTaskSessionId = session.sessionId ?? "";
	const activeTaskPhase = activeTaskSessionId
		? sessions[activeTaskSessionId]?.phase
		: undefined;
	const activeTasksQuery = useQuery({
		queryKey: queryKeys.tasks.list(activeTaskSessionId),
		enabled: !!activeTaskSessionId,
		queryFn: ({ signal }) => listTasks(activeTaskSessionId, signal),
		refetchInterval: (query) =>
			(activeTaskPhase && activeTaskPhase !== "idle") ||
			query.state.data?.some((task) => task.status === "running")
				? 3000
				: query.state.data?.length === 0
					? 3000
					: false,
	});
	const activeSchedulesQuery = useQuery({
		queryKey: queryKeys.tasks.schedules(activeTaskSessionId),
		enabled: !!activeTaskSessionId,
		queryFn: ({ signal }) => listSchedules(activeTaskSessionId, signal),
		refetchInterval: (query) =>
			(query.state.data?.length ?? 0) > 0 ? 30000 : false,
	});
	const activeTasks = activeTasksQuery.data ?? [];
	const activeSchedules = activeSchedulesQuery.data ?? [];
	const activeTaskActivity = {
		available: activeTasks.length > 0 || activeSchedules.length > 0,
		working: activeTasks.some((task) => task.status === "running"),
	};
	useEffect(() => {
		if (!activeTaskSessionId || !activeTaskPhase) return;
		void queryClient.invalidateQueries({
			queryKey: queryKeys.tasks.session(activeTaskSessionId),
		});
	}, [activeTaskPhase, activeTaskSessionId, queryClient]);
	// The app renders for the count alone; `FleetWatch` follows every session.
	const needsInput = useNeedsInputCount();
	const here = useHere();
	useTitleCount(needsInput, workspace?.name);
	const shownChats =
		sessionVisible && session.sessionId ? [session.sessionId] : [];
	const activeDocument =
		workspaceOpen && activeTab?.type === "file" && activeTab.path
			? documents[activeTab.path]
			: undefined;
	const canSaveFile = !!(
		workspaceOpen &&
		activeTab?.type === "file" &&
		activeTab.path &&
		activeDocument?.file &&
		!activeDocument.external &&
		!activeDocument.file.binary &&
		!activeDocument.saving
	);
	const closingFileSaving = !!(
		closeRequest?.kind === "file" &&
		closeRequest.tab.path &&
		documents[closeRequest.tab.path]?.saving
	);
	const conflictFileSaving = !!(
		saveConflict && documents[saveConflict.path]?.saving
	);
	const activePreviewKind =
		activeTab?.type === "file" ? textPreviewKind(activeTab.path ?? "") : null;
	const activeFileView =
		fileViews[activeTab?.id ?? ""] ?? defaultFileView(activeTab?.path ?? "");
	const previewToggleLabel =
		activeFileView === "preview"
			? "Show code editor"
			: activePreviewKind === "html"
				? "Show browser preview"
				: activePreviewKind === "markdown"
					? "Show Markdown preview"
					: activePreviewKind === "svg"
						? "Show image preview"
						: activePreviewKind === "mermaid"
							? "Show diagram preview"
							: activePreviewKind === "csv" || activePreviewKind === "tsv"
								? "Show table preview"
								: "Show data preview";
	const activeSession = sessionId ? sessions[sessionId] : undefined;

	const phase = activeSession?.phase ?? "idle";
	const usage = activeSession?.usage ?? EMPTY_USAGE;

	useEffect(() => {
		const path = isDraft(sessionId)
			? `/${encodeURIComponent(agentId)}`
			: `/${encodeURIComponent(client.backendOf(sessionId))}/${encodeURIComponent(sessionId)}`;
		// The address keeps naming the window's project.
		if (location.pathname !== path)
			window.history.replaceState(null, "", path + location.search);
		// The provider of a restored chat is known once it loads.
	}, [client, agentId, sessionId, activeSession?.status]);
	useLayoutEffect(
		() => (session.sessionId ? client.watch(session.sessionId) : undefined),
		[client, session.sessionId],
	);

	const keepTab = (id: string) => {
		setTabs((current) =>
			current.map((tab) =>
				tab.id === id && tab.preview ? { ...tab, preview: undefined } : tab,
			),
		);
	};
	const showWorkspaceTab = (
		candidate: WorkspaceTab,
		disposition: TabDisposition,
	) => {
		const placement = placeWorkspaceTab(
			tabs,
			candidate,
			disposition,
			dirtyPaths,
		);
		if (placement.replaced?.type === "file" && placement.replaced.path) {
			closeDocument(placement.replaced.path);
		}
		if (placement.replaced) {
			setFileViews((current) => {
				if (!(placement.replaced!.id in current)) return current;
				const next = { ...current };
				delete next[placement.replaced!.id];
				return next;
			});
		}
		setTabs(placement.tabs);
		activateTab(candidate);
	};

	const openFile = (
		path: string,
		line?: number,
		column?: number,
		external?: boolean,
		disposition: TabDisposition = "preview",
	) => {
		// Tool locations and links carry absolute paths even inside the workspace.
		if (!external && workspace?.path && isAbsolutePath(path))
			({ path, external } = workspaceFileTarget(path, workspace.path));
		// The workspace root itself is a folder, not a document.
		if (!path) return;
		openDocument(path, external ?? false);
		const existing = tabs.find((t) => t.type === "file" && t.path === path);
		if (existing) {
			if (line) {
				setTabs((prev) =>
					prev.map((t) =>
						t.id === existing.id
							? {
									...t,
									line,
									column,
									navigationKey: (t.navigationKey ?? 0) + 1,
								}
							: t,
					),
				);
			}
			if (disposition === "keep") keepTab(existing.id);
			activateTab(existing);
			return;
		}
		const label = path.split("/").pop() || path;
		const tab: WorkspaceTab = {
			id: `file:${path}`,
			type: "file",
			label,
			path,
			line,
			column,
			navigationKey: line ? 1 : undefined,
			external: external || undefined,
		};
		showWorkspaceTab(tab, disposition);
	};

	const openUntitledFile = () => {
		const usedLabels = new Set(tabs.map((tab) => tab.label));
		let sequence = 1;
		let label = "Untitled";
		while (usedLabels.has(label)) {
			sequence++;
			label = `Untitled ${sequence}`;
		}
		const path = `untitled:${crypto.randomUUID()}`;
		openUntitledDocument(path);
		showWorkspaceTab({ id: `file:${path}`, type: "file", label, path }, "keep");
	};

	const handleFileMove = (from: string, to: string) => {
		moveDocuments(from, to);
		const movedTabs = new Map(
			tabs.map((tab) => [tab.id, moveWorkspaceTab(tab, from, to)]),
		);
		setTabs((current) => current.map((tab) => moveWorkspaceTab(tab, from, to)));
		setSelectedId((current) => movedTabs.get(current)?.id ?? current);
		setFileViews((current) => {
			let changed = false;
			const next = { ...current };
			for (const [oldID, tab] of movedTabs) {
				if (tab.id === oldID || !(oldID in next)) continue;
				next[tab.id] = next[oldID];
				delete next[oldID];
				changed = true;
			}
			return changed ? next : current;
		});
	};

	const openTask = (task: TaskEntry) => {
		if (!sessionId) return;
		const id = `task:${sessionId}:${task.id}`;
		setTabs((prev) =>
			prev.some((t) => t.id === id)
				? prev
				: [
						...prev,
						{
							id,
							type: "task" as const,
							label: task.description,
							sessionId,
							taskId: task.id,
						},
					],
		);
		activateTabId(id);
	};

	const openDiff = (
		path: string,
		layer?: DiffLayer,
		disposition: TabDisposition = "preview",
	) => {
		const existing = tabs.find(
			(t) => t.type === "diff" && t.path === path && t.diffLayer === layer,
		);
		if (existing) {
			if (disposition === "keep") keepTab(existing.id);
			activateTab(existing);
			return;
		}
		const fileName = path.split("/").pop() || path;
		const label = layer ? `${fileName} · ${layer}` : fileName;
		const tab: WorkspaceTab = {
			id: `diff:${layer ?? "combined"}:${path}`,
			type: "diff",
			label,
			path,
			diffLayer: layer,
		};
		showWorkspaceTab(tab, disposition);
	};

	const openCompare = (
		base: string,
		head: string,
		mode: CompareMode,
		disposition: TabDisposition = "keep",
	) => {
		const id = `compare:${mode}:${base}:${head}`;
		const label = `${shortRevision(base)} → ${shortRevision(head)}`;
		showWorkspaceTab(
			{
				id,
				type: "compare",
				label,
				compareBase: base,
				compareHead: head,
				compareMode: mode,
			},
			disposition,
		);
	};

	const closeTabNow = (id: string) => {
		const idx = tabs.findIndex((t) => t.id === id);
		if (idx < 0) return;
		const closing = tabs[idx];
		if (closing.type === "file" && closing.path) closeDocument(closing.path);
		setTabs((prev) => prev.filter((tab) => tab.id !== id));
		setFileViews((prev) => {
			if (!(id in prev)) return prev;
			const next = { ...prev };
			delete next[id];
			return next;
		});
		if (activeTabId === id) {
			const index = tabs.indexOf(closing);
			setSelectedId(tabs[index + 1]?.id ?? tabs[index - 1]?.id ?? "");
		}
	};

	const closeTerminal = async (tab: WorkspaceTab) => {
		if (!tab.terminalId) return false;
		try {
			await deleteTerminal(tab.terminalId);
		} catch (error) {
			toast({
				title: "Could not close terminal",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
			return false;
		}
		setCloseRequest((current) =>
			current?.kind === "terminal" && current.tab.id === tab.id
				? null
				: current,
		);
		queryClient.setQueryData<TerminalEntry[]>(
			queryKeys.terminals.list,
			(current = []) => current.filter((entry) => entry.id !== tab.terminalId),
		);
		closeTabNow(tab.id);
		return true;
	};

	const saveFile = async (path: string, closeTabId?: string) => {
		const result = await saveDocument(path);
		if (result.conflict) {
			if (closeTabId) setCloseRequest(null);
			setSaveConflict({ path, closeTabId });
			return result;
		}
		if (!result.ok) {
			toast({
				title: "Could not save file",
				description: result.error,
				tone: "error",
			});
			return result;
		}
		if (closeTabId && !result.dirty) {
			setCloseRequest(null);
			closeTabNow(closeTabId);
		}
		return result;
	};

	const requestSaveAs = (
		tab: WorkspaceTab,
		document: OpenDocument,
		closeAfterSave = false,
	) => {
		if (!tab.path) return;
		setFilePathRequest({
			path: document.untitled ? "" : tab.path,
			sourcePath: tab.path,
			sourceTabId: tab.id,
			content: document.draft,
			untitled: document.untitled,
			closeAfterSave: closeAfterSave || undefined,
			submitting: false,
		});
	};

	const submitFilePath = async () => {
		const request = filePathRequest;
		if (!request || request.submitting) return;
		const path = request.path.trim().replaceAll("\\", "/");
		if (!path) {
			setFilePathRequest({
				...request,
				error: "Enter a workspace-relative path.",
			});
			return;
		}

		if (!request.untitled && path === request.sourcePath) {
			const result = await saveFile(request.sourcePath);
			if (result?.ok || result?.conflict) setFilePathRequest(null);
			return;
		}

		setFilePathRequest({
			...request,
			path,
			submitting: true,
			error: undefined,
		});
		let created: Awaited<ReturnType<typeof createWorkspaceFile>> | undefined;
		let failure: unknown = null;
		try {
			created = await createWorkspaceFile(path, {
				content: request.content,
			});
		} catch (error) {
			failure = error;
		}
		if (!created) {
			const message =
				failure === null
					? "The created file response was empty."
					: failure instanceof Error
						? failure.message
						: String(failure);
			setFilePathRequest((current) =>
				current ? { ...current, submitting: false, error: message } : current,
			);
			return;
		}
		if (request.closeAfterSave) {
			closeTabNow(request.sourceTabId);
			setFilePathRequest(null);
			return;
		}

		openCreatedDocument(created);
		const nextId = `file:${created.path}`;
		closeDocument(request.sourcePath);
		setTabs((current) =>
			current.map((tab) =>
				tab.id === request.sourceTabId
					? {
							...tab,
							id: nextId,
							label: created.path.split("/").pop() || created.path,
							path: created.path,
							external: undefined,
							preview: undefined,
						}
					: tab,
			),
		);
		setFileViews((current) => {
			if (!(request.sourceTabId in current)) return current;
			const next = { ...current, [nextId]: current[request.sourceTabId] };
			delete next[request.sourceTabId];
			return next;
		});
		activateTabId(nextId);
		setFilePathRequest(null);
	};

	useEffect(() => {
		for (const [command, enabled] of [
			["new-file", !workspaceSwitching],
			["open-folder", !workspaceSwitching],
			["save", canSaveFile],
			["save-as", canSaveFile],
		] as const) {
			window.dispatchEvent(
				new CustomEvent("shell:command-state", {
					detail: { command, enabled },
				}),
			);
		}
	}, [canSaveFile, workspaceSwitching]);

	const handleShellCommand = useEffectEvent((event: Event) => {
		const command = (event as CustomEvent<unknown>).detail;
		switch (command) {
			case "new-file":
				openUntitledFile();
				break;
			case "open-folder":
				requestFolderChange();
				break;
			case "new-window":
				openNewWindow().catch((error: unknown) =>
					toast({
						title: "Window did not open",
						description: error instanceof Error ? error.message : String(error),
						tone: "error",
					}),
				);
				break;
			case "save":
				if (canSaveFile && activeTab?.path && activeDocument) {
					if (activeDocument.untitled) {
						requestSaveAs(activeTab, activeDocument);
					} else {
						void saveFile(activeTab.path);
					}
				}
				break;
			case "save-as":
				if (canSaveFile && activeTab?.path && activeDocument) {
					requestSaveAs(activeTab, activeDocument);
				}
				break;
		}
	});
	useEffect(() => {
		const onShellCommand = (event: Event) => handleShellCommand(event);
		window.addEventListener("shell:command", onShellCommand);
		return () => window.removeEventListener("shell:command", onShellCommand);
	}, []);

	const requestCloseTab = async (id: string) => {
		if (closeRequest || saveConflict || filePathRequest) return false;
		const tab = tabs.find((item) => item.id === id);
		if (!tab) return true;
		if (tab.type === "file" && tab.path && dirtyPaths.has(tab.path)) {
			setCloseRequest({ kind: "file", tab });
			return true;
		}
		if (tab.type === "terminal" && tab.terminalId) {
			let state: Awaited<ReturnType<typeof terminalCloseState>>;
			try {
				state = await terminalCloseState(tab.terminalId);
			} catch (error) {
				toast({
					title: "Could not check terminal",
					description: error instanceof Error ? error.message : String(error),
					tone: "error",
				});
				return false;
			}
			if (state === "gone") {
				closeTabNow(tab.id);
				return true;
			}
			if (state === "idle") return closeTerminal(tab);
			setCloseRequest({ kind: "terminal", tab });
			return true;
		}
		closeTabNow(id);
		return true;
	};

	const [tabMenu, setTabMenu] = useState<{
		x: number;
		y: number;
		tabId?: string;
	} | null>(null);
	const menuTab = tabs.find((tab) => tab.id === tabMenu?.tabId);
	const handleStripDrop = (position: number) => {
		if (!dragTabId) return;
		setTabs((current) => moveTab(current, dragTabId, position));
	};

	const closeTabs = (ids: string[]) => setPendingTabCloses(ids);

	const closePendingTab = useEffectEvent(requestCloseTab);
	useEffect(() => {
		const id = pendingTabCloses[0];
		if (
			!id ||
			closeRequest ||
			saveConflict ||
			filePathRequest ||
			checkingTabCloseRef.current
		)
			return;
		checkingTabCloseRef.current = id;
		void closePendingTab(id).then((proceed) => {
			checkingTabCloseRef.current = null;
			setPendingTabCloses((current) =>
				proceed ? current.filter((pending) => pending !== id) : [],
			);
		});
	}, [pendingTabCloses, closeRequest, saveConflict, filePathRequest]);

	const handleCloseTabKey = useEffectEvent((event: KeyboardEvent) => {
		if (
			workspaceOpen &&
			event.metaKey &&
			!event.ctrlKey &&
			event.key.toLowerCase() === "w"
		) {
			event.preventDefault();
			void requestCloseTab(activeTabId);
		}
	});
	useEffect(() => {
		const onKey = (event: KeyboardEvent) => handleCloseTabKey(event);
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, []);

	// Windows owns its app menu in the web title bar, so implement the same
	// primary-modifier commands that the native macOS File menu dispatches. Use
	// capture so Monaco and browser defaults cannot consume them first.
	useEffect(() => {
		const onKey = (event: KeyboardEvent) => {
			if (window.shell?.platform === "macos") return;
			const primary = IS_MAC
				? event.metaKey && !event.ctrlKey
				: event.ctrlKey && !event.metaKey;
			if (!primary || event.altKey) return;

			const key = event.key.toLowerCase();
			let command:
				| "new-file"
				| "new-window"
				| "open-folder"
				| "save"
				| "save-as"
				| null = null;
			let enabled = true;

			if (key === "n" && event.shiftKey) {
				command = "new-window";
			} else if (key === "n") {
				command = "new-file";
				enabled = !workspaceSwitching;
			} else if (key === "o" && !event.shiftKey) {
				command = "open-folder";
				enabled = !workspaceSwitching;
			} else if (key === "s") {
				command = event.shiftKey ? "save-as" : "save";
				enabled = canSaveFile;
			}

			if (!command) return;
			event.preventDefault();
			event.stopPropagation();
			if (enabled) {
				window.dispatchEvent(
					new CustomEvent("shell:command", { detail: command }),
				);
			}
		};
		window.addEventListener("keydown", onKey, true);
		return () => window.removeEventListener("keydown", onKey, true);
	}, [canSaveFile, workspaceSwitching]);

	const terminateTerminal = async () => {
		const request = closeRequest;
		if (request?.kind !== "terminal" || !request.tab.terminalId) return;
		await closeTerminal(request.tab);
	};

	const saveAndCloseFile = async () => {
		const request = closeRequest;
		if (request?.kind !== "file" || !request.tab.path) return;
		const document = documents[request.tab.path];
		if (document?.untitled) {
			setCloseRequest(null);
			requestSaveAs(request.tab, document, true);
			return;
		}
		await saveFile(request.tab.path, request.tab.id);
	};

	const overwriteChangedFile = async () => {
		const request = saveConflict;
		if (!request) return;
		const result = await saveDocument(request.path, true);
		if (!result.ok) {
			toast({
				title: "Could not save file",
				description: result.error,
				tone: "error",
			});
			return;
		}
		setSaveConflict(null);
		if (result.dirty) setPendingTabCloses([]);
		if (request.closeTabId && !result.dirty) closeTabNow(request.closeTabId);
	};

	const setTerminalTitle = (id: string, title: string) => {
		if (!title) return;
		setTabs((prev) =>
			prev.map((tab) =>
				tab.type === "terminal" && tab.terminalId === id
					? { ...tab, label: title }
					: tab,
			),
		);
	};

	const showSession = () => {
		if (compact) hideWorkspace();
		else if (fullscreen) showWorkspace();
	};
	const selectSession = (target: SessionTarget) => {
		cancelNavigation();
		selectBackend(
			target.sessionId
				? client.backendOf(target.sessionId)
				: (target.backendId ?? agentId),
		);
		setSession(target);
		showSession();
	};
	const handleNewSession = (requestedBackend?: string) => {
		const backend = requestedBackend ?? client.backendOf(sessionId);
		if (window.shell && workspace?.sessionFolder) {
			requestFolderChange(null, backend);
			return;
		}
		selectSession(draftSession(backend));
	};
	const handleBackendSelect = (backend: string) => {
		if (backend === client.backendOf(sessionId)) return;
		if (composerDrafts.get(session).getSnapshot().submitting) return;
		const view = client.store.getSnapshot()[sessionId];
		if (
			!session.sessionId ||
			(view?.synchronized &&
				view.status === "ready" &&
				view.phase === "idle" &&
				view.entries.length === 0 &&
				view.pendingInputs.length === 0 &&
				view.prompts.length === 0)
		) {
			// An ACP backend can allocate a session before the first message.
			// Keep that composer's contents when the user changes agents.
			draftInitializationAttempts.current.delete(
				JSON.stringify([backend, session.id]),
			);
			selectSession({ ...session, backendId: backend, sessionId: "" });
			return;
		}
		handleNewSession(backend);
	};

	// Deleting can take a moment: an agent such as Codex resumes a thread first.
	const [sessionDeleting, setSessionDeleting] = useState(false);
	const confirmSessionDelete = async () => {
		if (!sessionDelete || sessionDeleting) return;
		const entry = listedSession(sessionDelete.id);
		const deletingFork = entry && entry.id !== sessionDelete.id;
		const deletingCurrent =
			sessionDelete.id === sessionId ||
			(!deletingFork && entry?.forks.some((fork) => fork.id === sessionId));
		setSessionDeleting(true);
		try {
			await deleteSession(sessionDelete.id);
		} catch (error) {
			toast({
				title: "Session was not deleted",
				description: errorText(error),
				tone: "error",
			});
			return;
		} finally {
			setSessionDeleting(false);
		}
		const id = sessionDelete.id;
		setSessionDelete(null);
		if (deletingCurrent && window.shell && workspace?.sessionFolder) {
			// A fork shares the original folder. Disposing the whole session
			// removes that folder, so the next draft needs a new one.
			if (deletingFork) openSession(entry.id, entry);
			else window.location.replace("/");
			return;
		}
		setSession((current) =>
			current.sessionId === id ? draftSession(agentId) : current,
		);
		setTabs((current) => current.filter((tab) => tabSession(tab) !== id));
	};

	/** The listed session that holds a chat, as its default chat or a fork. */
	const listedSession = (id: string) =>
		currentFleet().find(
			(candidate) =>
				candidate.id === id || candidate.forks.some((fork) => fork.id === id),
		);
	/** Opens a chat here, or moves the window to the project the chat belongs to.
	 * The chat's session, when given, names the project of a chat the list does
	 * not show yet. */
	const openSession = (id: string, entry = listedSession(id)) => {
		if (entry?.project && !here(entry)) {
			void switchProject(entry.project.uri, entry.project.displayName, {
				backend: entry.provider,
				id,
			});
			return;
		}
		if (session.sessionId === id) {
			cancelNavigation();
			showSession();
			return;
		}
		void switchChat(id, selectSession);
	};
	/** Opens the next session that waits for the user or finished unseen. */
	const goToNextAttention = () => {
		const next = nextAttention(currentFleet(), sessionId);
		if (next) openSession(next);
		else toast({ title: "No session needs you right now" });
	};

	const handleSessionFork = async (id: string) => {
		// A fork joins its session, so it opens in that session's project.
		const session = listedSession(id);
		let forked: string;
		try {
			forked = await forkSession(id);
		} catch (error) {
			toast({
				title: "Session was not forked",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
			return;
		}
		openSession(forked, session);
	};
	const draftCreations = useRef(new Map<string, Promise<string>>());
	useEffect(() => composerDrafts.select(session), [composerDrafts, session]);
	const [draftErrors, setDraftErrors] = useState<
		Record<string, string | undefined>
	>({});
	const createSessionForDraft = (): Promise<string> => {
		if (session.sessionId) return Promise.resolve(session.sessionId);
		const owner = session.backendId ?? agentId;
		const key = draftKey(owner);
		const draftID = session.id;
		const creationKey = JSON.stringify([owner, draftID]);
		const previous = draftCreations.current.get(creationKey);
		if (previous) return previous;
		setDraftErrors((current) =>
			current[creationKey] ? { ...current, [creationKey]: undefined } : current,
		);
		const request = client
			.create(owner, draftID)
			.then(async (id) => {
				const settings = drafts[draftSettingsKey(key, draftID)];
				if (settings && Object.keys(settings).length)
					await client.configure(id, settings);
				// A late response must not take the user away from a newer session.
				composerDrafts.attach(session, id);
				setSession((current) =>
					current.id === draftID &&
					!current.sessionId &&
					current.backendId === session.backendId
						? { ...current, sessionId: id }
						: current,
				);
				return id;
			})
			.catch((error) => {
				setDraftErrors((current) => ({
					...current,
					[creationKey]: String(error),
				}));
				throw error;
			});
		draftCreations.current.set(creationKey, request);
		void request.then(
			() => draftCreations.current.delete(creationKey),
			() => draftCreations.current.delete(creationKey),
		);
		return request;
	};
	const draftInitializationAttempts = useRef(new Set<string>());
	const initializeDraftSession = useEffectEvent(createSessionForDraft);
	useEffect(() => {
		const backend = session.backendId ?? agentId;
		if (!connected || session.sessionId || backend === "wingman") return;
		// ACP exposes model and mode settings on session/new. Share this
		// request with an early send or a new browser view.
		const creationKey = JSON.stringify([backend, session.id]);
		if (draftInitializationAttempts.current.has(creationKey)) return;
		draftInitializationAttempts.current.add(creationKey);
		void initializeDraftSession().catch(() => {
			/* The draft shows the error; sending retries the request. */
		});
	}, [session, agentId, connected]);
	const noticeGone = useEffectEvent(() => {
		if (sessionDeleting) return;
		if (window.shell && workspace?.sessionFolder) {
			window.location.replace("/");
			return;
		}
		toast({
			title: "This session is no longer available",
			description: "It was deleted, or its agent no longer has it.",
		});
		setSession(draftSession(agentId));
	});
	useEffect(() => {
		if (activeSession?.status === "deleted") noticeGone();
		if (
			tabs.some((tab) => sessions[tabSession(tab) ?? ""]?.status === "deleted")
		) {
			setTabs((current) =>
				current.filter(
					(tab) => sessions[tabSession(tab) ?? ""]?.status !== "deleted",
				),
			);
		}
	}, [activeSession?.status, sessions, tabs]);
	useEffect(
		() =>
			client.onRedirect((from, to) => {
				setSession((current) =>
					current.sessionId === from ? { ...current, sessionId: to } : current,
				);
			}),
		[client],
	);

	const handleSend = async (
		text: string,
		files?: string[],
		images?: string[],
		intent: TurnInputIntent = "follow_up",
		attachments?: MessageAttachment[],
	): Promise<boolean> => {
		try {
			const id = session.sessionId || (await createSessionForDraft());
			return sendChat(id, text, files, images, intent, attachments);
		} catch {
			return false;
		}
	};

	const openBrowser = async () => {
		try {
			const id = await createSessionForDraft();
			const tab: WorkspaceTab = {
				id: `browser:${id}`,
				type: "browser",
				label: "Browser",
				sessionId: id,
			};
			setTabs((current) =>
				current.some((item) => item.id === tab.id)
					? current
					: [...current, tab],
			);
			activateTab(tab);
		} catch (error) {
			toast({
				title: "Could not open browser",
				description: errorText(error),
				tone: "error",
			});
		}
	};
	const askAboutEditorSelection = (selection: EditorSelectionContext) => {
		showSession();
		const fence = markdownFenceFor(selection.text);
		const language = /^[a-z0-9_+.-]+$/i.test(selection.language)
			? selection.language
			: "";
		const lines =
			selection.range.start_line === selection.range.end_line
				? `${selection.range.start_line}`
				: `${selection.range.start_line}-${selection.range.end_line}`;
		setComposerSeed({
			text: `Help me with this selection from ${selection.path}:${lines}.\n\n${fence}${language}\n${selection.text}\n${fence}`,
			files: [selection.path],
			append: true,
			nonce: Date.now(),
		});
	};
	const consumeComposerSeed = (nonce: number) => {
		setComposerSeed((current) => (current?.nonce === nonce ? null : current));
	};

	const runSkill = (skill: PaletteSkill) => {
		showSession();
		if (skill.input_hint) {
			setComposerSeed({
				text: `/${skill.name} `,
				attachments: skill.attachment ? [skill.attachment] : undefined,
				nonce: Date.now(),
			});
			return;
		}
		void handleSend(
			`/${skill.name}`,
			undefined,
			undefined,
			"follow_up",
			skill.attachment ? [skill.attachment] : undefined,
		);
	};

	const { settings: activeSettings, setSettings: setActiveSettings } =
		useSessionSettings(sessionId, session.id);
	const canCompact = useCanCompact(sessionId);
	const { modes, mode } = activeSettings;
	const selectMode = (mode: string) =>
		setActiveSettings({ mode }).catch((error) => {
			toast({
				title: "Could not change mode",
				description: String(error),
				tone: "error",
			});
		});

	const handleRightPaneResize = ({ inPixels }: PanelSize) => {
		if (inPixels <= 0) return;
		appRef.current?.style.setProperty(
			"--right-pane-width",
			`${Math.round(inPixels)}px`,
		);
	};
	// The list's width follows a drag without rendering the app again.
	const handleSessionsResize = ({ inPixels }: PanelSize) => {
		const open = inPixels >= 1;
		// A closed list keeps the width it had.
		const width = open ? Math.round(inPixels) : sessionsLayoutRef.current.width;
		if (open)
			appRef.current?.style.setProperty("--sessions-panel-width", `${width}px`);
		setSessionsOpen(open);
		saveSessionsLayout({ open, width });
	};
	/** Remembers the list for the next load; a drag reports many sizes. */
	const saveSessionsLayout = (layout: SessionsLayout) => {
		const saved = sessionsLayoutRef.current;
		if (saved.open === layout.open && saved.width === layout.width) return;
		sessionsLayoutRef.current = layout;
		// The list opens closed where the browser keeps no storage.
		writeStored("local", SESSIONS_LAYOUT_KEY, JSON.stringify(layout));
	};
	const toggleSessions = () => {
		const panel = sessionsPanelRef.current;
		if (!panel) return;
		const open = panel.isCollapsed();
		if (open) panel.resize(`${sessionsLayoutRef.current.width}px`);
		else panel.collapse();
		setSessionsOpen(open);
		// A resize has reported the width the panel took.
		saveSessionsLayout({ open, width: sessionsLayoutRef.current.width });
	};
	const toggleSidebarPlacement = async () => {
		const position = sidebarOnRight ? "left" : "right";
		try {
			await setWindowSidebarPosition(position);
			void queryClient.invalidateQueries({
				queryKey: queryKeys.workspace,
			});
		} catch (error) {
			toast({
				title: "Could not move the file or change list",
				description: String(error),
				tone: "error",
			});
		}
	};
	// One Changes tab holds the working tree, insights, or a turn's recorded edits.
	const showNavigator = (
		type: NavigatorView,
		changes?: WorkspaceTab["changes"],
	) => {
		if (type === "files") setWorkspaceSearching(false);
		const tab: WorkspaceTab = {
			id: type,
			type,
			label: type === "files" ? "Files" : "Changes",
			changes,
		};
		setTabs((current) =>
			current.some((item) => item.id === type)
				? current.map((item) => (item.id === type ? tab : item))
				: [...current, tab],
		);
		activateTab(tab);
	};
	const openInsights = () => showNavigator("changes", "insights");
	const focusFileSearch = () => {
		setWorkspaceSearching(true);
		setSearchFocusKey((value) => value + 1);
	};
	const showWorkspaceSearch = () => {
		if (
			!appRef.current
				?.querySelector('[data-workspace-list="files"]')
				?.getClientRects().length
		)
			showNavigator("files");
		focusFileSearch();
	};
	const showTasks = () =>
		showWorkspaceTab(
			{ id: "tasks", type: "tasks", label: "Background tasks" },
			"keep",
		);
	const agentsShown = workspaceOpen && activeTab?.type === "tasks";
	const shortcut = (key: string) => (IS_MAC ? "⌃⌥" + key : "Ctrl+Alt+" + key);
	const workspaceActions: WorkspaceAction[] = [
		{
			label: "Changes",
			icon: GitCompareArrows,
			shortcut: shortcut("D"),
			run: () => showNavigator("changes"),
		},
		{
			label: "Browser",
			icon: Globe2,
			shortcut: shortcut("B"),
			run: () => void openBrowser(),
		},
		{
			label: "Files",
			icon: FolderOpen,
			shortcut: shortcut("F"),
			run: () => showNavigator("files"),
		},
		{
			label: "Terminal",
			icon: SquareTerminal,
			shortcut: TERMINAL_SHORTCUT,
			run: () => void createTerminal(),
		},
		{ label: "Background tasks", icon: Bot, run: showTasks },
		...(!workspaceSwitching
			? [
					{
						label: "Text file",
						icon: FilePlus,
						secondary: true,
						run: openUntitledFile,
					},
				]
			: []),
	];
	const handleSearchKey = useEffectEvent((event: KeyboardEvent) => {
		if (
			!(event.metaKey || event.ctrlKey) ||
			!event.shiftKey ||
			event.key.toLowerCase() !== "f"
		)
			return;
		event.preventDefault();
		showWorkspaceSearch();
	});
	useEffect(() => {
		const onKey = (event: KeyboardEvent) => handleSearchKey(event);
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, []);

	// The drafts store is not reactive; read it each time the palette opens.
	const closedDrafts = paletteOpen ? composerDrafts.inactiveDrafts() : [];
	const paletteActions: PaletteAction[] = [
		...closedDrafts.map(({ tab, preview }) => ({
			id: `recover-draft:${tab.id}`,
			label: `Recover draft: ${preview}`,
			icon: <History size={12} />,
			run: () => selectSession(tab),
		})),
		...(paletteEditorActions
			? [
					{
						id: "editor.chat-about-selection",
						label: "Chat about this…",
						hint: "Selected text",
						icon: <MessageSquare size={12} className="text-fg-dim shrink-0" />,
						run: () => void paletteEditorActions.chatAboutSelection(),
					},
				]
			: []),
		...agents.map((backend) => ({
			alias: "New chat",
			id: `new-session:${backend.id}`,
			label:
				agents.length > 1
					? `New session (${formatAgentName(backend.id, backend.name)})`
					: "New session",
			icon: <MessageSquarePlus size={12} className="text-fg-dim shrink-0" />,
			run: () => void handleNewSession(backend.id),
		})),
		...(activeSettings.canFork && !isDraft(sessionId) && phase === "idle"
			? [
					{
						id: "fork-session",
						label: "Fork Session",
						icon: <GitFork size={12} className="text-fg-dim shrink-0" />,
						run: () => void handleSessionFork(sessionId),
					},
				]
			: []),
		...(!mobile
			? [
					{
						id: "show-sessions",
						label: sessionsDocked ? "Hide sessions" : "Show sessions",
						icon: sessionsDocked ? (
							<PanelLeftClose size={12} className="text-fg-dim shrink-0" />
						) : (
							<PanelLeftOpen size={12} className="text-fg-dim shrink-0" />
						),
						run: toggleSessions,
					},
				]
			: []),
		{
			id: "next-attention",
			label: "Go to next session that needs you",
			hint: IS_MAC ? "⌃⌥N" : "Ctrl+Alt+N",
			icon: <Inbox size={12} className="text-fg-dim shrink-0" />,
			run: goToNextAttention,
		},
		...(canCompact && !isDraft(sessionId) && phase === "idle"
			? [
					{
						id: "compact-context",
						label: "Compact context",
						hint: "/compact",
						icon: <FoldVertical size={12} className="text-fg-dim shrink-0" />,
						run: () => void act((client) => client.compact(sessionId)),
					},
				]
			: []),
		{
			id: "workspace",
			label: workspaceOpen ? "Hide workspace" : "Open workspace",
			icon: <PanelRightOpen size={12} />,
			hint: shortcut("W"),
			run: workspaceOpen ? hideWorkspace : showWorkspace,
		},
		...(workspaceOpen && !compact
			? [
					{
						id: "fullscreen",
						label: fullscreen ? "Exit fullscreen" : "Enter fullscreen",
						icon: fullscreen ? (
							<Minimize2 size={12} />
						) : (
							<Maximize2 size={12} />
						),
						run: toggleFullscreen,
					},
				]
			: []),
		{
			id: "background-tasks",
			label: "Show background tasks",
			icon: <Bot size={12} />,
			run: showTasks,
		},
		{
			id: "window.sidebar.position",
			label: sidebarOnRight
				? "Move file and change lists left"
				: "Move file and change lists right",
			icon: sidebarOnRight ? (
				<PanelLeftOpen size={12} className="text-fg-dim shrink-0" />
			) : (
				<PanelRightOpen size={12} className="text-fg-dim shrink-0" />
			),
			run: () => void toggleSidebarPlacement(),
		},
		{
			id: "show-changes",
			label: "Show changes",
			icon: <GitCompare size={12} className="text-fg-dim shrink-0" />,
			run: () => showNavigator("changes"),
		},
		...(gitState.data
			? [
					{
						id: "worktrees",
						label: "Manage worktrees",
						hint: "Create, review and apply changes",
						icon: <GitFork size={12} className="text-fg-dim shrink-0" />,
						run: () => setWorktrees(""),
					},
					{
						id: "insights",
						label: "Show insights",
						icon: <ChartColumn size={12} className="text-fg-dim shrink-0" />,
						run: openInsights,
					},
				]
			: []),
		{
			id: "new-browser",
			label: "New Browser",
			icon: <Globe2 size={12} className="text-fg-dim shrink-0" />,
			run: () => void openBrowser(),
		},
		{
			id: "new-terminal",
			label: "New Terminal",
			alias: "New shell",
			hint: TERMINAL_SHORTCUT,
			icon: <SquareTerminal size={12} className="text-fg-dim shrink-0" />,
			run: () => void createTerminal(),
		},
		{
			id: "find-in-files",
			label: "Search in files",
			alias: "Find in files",
			hint: IS_MAC ? "⇧⌘F" : "Ctrl+Shift+F",
			icon: <Search size={12} className="text-fg-dim shrink-0" />,
			run: showWorkspaceSearch,
		},
		{
			id: "show-files",
			label: "Show files",
			icon: <FileText size={12} className="text-fg-dim shrink-0" />,
			run: () => showNavigator("files"),
		},
		...modes
			.filter((candidate) => candidate.id !== mode)
			.map((candidate) => {
				const Icon = /plan|read|only/i.test(candidate.id) ? Compass : Wrench;
				return {
					id: `mode-${candidate.id}`,
					label: `Switch to ${candidate.name} mode`,
					hint: candidate.description,
					icon: <Icon size={12} className="text-fg-dim shrink-0" />,
					run: () => void selectMode(candidate.id),
				};
			}),
	];

	const backend = session.sessionId
		? client.backendOf(session.sessionId)
		: (session.backendId ?? agentId);
	const agent = agents.find((candidate) => candidate.id === backend);
	const listedTitle = useSessionTitle(session.sessionId)?.trim();
	const sessionTitle =
		listedTitle &&
		listedTitle !== "New session" &&
		listedTitle !== "Untitled session"
			? listedTitle
			: activeSession?.firstUser.trim().replace(/\s+/g, " ");
	const composer = composerDrafts.get(session);
	const hasDraft = useSyncExternalStore(composer.subscribe, () =>
		hasComposerContent(composer.getSnapshot()),
	);
	const deleteEntry = sessionDelete
		? listedSession(sessionDelete.id)
		: undefined;
	const deletesFiles =
		sessionDelete &&
		(deleteEntry
			? deleteEntry.id === sessionDelete.id && deleteEntry.sessionFolder
			: sessionDelete.id === sessionId && workspace?.sessionFolder);
	const showNewSession =
		hasDraft || activeSession?.hasConversation || phase !== "idle";
	const draftError = !session.sessionId
		? draftErrors[JSON.stringify([backend, session.id])]
		: undefined;
	const sessionContent = (
		<ErrorBoundary
			key={session.id}
			fallback={(error, _reset, errorInfo) => (
				<TabCrashed error={error} errorInfo={errorInfo} />
			)}
		>
			<SessionChatPanel
				draftId={session.id}
				draft={composer}
				sessionId={sessionId}
				available={
					connected && (isDraft(sessionId) || !!activeSession?.synchronized)
				}
				placeholder={`Message ${formatAgentName(backend, agent?.name)}…`}
				onSelectBackend={handleBackendSelect}
				onConversationSession={createSessionForDraft}
				onBrowseFiles={() => showNavigator("files")}
				onChangeFolder={window.shell ? requestFolderChange : undefined}
				switchingFolder={workspaceSwitching}
				onOpenChanges={(id, path) =>
					showNavigator("changes", { sessionId, id, path })
				}
				onSend={handleSend}
				onAct={act}
				loading={
					isDraft(sessionId)
						? backend !== "wingman" && !draftError
						: !activeSession || activeSession.status === "loading"
				}
				loadError={
					draftError ??
					(activeSession?.status === "error" ? activeSession.error : null)
				}
				error={activeSession?.error ?? null}
				onDismissError={() => dismissError(sessionId)}
				onOpenFile={openFile}
				seed={composerSeed}
				onSeedConsumed={consumeComposerSeed}
			/>
		</ErrorBoundary>
	);

	const renderTabContent = (tab: WorkspaceTab): ReactNode => {
		if (tab.type === "changes" && tab.changes) {
			if (tab.changes === "insights") {
				return (
					<section aria-label="Insights" className="flex h-full flex-col">
						<div className="flex h-10 shrink-0 items-center gap-2 border-b border-border-subtle px-2 text-[13px]">
							<button
								type="button"
								className="toolbar-button"
								title="Back to changes"
								aria-label="Back to changes"
								onClick={() => showNavigator("changes")}
							>
								<ArrowLeft size={16} />
							</button>
							Insights
						</div>
						<div className="min-h-0 flex-1">
							<InsightsView onOpenFile={openFile} />
						</div>
					</section>
				);
			}
			const turn = tab.changes;
			return (
				<TurnChanges
					turn={turn}
					onAllChanges={() => showNavigator("changes")}
					onOpenFile={openFile}
				/>
			);
		}
		if (tab.type === "tasks") {
			return (
				<aside
					aria-label="Agents"
					data-view="agents"
					className="h-full overflow-hidden"
				>
					<TasksPanel
						key={activeTaskSessionId}
						sessionRunning={!!activeTaskPhase && activeTaskPhase !== "idle"}
						sessionId={activeTaskSessionId}
						onOpenTask={openTask}
					/>
				</aside>
			);
		}
		if (tab.type === "terminal" && tab.terminalId) {
			return (
				<TerminalView
					id={tab.terminalId}
					placement={
						workspaceOpen && tab === activeTab
							? split
								? "split"
								: "fullscreen"
							: undefined
					}
					onExit={() => closeTabNow(tab.id)}
					onTitle={setTerminalTitle}
				/>
			);
		}
		if (tab.type === "browser" && tab.sessionId) {
			return <BrowserView sessionId={tab.sessionId} />;
		}
		if (tab.type === "task" && tab.taskId) {
			return (
				<TaskTab
					key={tab.id}
					sessionId={tab.sessionId ?? ""}
					taskId={tab.taskId}
					onReviewWorktree={gitState.data ? setWorktrees : undefined}
				/>
			);
		}
		if (tab.type === "diff" && tab.path) {
			return (
				<DiffTab
					path={tab.path}
					layer={tab.diffLayer}
					onDeleted={() => closeTabNow(tab.id)}
				/>
			);
		}
		if (tab.path && documents[tab.path]) {
			const document = documents[tab.path];
			return (
				<FileTab
					key={`${tab.id}:${tab.path}`}
					ref={(handle) => {
						if (handle) fileTabHandlesRef.current.set(tab.id, handle);
						else fileTabHandlesRef.current.delete(tab.id);
					}}
					document={document}
					line={tab.line}
					column={tab.column}
					navigationKey={tab.navigationKey}
					onChange={(value) => {
						keepTab(tab.id);
						updateDraft(tab.path!, value);
					}}
					onReload={() => void reloadDocument(tab.path!, tab.external ?? false)}
					onOpenFile={openFile}
					onApplyWorkspaceEdit={requestWorkspaceEdit}
					onAskSelection={askAboutEditorSelection}
					view={fileViews[tab.id] ?? defaultFileView(tab.path)}
				/>
			);
		}
		return null;
	};

	const renderTabBoundary = (tab: WorkspaceTab): ReactNode => (
		<ErrorBoundary
			key={tab.id}
			fallback={(error, _reset, errorInfo) => (
				<TabCrashed error={error} errorInfo={errorInfo} />
			)}
		>
			<Suspense
				fallback={
					<div role="status" className="p-4 text-fg-dim">
						Loading editor…
					</div>
				}
			>
				{renderTabContent(tab)}
			</Suspense>
		</ErrorBoundary>
	);

	const staysConnected = (tab: WorkspaceTab) =>
		tab.type === "browser" || tab.type === "terminal";
	const workspaceContent = (
		<div
			className="relative h-full min-h-0 min-w-0 overflow-hidden bg-bg"
			onPointerDownCapture={() => {
				if (activeTab?.preview) keepTab(activeTab.id);
			}}
			onKeyDownCapture={() => {
				if (activeTab?.preview) keepTab(activeTab.id);
			}}
		>
			{!activeTab && <WorkspaceLauncher actions={workspaceActions} />}
			{activeTab && !staysConnected(activeTab) && renderTabBoundary(activeTab)}
			{/* Keep live sessions connected when switching views or hiding the workspace. */}
			{tabs.filter(staysConnected).map((tab) => (
				<div
					key={tab.id}
					className={tab === activeTab ? "h-full overflow-hidden" : "hidden"}
				>
					{renderTabBoundary(tab)}
				</div>
			))}
		</div>
	);

	const documentActions = activeTab?.type === "file" && activePreviewKind && (
		<button
			type="button"
			className="toolbar-button"
			onClick={() => {
				keepTab(activeTab.id);
				setFileViews((previous) => ({
					...previous,
					[activeTab.id]: activeFileView === "preview" ? "code" : "preview",
				}));
			}}
			title={previewToggleLabel}
			aria-label={previewToggleLabel}
		>
			{activeFileView === "preview" ? (
				<Code2 size={16} />
			) : activePreviewKind === "html" ? (
				<Globe2 size={16} />
			) : (
				<Eye size={16} />
			)}
		</button>
	);
	const filesPanel = tabs.some(
		(tab) => tab.type === "file" || tab.type === "files",
	) && (
		<WorkspaceFilesPanel
			currentPath={activeTab?.type === "file" ? activeTab.path : undefined}
			searching={workspaceSearching}
			searchFocusKey={searchFocusKey}
			onCloseSearch={() => setWorkspaceSearching(false)}
			onFileSelect={(path, disposition) =>
				openFile(path, undefined, undefined, undefined, disposition)
			}
			onFileMove={handleFileMove}
			onOpenSearchResult={(path, line, column, disposition) =>
				openFile(path, line, column, undefined, disposition)
			}
			onApplyWorkspaceEdit={requestWorkspaceEdit}
			platform={workspace?.platform}
			subscribe={subscribe}
		/>
	);
	const changesPanel = tabs.some(
		(tab) =>
			tab.type === "changes" || tab.type === "diff" || tab.type === "compare",
	) && (
		<DiffsPanel
			comparison={activeTab?.type === "compare" ? activeTab : undefined}
			listOnly={activeTab?.type === "diff"}
			onInteract={activeTab?.preview ? () => keepTab(activeTab.id) : undefined}
			onOpenDiff={openDiff}
			onOpenCompare={openCompare}
			onOpenInsights={openInsights}
			onWorktrees={() => setWorktrees("")}
			onOpenFile={(path, disposition) =>
				openFile(path, undefined, undefined, undefined, disposition)
			}
		/>
	);

	const centerMain = (
		<main className="relative h-full min-w-0 overflow-hidden bg-bg">
			<Group
				id="pane-split"
				elementRef={splitRef}
				orientation="horizontal"
				className="pane-group h-full min-w-0 overflow-hidden"
				data-split={split}
				disabled={!split}
				onLayoutChanged={(layout, meta) => {
					if (!meta.isUserInteraction || !split) return;
					writeStored(
						"local",
						WORKSPACE_SPLIT_KEY,
						String(layout["pane-right"]),
					);
				}}
			>
				<Panel
					id="pane-left"
					data-pane-visible={sessionVisible}
					minSize="300px"
					className="min-w-0 overflow-hidden"
				>
					<section className="h-full" aria-label="Session">
						<Activity mode={sessionVisible ? "visible" : "hidden"}>
							{sessionContent}
						</Activity>
					</section>
				</Panel>
				<ResizeHandle label="Resize workspace" hidden={!split} />
				<Panel
					id="pane-right"
					data-pane-visible={workspaceOpen}
					defaultSize={String(initialWidth) + "%"}
					minSize="320px"
					onResize={handleRightPaneResize}
					className="min-w-0 overflow-hidden"
				>
					<section
						id="workspace"
						aria-label="Workspace"
						className={split ? "h-full border-l border-border" : "h-full"}
					>
						<WorkspaceBody
							tab={activeTab}
							position={sidebarPosition}
							files={filesPanel}
							changes={changesPanel}
							fileToolbar={fileToolbar}
							documentActions={documentActions}
							searching={workspaceSearching}
							onSearch={(open) => {
								if (open) focusFileSearch();
								else setWorkspaceSearching(false);
							}}
							onBrowse={showNavigator}
						>
							{workspaceContent}
						</WorkspaceBody>
					</section>
				</Panel>
			</Group>
		</main>
	);

	const sessionsToggle = (
		<button
			type="button"
			data-window-interactive
			className="toolbar-button relative"
			onClick={toggleSessions}
			aria-pressed={sessionsDocked}
			aria-busy={(!!opening && !sessionsDocked) || undefined}
			title={
				sessionsDocked
					? "Hide sessions"
					: needsInput
						? `Show sessions · ${needsInput} ${needsInput === 1 ? "needs" : "need"} you`
						: "Show sessions"
			}
			aria-label={sessionsDocked ? "Hide sessions" : "Show sessions"}
		>
			{sessionsDocked ? (
				<PanelLeftClose size={17} />
			) : opening ? (
				<Loader2 size={16} className="animate-spin" />
			) : (
				<PanelLeftOpen size={17} />
			)}
			{!sessionsDocked && needsInput > 0 && (
				<span
					data-needs-you={needsInput}
					aria-hidden="true"
					className="absolute top-0.5 right-0 min-w-[14px] rounded-full bg-warning px-1 text-center text-[9px] leading-[14px] font-semibold text-bg tabular-nums"
				>
					{needsInput}
				</span>
			)}
		</button>
	);
	const sessionsTitlebar = mobile ? null : (
		<div
			data-window-interactive
			data-titlebar-sessions
			className={`relative z-20 flex shrink-0 items-center overflow-hidden pl-1 ${sessionsDocked ? "pr-2" : "pr-1"}`}
			style={{
				width: sessionsDocked
					? "calc(var(--sessions-panel-width) - var(--window-controls-inset) - var(--window-menu-inset))"
					: "44px",
			}}
		>
			{sessionsToggle}
			{sessionsDocked && (
				<>
					<div className="min-w-0 flex-1" />
					<SessionsToolbar />
				</>
			)}
		</div>
	);
	const sessionToolbar = (
		<div
			data-titlebar-session
			className="flex min-w-0 flex-1 items-center gap-1 px-2"
		>
			{sessionTitle ? (
				<h1
					data-session-title
					className="min-w-0 flex-1 truncate px-2 text-sm font-medium text-fg"
				>
					{sessionTitle}
				</h1>
			) : (
				<div className="flex-1" />
			)}
			<div
				data-window-interactive
				data-titlebar-actions
				className="flex shrink-0 items-center gap-0.5"
			>
				{(usage.inputTokens > 0 || usage.outputTokens > 0) && (
					<UsageIndicator {...usage} />
				)}
				{activeTaskActivity.available && (
					<button
						type="button"
						className="toolbar-button"
						onClick={agentsShown ? hideWorkspace : showTasks}
						aria-pressed={agentsShown}
						title={agentsShown ? "Hide agents" : "Show agents"}
						aria-label={agentsShown ? "Hide agents" : "Show agents"}
					>
						<Bot
							size={16}
							className={
								activeTaskActivity.working
									? "animate-pulse text-accent"
									: undefined
							}
						/>
					</button>
				)}
				{showNewSession && (
					<button
						type="button"
						className="toolbar-button"
						title="New session"
						aria-label="New session"
						onClick={() => handleNewSession()}
					>
						<SquarePen size={16} />
					</button>
				)}
				{!workspaceOpen && (
					<button
						type="button"
						aria-controls="workspace"
						aria-expanded={false}
						className="toolbar-button"
						title={"Open workspace · " + shortcut("W")}
						aria-label="Open workspace"
						onClick={showWorkspace}
					>
						<Plus size={18} />
					</button>
				)}
			</div>
		</div>
	);
	const workspaceToolbar = workspaceOpen && (
		<div
			data-titlebar-workspace
			className={
				split
					? "flex shrink-0 items-center gap-1 overflow-hidden border-l border-border px-2"
					: "flex min-w-0 flex-1 items-center gap-1 overflow-hidden px-2"
			}
			style={
				split
					? {
							width:
								"calc(var(--right-pane-width) - var(--window-controls-reserve-end))",
						}
					: undefined
			}
		>
			{tabs.length > 0 && (
				<TabStrip
					tabs={tabs}
					dirtyPaths={dirtyPaths}
					activeTabId={activeTabId}
					dragTabId={dragTabId}
					onActivate={activateTab}
					onClose={(tab) => void requestCloseTab(tab.id)}
					onKeepOpen={keepTab}
					onContextMenu={(x, y, tabId) => setTabMenu({ x, y, tabId })}
					onDragStart={setDragTabId}
					onDragEnd={() => setDragTabId(null)}
					onDropTab={handleStripDrop}
				/>
			)}
			<WorkspaceControls
				actions={workspaceActions}
				fileToolbarRef={setFileToolbar}
				fullscreen={fullscreen}
				onFullscreen={compact ? undefined : toggleFullscreen}
				onHide={mobile ? undefined : hideWorkspace}
			/>
		</div>
	);

	const sessionsPanelElement = (
		<Panel
			key="sessions-panel"
			id="sessions-panel"
			panelRef={sessionsPanelRef}
			defaultSize={savedSessions.open ? `${savedSessions.width}px` : "0px"}
			minSize={`${SESSIONS_PANEL_MIN_SIZE}px`}
			maxSize={`${SESSIONS_PANEL_MAX_SIZE}px`}
			collapsedSize="0px"
			collapsible
			groupResizeBehavior="preserve-pixel-size"
			onResize={handleSessionsResize}
			data-layout-panel="sessions"
			inert={!sessionsDocked}
			className="h-full overflow-hidden"
		>
			{sessionsDocked && (
				<aside
					data-sessions-panel
					aria-label="Session list"
					className="flex h-full flex-col overflow-hidden border-r border-border bg-bg-surface"
				>
					<div className="min-h-0 flex-1">
						<SessionsPanel
							currentSessionId={sessionId}
							opening={opening}
							onSessionSelect={openSession}
							onResumeDraft={selectSession}
							onSessionDelete={(id, title) => setSessionDelete({ id, title })}
							onSessionFork={(id) => void handleSessionFork(id)}
							onOpenProject={(uri, name) => void switchProject(uri, name)}
						/>
					</div>
				</aside>
			)}
		</Panel>
	);
	const sessionsResizeHandle = (
		<ResizeHandle
			key="sessions-resize"
			label="Resize Session List"
			hidden={!sessionsDocked}
		/>
	);
	const centerPanelElement = (
		<Panel
			key="center"
			id="center"
			minSize={`${CENTER_PANEL_MIN_SIZE}px`}
			data-layout-panel="center"
			className="relative flex h-full min-w-0 flex-col overflow-hidden bg-bg"
		>
			{centerMain}
		</Panel>
	);

	return (
		<div
			ref={appRef}
			data-mobile-layout={mobile || undefined}
			data-workspace-mode={workspaceMode}
			className="relative flex h-dvh flex-col bg-bg text-fg"
			style={
				{
					"--sessions-panel-width": `${savedSessions.width}px`,
					"--right-pane-width": String(initialWidth) + "%",
				} as CSSProperties
			}
		>
			<FleetWatch shown={shownChats} onOpen={(id) => openSession(id)} />
			{mobile && (
				<MobileNavigation
					opening={opening}
					title={sessionTitle}
					onResumeDraft={selectSession}
					connected={connected}
					running={phase !== "idle"}
					currentSessionId={sessionId}
					needsInput={needsInput}
					onSelectBackend={handleBackendSelect}
					onSelectSession={(id) => openSession(id)}
					onDeleteSession={(id, title) => setSessionDelete({ id, title })}
					onForkSession={(id) => void handleSessionFork(id)}
					onOpenProject={(uri, name) => void switchProject(uri, name)}
					onNewSession={showNewSession ? () => handleNewSession() : undefined}
					onOpenWorkspace={showWorkspace}
					workspaceToolbar={workspaceToolbar}
					onBackToSession={hideWorkspace}
				/>
			)}
			{!mobile && (
				<header
					data-window-titlebar
					className="window-titlebar relative z-10 flex shrink-0 items-stretch overflow-hidden border-b border-border bg-bg"
					aria-label="Window toolbar"
				>
					{sessionsDocked && (
						<div
							aria-hidden
							className="pointer-events-none absolute inset-y-0 left-0 border-r border-border bg-bg-surface"
							style={{ width: "var(--sessions-panel-width)" }}
						/>
					)}
					<div
						className="window-titlebar-controls-spacer shrink-0"
						aria-hidden="true"
					/>
					<AppMenu
						canCreateFile={!workspaceSwitching}
						canOpenFolder={!workspaceSwitching}
						canSave={canSaveFile}
					/>
					{sessionsTitlebar}
					{sessionVisible && sessionToolbar}
					{workspaceToolbar}
					<div
						className="window-titlebar-controls-spacer-end shrink-0"
						aria-hidden="true"
					/>
				</header>
			)}
			{tabMenu && (
				<TabContextMenu
					x={tabMenu.x}
					y={tabMenu.y}
					tabId={tabMenu.tabId}
					tabCount={tabs.length}
					preview={!!menuTab?.preview}
					onClose={() => setTabMenu(null)}
					onKeepOpen={keepTab}
					onCloseTab={(id) => closeTabs([id])}
					onCloseOthers={(id) =>
						closeTabs(tabs.filter((tab) => tab.id !== id).map((tab) => tab.id))
					}
					onCloseAll={() => closeTabs(tabs.map((tab) => tab.id))}
				/>
			)}
			<Group
				id="wingman-layout"
				orientation="horizontal"
				className="relative z-10 min-h-0 flex-1 overflow-hidden"
			>
				{!mobile && sessionsPanelElement}
				{!mobile && sessionsResizeHandle}
				{centerPanelElement}
			</Group>

			{worktrees !== null && (
				<WorktreesDialog
					initialName={worktrees}
					git={gitState.data}
					dirtyPaths={dirtyPaths}
					onClose={() => setWorktrees(null)}
					onOpenProject={(path, name) => {
						setWorktrees(null);
						void switchProject(path, name);
					}}
				/>
			)}
			{paletteOpen && (
				<CommandPalette
					settings={activeSettings}
					setSettings={setActiveSettings}
					sessionId={sessionId}
					onClose={() => {
						setPaletteOpen(false);
						setPaletteEditorActions(null);
					}}
					actions={paletteActions}
					onRunSkill={runSkill}
					onSelectSession={(id) => openSession(id)}
					onOpenFile={openFile}
				/>
			)}

			<Dialog
				open={filePathRequest !== null}
				title="Save As"
				description="Enter a path relative to the current workspace."
				onClose={() => {
					if (!filePathRequest?.submitting) {
						setFilePathRequest(null);
						cancelTabClose();
					}
				}}
				initialFocus="first"
			>
				<form
					className="contents"
					onSubmit={(event) => {
						event.preventDefault();
						void submitFilePath();
					}}
				>
					<label className="flex w-full flex-col gap-1.5 text-[11px] text-fg-muted">
						<span>File path</span>
						<input
							autoCapitalize="none"
							value={filePathRequest?.path ?? ""}
							onChange={(event) =>
								setFilePathRequest((current) =>
									current
										? {
												...current,
												path: event.target.value,
												error: undefined,
											}
										: current,
								)
							}
							onFocus={(event) => event.currentTarget.select()}
							disabled={filePathRequest?.submitting}
							autoComplete="off"
							autoCorrect="off"
							spellCheck={false}
							className="h-9 rounded-md border border-border-strong bg-bg px-2.5 text-[12px] text-fg outline-none focus:border-focus"
						/>
					</label>
					{filePathRequest?.error && (
						<div className="w-full text-[11px] text-danger" role="alert">
							{filePathRequest.error}
						</div>
					)}
					<button
						type="button"
						className={dialogButtonClass}
						disabled={filePathRequest?.submitting}
						onClick={() => {
							setFilePathRequest(null);
							cancelTabClose();
						}}
					>
						Cancel
					</button>
					<button
						type="submit"
						className={dialogPrimaryButtonClass}
						disabled={filePathRequest?.submitting}
					>
						{filePathRequest?.submitting ? "Saving..." : "Save"}
					</button>
				</form>
			</Dialog>

			<Dialog
				open={!!discardRequest}
				title={discardRequest?.title ?? ""}
				description={`${dirtyPaths.size} unsaved ${dirtyPaths.size === 1 ? "file" : "files"} will be discarded. Agents keep running in both projects.`}
				onClose={() => discardRequest?.answer(false)}
			>
				<button
					type="button"
					className={dialogButtonClass}
					onClick={() => discardRequest?.answer(false)}
				>
					Cancel
				</button>
				<button
					type="button"
					className={`${dialogButtonClass} border-danger/40 text-danger hover:bg-danger/10`}
					onClick={() => discardRequest?.answer(true)}
				>
					Discard and Switch
				</button>
			</Dialog>

			<Dialog
				open={closeRequest?.kind === "file"}
				title="Save changes before closing?"
				description={
					closeRequest?.kind === "file"
						? `“${closeRequest.tab.label}” has unsaved changes.`
						: undefined
				}
				onClose={() => {
					if (!closingFileSaving) cancelTabClose();
				}}
			>
				<button
					type="button"
					className={dialogButtonClass}
					disabled={closingFileSaving}
					onClick={cancelTabClose}
				>
					Cancel
				</button>
				<button
					type="button"
					className={`${dialogButtonClass} text-danger`}
					disabled={closingFileSaving}
					onClick={() => {
						if (closeRequest?.kind !== "file" || !closeRequest.tab.path) return;
						discardDocument(closeRequest.tab.path);
						const id = closeRequest.tab.id;
						setCloseRequest(null);
						closeTabNow(id);
					}}
				>
					Discard
				</button>
				<button
					type="button"
					className={dialogPrimaryButtonClass}
					onClick={() => void saveAndCloseFile()}
					disabled={closingFileSaving}
				>
					{closingFileSaving ? "Saving…" : "Save"}
				</button>
			</Dialog>

			<Dialog
				open={saveConflict !== null}
				title="Overwrite newer file?"
				description={
					saveConflict
						? `“${saveConflict.path.split("/").pop() || saveConflict.path}” changed on disk since you opened it. Overwriting will replace those changes.`
						: undefined
				}
				onClose={() => {
					if (!conflictFileSaving) {
						setSaveConflict(null);
						cancelTabClose();
					}
				}}
			>
				<button
					type="button"
					className={dialogButtonClass}
					onClick={() => {
						setSaveConflict(null);
						cancelTabClose();
					}}
					disabled={conflictFileSaving}
				>
					Cancel
				</button>
				<button
					type="button"
					className={dialogButtonClass}
					onClick={() => {
						if (!saveConflict) return;
						const path = saveConflict.path;
						setSaveConflict(null);
						cancelTabClose();
						void reloadDocument(path, false);
					}}
					disabled={conflictFileSaving}
				>
					Reload from disk
				</button>
				<button
					type="button"
					className={dialogPrimaryButtonClass}
					onClick={() => void overwriteChangedFile()}
					disabled={conflictFileSaving}
				>
					Overwrite
				</button>
			</Dialog>

			<Dialog
				open={workspaceEditRequest !== null}
				title={workspaceEditRequest?.label ?? "Apply workspace edit?"}
				description={
					workspaceEditRequest
						? `${workspaceEditRequest.summary.edits} ${workspaceEditRequest.summary.edits === 1 ? "edit" : "edits"} across ${workspaceEditRequest.summary.files.length} ${workspaceEditRequest.summary.files.length === 1 ? "file" : "files"}. Changes will remain unsaved in the editors until you save them.`
						: undefined
				}
				onClose={closeWorkspaceEditPreview}
			>
				{workspaceEditRequest && (
					<div className="mr-auto max-h-36 min-w-0 overflow-auto text-[11px] text-fg-muted">
						{workspaceEditRequest.summary.files.map((path) => (
							<div key={path} className="truncate py-0.5" title={path}>
								{path}
							</div>
						))}
					</div>
				)}
				<button
					type="button"
					className={dialogButtonClass}
					disabled={workspaceEditRequest?.applying}
					onClick={closeWorkspaceEditPreview}
				>
					Cancel
				</button>
				<button
					type="button"
					className={dialogPrimaryButtonClass}
					disabled={workspaceEditRequest?.applying}
					onClick={() => void confirmWorkspaceEdit()}
				>
					{workspaceEditRequest?.applying ? "Applying…" : "Apply edits"}
				</button>
			</Dialog>

			<Dialog
				open={closeRequest?.kind === "terminal"}
				title="Terminate terminal?"
				description="Closing this tab will stop the shell and any process running in it."
				onClose={cancelTabClose}
			>
				<button
					type="button"
					className={dialogButtonClass}
					onClick={cancelTabClose}
				>
					Cancel
				</button>
				<button
					type="button"
					className={`${dialogButtonClass} border-danger/40 text-danger hover:bg-danger/10`}
					onClick={() => void terminateTerminal()}
				>
					Terminate
				</button>
			</Dialog>

			<Dialog
				open={sessionDelete !== null}
				title="Delete session?"
				description={
					sessionDelete
						? deletesFiles
							? `“${sessionDelete.title}”, its saved history and its session files will be permanently deleted.`
							: `“${sessionDelete.title}” and its saved history will be permanently deleted.`
						: undefined
				}
				onClose={() => setSessionDelete(null)}
			>
				<button
					type="button"
					className={dialogButtonClass}
					disabled={sessionDeleting}
					onClick={() => setSessionDelete(null)}
				>
					Cancel
				</button>
				<button
					type="button"
					className={`${dialogButtonClass} border-danger/40 text-danger hover:bg-danger/10`}
					disabled={sessionDeleting}
					onClick={() => void confirmSessionDelete()}
				>
					{sessionDeleting ? "Deleting…" : "Delete"}
				</button>
			</Dialog>

			{draftStorageError && (
				<div
					role="alert"
					className="absolute top-12 right-3 z-140 max-w-sm rounded border border-warning bg-bg p-3 text-[12px]"
				>
					{draftStorageError}{" "}
					<button
						className="underline"
						onClick={() => void composerDrafts.flush()}
					>
						Retry saving
					</button>
				</div>
			)}
			{!connected && (
				<div
					role="status"
					title="Reconnecting to Wingman. Your drafts remain available."
					className="absolute top-2 right-3 z-140 flex items-center gap-1.5 rounded border border-border bg-bg px-2 py-1 text-[11px] text-fg-muted shadow"
				>
					<Loader2 size={12} className="animate-spin" /> Reconnecting
					<button className="underline" onClick={() => client.reconnect()}>
						Retry
					</button>
				</div>
			)}
		</div>
	);
}

/** Follows every session for the window, so that the app renders for its own
 * chats only: it marks the chats on screen read and tells the user of the
 * sessions that want them. */
function FleetWatch({
	shown,
	onOpen,
}: {
	shown: readonly string[];
	onOpen: (id: string) => void;
}) {
	const { sessions, loaded } = useFleet();
	useMarkShownRead(shown, sessions);
	useFleetNotifications(sessions, loaded, onOpen);
	return null;
}

function ResizeHandle({ label, hidden }: { label: string; hidden: boolean }) {
	return (
		<Separator
			aria-label={label}
			disabled={hidden}
			className={
				"relative z-20 -mx-1.5 w-3 shrink-0 cursor-col-resize bg-transparent outline-none " +
				(hidden ? "pointer-events-none" : "")
			}
		/>
	);
}

function TabCrashed({
	error,
	errorInfo,
}: {
	error: Error;
	errorInfo: ErrorInfo | null;
}) {
	return (
		<ErrorPanel
			title="This tab stopped rendering"
			error={error}
			errorInfo={errorInfo}
		/>
	);
}

function TabContextMenu({
	x,
	y,
	tabId,
	tabCount,
	preview,
	onClose,
	onKeepOpen,
	onCloseTab,
	onCloseOthers,
	onCloseAll,
}: {
	x: number;
	y: number;
	tabId?: string;
	tabCount: number;
	preview: boolean;
	onClose: () => void;
	onKeepOpen: (id: string) => void;
	onCloseTab: (id: string) => void;
	onCloseOthers: (id: string) => void;
	onCloseAll: () => void;
}) {
	const items: { label: string; disabled?: boolean; run: () => void }[] = [];
	if (tabId) {
		if (preview) {
			items.push({ label: "Keep Open", run: () => onKeepOpen(tabId) });
		}
		items.push({ label: "Close", run: () => onCloseTab(tabId) });
		items.push({
			label: "Close Others",
			disabled: tabCount < 2,
			run: () => onCloseOthers(tabId),
		});
	}
	items.push({ label: "Close All", run: onCloseAll });

	return (
		<FloatingMenu
			open
			onOpenChange={(open) => !open && onClose()}
			reference={{ x, y }}
			label="Tab actions"
			className="z-[100] min-w-[160px] rounded-md border border-border bg-bg-elevated/95 py-1 shadow-xl backdrop-blur-sm"
		>
			{items.map((item) => (
				<button
					type="button"
					role="menuitem"
					key={item.label}
					disabled={item.disabled}
					onClick={() => {
						onClose();
						item.run();
					}}
					className="flex w-full items-center px-3 py-1.5 text-left text-[11.5px] text-fg-muted transition-colors hover:bg-bg-hover hover:text-fg disabled:cursor-default disabled:opacity-40 disabled:hover:bg-transparent disabled:hover:text-fg-muted"
				>
					{item.label}
				</button>
			))}
		</FloatingMenu>
	);
}

function AppMenu({
	canCreateFile,
	canOpenFolder,
	canSave,
}: {
	canCreateFile: boolean;
	canOpenFolder: boolean;
	canSave: boolean;
}) {
	const [open, setOpen] = useState(false);
	const [button, setButton] = useState<HTMLButtonElement | null>(null);

	const run = (command: string) => {
		setOpen(false);
		window.dispatchEvent(new CustomEvent("shell:command", { detail: command }));
	};

	return (
		<div className="window-app-menu relative shrink-0 items-center justify-center">
			<button
				ref={setButton}
				type="button"
				className="flex h-7 w-7 items-center justify-center text-fg-dim transition-colors hover:text-fg"
				title="File menu"
				aria-label="File menu"
				aria-haspopup="menu"
				aria-expanded={open}
				onClick={() => setOpen((value) => !value)}
			>
				<MenuIcon size={14} />
			</button>
			<FloatingMenu
				open={open}
				onOpenChange={setOpen}
				reference={button}
				placement="bottom-start"
				gap={4}
				label="File"
				className="z-[140] min-w-[190px] rounded-md border border-border-subtle bg-bg-elevated py-1 text-[12px] shadow-2xl"
			>
				<AppMenuItem
					icon={<FilePlus size={12} />}
					label="New Text File"
					shortcut="Ctrl+N"
					disabled={!canCreateFile}
					onClick={() => run("new-file")}
				/>
				<AppMenuItem
					icon={<AppWindow size={12} />}
					label="New Window"
					shortcut="Ctrl+Shift+N"
					onClick={() => run("new-window")}
				/>
				<AppMenuItem
					icon={<FolderOpen size={12} />}
					label="Open Folder…"
					shortcut="Ctrl+O"
					disabled={!canOpenFolder}
					onClick={() => run("open-folder")}
				/>
				<div role="separator" className="my-1 border-t border-border-subtle" />
				<AppMenuItem
					icon={<Save size={12} />}
					label="Save"
					shortcut="Ctrl+S"
					disabled={!canSave}
					onClick={() => run("save")}
				/>
				<AppMenuItem
					icon={<SaveAll size={12} />}
					label="Save As…"
					shortcut="Ctrl+Shift+S"
					disabled={!canSave}
					onClick={() => run("save-as")}
				/>
			</FloatingMenu>
		</div>
	);
}

function AppMenuItem({
	icon,
	label,
	shortcut,
	disabled,
	onClick,
}: {
	icon: ReactNode;
	label: string;
	shortcut: string;
	disabled?: boolean;
	onClick: () => void;
}) {
	return (
		<button
			type="button"
			role="menuitem"
			disabled={disabled}
			className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-fg-muted transition-colors enabled:hover:bg-bg-hover enabled:hover:text-fg disabled:cursor-default disabled:opacity-40"
			onClick={onClick}
		>
			<span className="flex w-3.5 shrink-0 items-center justify-center text-fg-dim">
				{icon}
			</span>
			<span className="min-w-0 flex-1">{label}</span>
			<span className="ml-4 text-[10px] text-fg-dim">{shortcut}</span>
		</button>
	);
}

function UsageIndicator({
	inputTokens,
	cachedTokens,
	outputTokens,
	lastInputTokens,
	contextWindow,
}: {
	inputTokens: number;
	cachedTokens: number;
	outputTokens: number;
	lastInputTokens: number;
	contextWindow: number;
}) {
	const [open, setOpen] = useState(false);
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const visible = shouldShowContextIndicator(lastInputTokens, contextWindow);
	if (!visible && open) setOpen(false);
	if (!visible) return null;
	const used = Math.min(lastInputTokens, contextWindow);
	const usedPercent = Math.round((used / contextWindow) * 100);
	const leftPercent = contextRemainingPercent(lastInputTokens, contextWindow)!;
	const freeTokens = Math.max(0, contextWindow - used);
	const tone = leftPercent <= 10 ? "text-danger" : "text-warning";
	const hoverSummary = `${leftPercent}% context left · ${formatTokens(used)} of ${formatTokens(contextWindow)} used · ↑${formatTokens(inputTokens)} · ↓${formatTokens(outputTokens)}`;

	return (
		<>
			<button
				ref={setButton}
				type="button"
				className={`flex h-8 shrink-0 items-center rounded-md px-2 text-[11px] tabular-nums transition-colors hover:bg-bg-hover ${tone}`}
				title={hoverSummary}
				aria-label={`${leftPercent}% context left`}
				aria-haspopup="dialog"
				aria-expanded={open}
				onClick={() => setOpen((value) => !value)}
			>
				{leftPercent}%
			</button>
			<FloatingSurface
				open={open}
				onOpenChange={setOpen}
				reference={button}
				placement="bottom-end"
				gap={6}
				role="dialog"
				label="Usage information"
				className="z-[100] w-72 rounded-lg border border-border bg-bg-elevated p-3 shadow-2xl"
			>
				<div className="text-[12px] font-medium text-fg">Context usage</div>
				<div className="mt-1 text-[11px] text-fg-muted">
					{formatTokens(used)} / {formatTokens(contextWindow)} tokens ·{" "}
					{usedPercent}% used
				</div>
				<div className="mt-2 h-1.5 overflow-hidden rounded-full bg-bg-active">
					<div
						className={`h-full rounded-full ${leftPercent <= 10 ? "bg-danger" : "bg-warning"}`}
						style={{ width: `${usedPercent}%` }}
					/>
				</div>
				<dl className="mt-3 grid grid-cols-[1fr_auto] gap-x-4 gap-y-1.5 text-[11px]">
					<dt className="text-fg-dim">Free space</dt>
					<dd className="text-right font-mono text-fg-muted">
						{freeTokens.toLocaleString()} ({leftPercent}%)
					</dd>
					<dt className="text-fg-dim">Input tokens</dt>
					<dd className="text-right font-mono text-fg-muted">
						{inputTokens.toLocaleString()}
					</dd>
					<dt className="text-fg-dim">Cached input</dt>
					<dd className="text-right font-mono text-fg-muted">
						{cachedTokens.toLocaleString()}
					</dd>
					<dt className="text-fg-dim">Output tokens</dt>
					<dd className="text-right font-mono text-fg-muted">
						{outputTokens.toLocaleString()}
					</dd>
				</dl>
			</FloatingSurface>
		</>
	);
}
