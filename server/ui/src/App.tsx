import type { MessageAttachment } from "@microsoft/agent-host-protocol";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	AppWindow,
	Bot,
	ChevronLeft,
	ChevronRight,
	Compass,
	CopyX,
	FileText,
	FoldVertical,
	Folder,
	FolderOpen,
	GitCompare,
	GitFork,
	Globe,
	History,
	Inbox,
	List,
	Loader2,
	SquarePen,
	Maximize2,
	Palette,
	Minimize2,
	MessageSquarePlus,
	Monitor,
	Menu as MenuIcon,
	PanelLeftClose,
	PanelLeftOpen,
	PanelRightClose,
	PanelRightOpen,
	Search,
	Settings,
	ChartNoAxesColumn,
	Terminal,
	Wrench,
	X,
} from "lucide-react";
import {
	Activity,
	type ComponentProps,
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

import { composerGitQuery, gitStatusQuery } from "./api/git";
import { queryKeys } from "./api/query";
import { deleteSession, forkSession } from "./api/sessions";
import { listSchedules, listTasks } from "./api/tasks";
import {
	deleteTerminal,
	getTerminal,
	TerminalLaunch,
	terminalQueries,
} from "./api/terminals";
import { openNewWindow } from "./api/workspaces";
import { BrowserView } from "./components/BrowserView";
import { TurnChanges } from "./components/chat/TurnChanges";
import { ComputerUseView } from "./components/ComputerUseView";
import {
	RenameSession,
	SessionTitleActions,
	type RenameTarget,
} from "./components/SessionActions";
import {
	DesktopSessionContext,
	type DesktopSession,
} from "./components/desktop/session";
import { SessionActivity } from "./components/desktop/SessionActivity";
import { ProjectInstructions } from "./components/desktop/ProjectInstructions";
import type { DesignRequest } from "./components/design/DesignView";
import { DeviceFolderDialog } from "./components/DeviceFolderDialog";
import { DiffsPanel } from "./components/DiffsPanel";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { ErrorPanel } from "./components/ErrorScreen";
import { FileDropZone } from "./components/FileDropZone";
import type { FileTreeHandle } from "./components/FileTree";
import { LineRequests } from "./components/LineForm";
import { MarkdownWorkspace } from "./components/markdownWorkspace";
import { MobileNavigation } from "./components/MobileNavigation";
import {
	SearchDialog,
	type SearchAction,
	type SearchType,
	type SearchSkill,
} from "./components/SearchDialog";
import { SessionChatPanel } from "./components/SessionChatPanel";
import { SessionsPanel, SessionsToolbar } from "./components/SessionsPanel";
import {
	SettingsDialog,
	type SettingsPage,
} from "./components/settings/SettingsDialog";
import { TabStrip } from "./components/TabStrip";
import { TasksPanel } from "./components/TasksPanel";
import { TaskTab } from "./components/TaskTab";
import { PanelEmptyState } from "./components/ui/EmptyState";
import { Dialog, dialogButtonClass, useToast } from "./components/ui/Feedback";
import { FloatingMenu } from "./components/ui/Floating";
import { SquareDiff } from "./components/ui/icons";
import { WorkspaceBody, type NavigatorView } from "./components/WorkspaceBody";
import {
	SessionFilesPanel,
	WorkspaceFilesPanel,
} from "./components/WorkspaceFilesPanel";
import {
	StackNavigation,
	WorkspaceControls,
	WorkspaceLauncher,
	type WorkspaceAction,
} from "./components/WorkspaceViews";
import { WorktreeReview } from "./components/WorktreeReview";
import { validWorktreeName } from "./state/worktreeReview";
import { useAddFiles } from "./hooks/useAddFiles";
import { useAgents } from "./hooks/useAgents.ts";
import { useAutoHidingScrollbars } from "./hooks/useAutoHidingScrollbars";
import { useCanCompact } from "./hooks/useChatCommands";
import { useColorScheme } from "./hooks/useColorScheme";
import { useFileSettings } from "./hooks/useFileSettings";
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
import { useMobileLayout } from "./hooks/useMobileLayout.ts";
import { useWorkspaceStack } from "./hooks/useWorkspaceStack";
import { useNarrowPanel } from "./hooks/useNarrowPanel";
import { useServerQueryInvalidation } from "./hooks/useServerQueryInvalidation";
import { useSessionNavigation } from "./hooks/useSessionNavigation";
import { useSessions } from "./hooks/useSessions";
import { useSessionsPreview } from "./hooks/useSessionsPreview";
import { useWorkspaceInfo } from "./hooks/useWorkspaceInfo";
import {
	tabSession,
	type WorkspaceTab,
	type WorkspaceMode,
	type SessionTarget,
	draftSession,
	moveTab,
	placeWorkspaceTab,
} from "./mainLayout";
import { hasComposerContent } from "./state/composerDraft.ts";
import { nextAttention } from "./state/fleet.ts";
import { sessionHistory, type SessionVisit } from "./state/sessionHistory";
import { canonicalChatURI, draftKey, isDraft } from "./state/sessionStore.ts";
import {
	type ChangeProject,
	hostProject,
	workspaceClient,
} from "./state/workspaceClient.ts";
import {
	useWorkspace,
	useSessionSettings,
	draftSettingsKey,
} from "./state/workspaceContext.ts";
import type {
	CompareMode,
	DiffLayer,
	TaskEntry,
	TerminalEntry,
	TurnInputIntent,
} from "./types/protocol";
import type { TabDisposition } from "./types/tabs";
import { formatAgentName } from "./utils/agents";
import { errorText } from "./utils/errorText.ts";
import { bringsFiles, droppedItems } from "./utils/fileDrag";
import {
	defaultFileView,
	previewLabel,
	type FileView,
	textPreviewKind,
} from "./utils/filePreview";
import { IS_MAC } from "./utils/platform";
import { readStored, writeStored } from "./utils/storage.ts";
import { UsageIndicator } from "./components/UsageIndicator";
import { isAbsolutePath, workspaceFileTarget } from "./utils/workspacePath";
const TerminalView = lazy(async () => ({
	default: (await import("./components/TerminalView")).TerminalView,
}));
const FileTab = lazy(async () => {
	return { default: (await import("./components/FileTab")).FileTab };
});
const DiffTab = lazy(async () => {
	return { default: (await import("./components/DiffTab")).DiffTab };
});
const DesignView = lazy(async () => {
	return {
		default: (await import("./components/design/DesignView")).DesignView,
	};
});
type SessionDeleteRequest = { id: string; title: string } | null;
const WORKSPACE_SPLIT_KEY = "wingman.workspace.width";
function readWorkspaceWidth() {
	const width = Number(readStored("local", WORKSPACE_SPLIT_KEY));
	return width >= 15 && width <= 85 ? width : window.shell ? 52 : 58;
}
// Subscribe only to the boundary crossings, not every pixel of a resize.
const onWindowResize = (listener: () => void) => {
	window.addEventListener("resize", listener);
	return () => window.removeEventListener("resize", listener);
};
const CENTER_PANEL_MIN_SIZE = 320;
const SESSIONS_PANEL_MIN_SIZE = 200;
const SESSIONS_PANEL_DEFAULT_SIZE = 256;
const SESSIONS_PANEL_MAX_SIZE = 420;
const SESSIONS_LAYOUT_KEY = "wingman.sessions";
type SessionsLayout = { open: boolean; width: number };

// A changed default makes react-resizable-panels start the drag over.
// Capture it on mount, including a remount after a temporary auto-collapse.
function SessionsDock({ defaultSize, ...props }: ComponentProps<typeof Panel>) {
	const [initial] = useState(defaultSize);
	return <Panel {...props} defaultSize={initial} />;
}

/** How this browser last left the session list: open or not, and how wide. */
function readSessionsLayout(): SessionsLayout {
	const defaults = {
		open: !!window.shell,
		width: window.shell ? 240 : SESSIONS_PANEL_DEFAULT_SIZE,
	};
	try {
		const saved = JSON.parse(readStored("local", SESSIONS_LAYOUT_KEY) ?? "{}");
		const width = Math.round(Number(saved?.width));
		return {
			open: typeof saved?.open === "boolean" ? saved.open : defaults.open,
			width:
				width >= SESSIONS_PANEL_MIN_SIZE && width <= SESSIONS_PANEL_MAX_SIZE
					? width
					: defaults.width,
		};
	} catch {
		return defaults;
	}
}
const EMPTY_USAGE = {
	inputTokens: 0,
	cachedTokens: 0,
	outputTokens: 0,
	lastInputTokens: 0,
	contextWindow: 0,
};

const TERMINAL_SHORTCUT = IS_MAC ? "⌃⌥T" : "Ctrl+Alt+T";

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
	reviewWorktree,
}: {
	changeProject: ChangeProject;
	reviewWorktree?: string;
}) {
	useAutoHidingScrollbars();
	useColorScheme(); // Follow system changes even when no previews are mounted.
	const mobile = useMobileLayout();
	const desktop = !!window.shell && !mobile;
	const { previewTabs } = useFileSettings();
	const {
		backend: agentId,
		selectBackend,
		drafts,
		composerDrafts,
	} = useWorkspace();
	const [client] = useState(workspaceClient);
	const project = client.projectURI;
	const { back, forward } = useSyncExternalStore(
		sessionHistory.subscribe,
		sessionHistory.getSnapshot,
	);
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
		return (
			sessionHistory.draftFor(project) ??
			composerDrafts.openDrafts()[0] ??
			draftSession(agentId)
		);
	});

	const { connected, sessions, sendChat, act, dismissError, subscribe } =
		useSessions();
	useServerQueryInvalidation(subscribe, connected);
	const queryClient = useQueryClient();
	const toast = useToast();
	const workspace = useWorkspaceInfo();
	const fileTree = useRef<FileTreeHandle>(null);
	const addFiles = useAddFiles();
	const [terminalTools, setTerminalTools] = useState<HTMLDivElement | null>(
		null,
	);
	const [fileTools, setFileTools] = useState<HTMLDivElement | null>(null);
	const [sessionRef, narrowSession] = useNarrowPanel(700);
	const [splitRef, narrowCenter] = useNarrowPanel(desktop ? 560 : 660);
	const [initialWidth] = useState(readWorkspaceWidth);
	const compact = mobile || narrowCenter;
	// The session list belongs to the window, not to a tab: it stays at the
	// left whatever the center shows. Phones have their own navigation.
	const [savedSessions] = useState(readSessionsLayout);
	const [sessionsOpen, setSessionsOpen] = useState(savedSessions.open);
	const [sidebarWidth, setSidebarWidth] = useState(savedSessions.width);
	const sessionsPanelRef = usePanelRef();
	const sessionsLayoutRef = useRef(savedSessions);
	const appRef = useRef<HTMLDivElement>(null);
	const terminalsQuery = useQuery({
		...terminalQueries.list(),
	});
	const [tabs, setTabs] = useState<WorkspaceTab[]>(() =>
		reviewWorktree
			? [
					{
						id: "changes",
						type: "changes",
						label: "Changes",
						worktree: reviewWorktree,
					},
				]
			: [],
	);
	// Disabling preview keeps the current preview open, even after re-enabling it.
	if (!previewTabs && tabs.some((tab) => tab.preview)) {
		setTabs(
			tabs.map((tab) => (tab.preview ? { ...tab, preview: undefined } : tab)),
		);
	}
	const [selectedId, setSelectedId] = useState("");
	const [workspaceMode, setWorkspaceMode] = useState<WorkspaceMode>(
		reviewWorktree ? "split" : "closed",
	);
	const activeTab = tabs.find((tab) => tab.id === selectedId) ?? tabs[0];
	const activeTabId = activeTab?.id ?? "";
	// Only an explicit Open workspace should show the empty launcher. Tabs
	// can also disappear asynchronously, e.g. when a terminal exits.
	if (
		!activeTab &&
		(workspaceMode === "split" || workspaceMode === "fullscreen")
	)
		setWorkspaceMode("closed");
	if (activeTab && workspaceMode === "launcher") setWorkspaceMode("split");
	const workspaceOpen = workspaceMode !== "closed";
	const fullscreen = workspaceMode === "fullscreen";
	const vertical = desktop && compact && workspaceOpen && !fullscreen;
	const stack = useWorkspaceStack(vertical);
	const workspaceVisible = workspaceOpen && !stack.onSession;
	const activateTabId = (id: string) => {
		stack.showSession(false);
		setSelectedId(id);
		setWorkspaceMode((current) => (current === "closed" ? "split" : current));
	};
	const activateTab = (tab: WorkspaceTab) => activateTabId(tab.id);

	const [dragTabId, setDragTabId] = useState<string | null>(null);
	// Hide the list temporarily before crowding the session or workspace.
	// Neither an automatic collapse nor opening the overlay changes the
	// user's preferred width or their explicit choice to hide the list.
	const autoHideSessions = useSyncExternalStore(
		onWindowResize,
		() =>
			desktop &&
			window.innerWidth <= sidebarWidth + (workspaceOpen ? 600 : 460),
	);
	const narrowTitlebar = useSyncExternalStore(
		onWindowResize,
		() =>
			desktop &&
			window.innerWidth <
				(window.shell?.platform === "windows" && workspaceOpen ? 1000 : 441),
	);
	const smallSplit = useSyncExternalStore(
		onWindowResize,
		() => desktop && window.innerWidth < 600,
	);
	const sessionsDocked = sessionsOpen && !mobile && !autoHideSessions;
	const split = workspaceOpen && !fullscreen && !compact;
	// Dragging the split can put Windows caption buttons over the tab strip
	// even in a wide window. Reserve a usable workspace header below them.
	const caption = window.shell?.titleBar?.insets.right ?? 0;
	const [workspaceRef, underCaption] = useNarrowPanel(
		280 + caption,
		split && !!caption,
	);
	const stackedToolbar = narrowTitlebar || (split && !!caption && underCaption);
	const sessionVisible = !workspaceVisible || split;
	const showWorkspace = () => {
		stack.showSession(false);
		setWorkspaceMode(activeTab ? "split" : "launcher");
	};
	const hideWorkspace = () => setWorkspaceMode("closed");
	const canFullscreen = workspaceOpen && !!activeTab && !compact;
	const toggleFullscreen = () =>
		setWorkspaceMode(fullscreen ? "split" : "fullscreen");
	const [fileViews, setFileViews] = useState<Record<string, FileView>>({});
	const [instructionsOpen, setInstructionsOpen] = useState(false);
	const [settingsPage, setSettingsPage] = useState<SettingsPage | null>(null);
	const openSettings = () => setSettingsPage("Appearance");
	const [searchType, setSearchType] = useState<SearchType | null>(null);
	const preview = useSessionsPreview(
		!mobile && !sessionsDocked && !searchType && !settingsPage,
	);
	const searchSessions = () => setSearchType("Sessions");
	const searchCode = () => setSearchType("Code");
	const gitState = useQuery({
		...gitStatusQuery,
		enabled:
			searchType !== null ||
			activeTab?.worktree !== undefined ||
			activeTab?.type === "task",
	});
	const [composerSeed, setComposerSeed] = useState<{
		text: string;
		attachments?: MessageAttachment[];
		files?: string[];
		nonce: number;
	} | null>(null);
	const [closeRequest, setCloseRequest] = useState<WorkspaceTab | null>(null);
	const [pendingTabCloses, setPendingTabCloses] = useState<string[]>([]);
	const checkingTabCloseRef = useRef<string | null>(null);
	const cancelTabClose = () => {
		setPendingTabCloses([]);
		setCloseRequest(null);
	};
	const [sessionRename, setSessionRename] = useState<RenameTarget | null>(null);
	const [sessionDelete, setSessionDelete] =
		useState<SessionDeleteRequest>(null);
	const {
		opening,
		workspaceSwitching,
		cancelNavigation,
		requestFolderChange,
		switchProject,
		startWorktree,
		switchChat,
		followHistory,
	} = useSessionNavigation(changeProject);

	const [choosingFolder, setChoosingFolder] = useState(false);
	const changeFolder = (folder?: string | null) => {
		if (folder === undefined && client.scope.device) setChoosingFolder(true);
		else requestFolderChange(folder);
	};

	const createTerminal = () => {
		if (activeTab?.terminalLaunch && workspaceOpen) return;
		const launch = new TerminalLaunch();
		const tab: WorkspaceTab = {
			id: `terminal:${launch.uri}`,
			type: "terminal",
			label: "Terminal",
			terminalId: launch.uri,
			terminalLaunch: launch,
		};
		setTabs((prev) => [...prev, tab]);
		activateTabId(tab.id);
	};

	useEffect(() => {
		if (!terminalsQuery.data) return;
		const entries = terminalsQuery.data;
		const ids = new Set(entries.map((entry) => entry.id));
		// oxlint-disable-next-line react/set-state-in-effect -- Synchronize tabs with terminal sessions created or closed by the host.
		setTabs((prev) => {
			const next = prev.filter(
				(tab) =>
					tab.type !== "terminal" ||
					tab.terminalLaunch ||
					ids.has(tab.terminalId ?? ""),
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

	const sessionId = session.sessionId || draftKey(session.backendId ?? agentId);
	const activeSession = sessionId ? sessions[sessionId] : undefined;
	// Swarm's project is a session picker. Never send file requests against
	// its placeholder while a subscription is loading or reconnecting.
	const sessionFiles =
		client.scope.namespace === "swarm" || !!activeSession?.fileDirectory;
	const projectFolder =
		desktop && !!workspace && !workspace.sessionFolder && !sessionFiles;
	const composerGit = useQuery({ ...composerGitQuery, enabled: projectFolder });
	const sessionDirectory =
		connected && activeSession?.synchronized && activeSession.status === "ready"
			? activeSession.fileDirectory
			: undefined;
	const filesUnavailable = isDraft(sessionId)
		? "Choose a session to see files"
		: !connected
			? "Reconnecting…"
			: activeSession?.status === "error"
				? "Session unavailable"
				: !activeSession?.synchronized
					? "Opening session…"
					: "This session doesn’t share files";

	// File tabs from another session must never resolve against the new root,
	// even when both workspaces have a file with the same name.
	if (
		tabs.some(
			(tab) =>
				tab.type === "file" && tab.sessionId && tab.sessionId !== sessionId,
		)
	) {
		const remaining = tabs.filter(
			(tab) =>
				tab.type !== "file" || !tab.sessionId || tab.sessionId === sessionId,
		);
		if (activeTab?.type === "file" && activeTab.sessionId !== sessionId) {
			if (!remaining.some((tab) => tab.type === "files"))
				remaining.push({ id: "files", type: "files", label: "Files" });
			setSelectedId("files");
		}
		setTabs(remaining);
		setFileViews({});
	}
	const activeTaskSessionId = session.sessionId ?? "";
	const [activityId, setActivityId] = useState<string>();
	const activityButton = useRef<HTMLButtonElement>(null);
	const activityVisible =
		desktop && !!activeTaskSessionId && activeTaskSessionId === activityId;
	const closeActivity = () => {
		setActivityId(undefined);
		activityButton.current?.focus();
	};
	const toggleActivity = () => {
		if (activityVisible) closeActivity();
		else setActivityId(activeTaskSessionId);
	};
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
	const activePreviewKind =
		activeTab?.type === "file" ? textPreviewKind(activeTab.path ?? "") : null;
	const activeFileView =
		fileViews[activeTab?.id ?? ""] ?? defaultFileView(activeTab?.path ?? "");
	const phase = activeSession?.phase ?? "idle";
	const usage = activeSession?.usage ?? EMPTY_USAGE;
	useEffect(() => {
		if (projectFolder && phase === "idle") {
			void queryClient.invalidateQueries(
				{ queryKey: composerGitQuery.queryKey },
				{ cancelRefetch: false },
			);
		}
	}, [phase, projectFolder, queryClient]);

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
			previewTabs ? disposition : "keep",
		);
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
		disposition: TabDisposition = "preview",
		find?: WorkspaceTab["find"],
	) => {
		// Tool locations and links carry absolute paths even inside the workspace.
		if (sessionFiles) {
			if (!sessionDirectory) {
				toast({ title: filesUnavailable });
				return;
			}
			path = path.replace(/^\/data\/workspace\//, "/workspace/");
		}
		if (workspace?.path && isAbsolutePath(path)) {
			const target = workspaceFileTarget(path, workspace.path);
			if (target.external) {
				toast({ title: "This file is outside the workspace." });
				return;
			}
			path = target.path;
		}
		if (!path) return;
		if (line)
			setFileViews((previous) => ({ ...previous, ["file:" + path]: "code" }));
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
									find,
									navigationKey: (t.navigationKey ?? 0) + 1,
								}
							: t,
					),
				);
			}
			if (!previewTabs || disposition === "keep") keepTab(existing.id);
			setTabs((prev) => prev.filter((t) => t.type !== "files"));
			activateTab(existing);
			return;
		}
		const label = path.split("/").pop() || path;
		const tab: WorkspaceTab = {
			id: `file:${path}`,
			type: "file",
			sessionId: sessionFiles ? sessionId : undefined,
			label,
			path,
			line,
			column,
			find,
			navigationKey: line ? 1 : undefined,
		};
		showWorkspaceTab(tab, disposition);
	};

	const dropFiles = async (data: DataTransfer) => {
		const items = droppedItems(data);
		const added = await addFiles(items);
		if (added.length === 1 && !items[0].entry?.isDirectory) openFile(added[0]);
	};

	const handleFileMove = (from: string, to: string) => {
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
			if (!previewTabs || disposition === "keep") keepTab(existing.id);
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
		setCloseRequest((current) => (current?.id === tab.id ? null : current));
		queryClient.setQueryData<TerminalEntry[]>(
			queryKeys.terminals.list,
			(current = []) => current.filter((entry) => entry.id !== tab.terminalId),
		);
		closeTabNow(tab.id);
		return true;
	};

	const requestCloseTab = async (id: string) => {
		if (closeRequest) return false;
		const tab = tabs.find((item) => item.id === id);
		if (!tab) return true;
		if (tab.type === "terminal" && tab.terminalId) {
			if (tab.terminalLaunch) {
				// Before measurement there is no shell to close. Once creation
				// starts, checking its status too soon can leave a shell behind.
				if (!tab.terminalLaunch.request) {
					closeTabNow(id);
					return true;
				}
				try {
					await tab.terminalLaunch.request;
				} catch {
					return true; // The pane reports the failure and closes the tab.
				}
			}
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
			setCloseRequest(tab);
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
		if (!id || closeRequest || checkingTabCloseRef.current) return;
		checkingTabCloseRef.current = id;
		void closePendingTab(id).then((proceed) => {
			checkingTabCloseRef.current = null;
			setPendingTabCloses((current) =>
				proceed ? current.filter((pending) => pending !== id) : [],
			);
		});
	}, [pendingTabCloses, closeRequest]);

	const handleCloseTabKey = useEffectEvent((event: KeyboardEvent) => {
		if (
			workspaceVisible &&
			event.metaKey &&
			!event.ctrlKey &&
			!event.altKey &&
			!event.shiftKey &&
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

	const terminateTerminal = async () => {
		if (closeRequest?.terminalId) await closeTerminal(closeRequest);
	};

	const setTerminalTitle = (id: string, title: string) => {
		// The first title arrives with the host's snapshot of the new terminal.
		setTabs((prev) =>
			prev.map((tab) =>
				tab.type === "terminal" && tab.terminalId === id
					? { ...tab, label: title || tab.label, terminalLaunch: undefined }
					: tab,
			),
		);
	};

	const showSession = () => {
		if (vertical) stack.showSession(true);
		else if (compact) hideWorkspace();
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
	const revisit = (visit?: SessionVisit) => {
		if (!visit) return;
		preview.close();
		void followHistory(visit, selectSession);
	};
	const handleNewSession = (requestedBackend?: string) => {
		preview.close();
		const backend = requestedBackend ?? client.backendOf(sessionId);
		if (window.shell && workspace?.sessionFolder) {
			requestFolderChange(null, backend);
			return;
		}
		selectSession(draftSession(backend));
	};

	useEffect(() => {
		window.dispatchEvent(
			new CustomEvent("shell:command-state", {
				detail: { command: "open-folder", enabled: !workspaceSwitching },
			}),
		);
	}, [workspaceSwitching]);

	const handleShellCommand = useEffectEvent((event: Event) => {
		const command = (event as CustomEvent<unknown>).detail;
		switch (command) {
			case "new-session":
				handleNewSession();
				break;
			case "open-folder":
				changeFolder();
				break;
			case "settings":
				if (!document.querySelector('[aria-modal="true"]')) openSettings();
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
		}
	});
	useEffect(() => {
		const onShellCommand = (event: Event) => handleShellCommand(event);
		window.addEventListener("shell:command", onShellCommand);
		return () => window.removeEventListener("shell:command", onShellCommand);
	}, []);

	const device = client.scope.device;
	const handleBackendSelect = (backend: string, on = device?.id ?? "") => {
		if (on !== (device?.id ?? "")) {
			requestFolderChange(null, backend, on);
			return;
		}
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
		sessionHistory.forget(
			entry?.project ? hostProject(client.scope, entry.project.uri) : project,
			[
				id,
				...(!deletingFork && entry ? entry.forks.map((fork) => fork.id) : []),
			],
		);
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

	const handleSessionFork = async (id: string, turnId?: string) => {
		// A fork joins its session, so it opens in that session's project.
		const session = listedSession(id);
		let forked: string;
		try {
			forked = await forkSession(id, undefined, turnId);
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
				sessionHistory.attach(project, session, id);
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
		sessionHistory.forget(project, [sessionId]);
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
		// oxlint-disable-next-line react/set-state-in-effect -- The session can be deleted in another window.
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
		const target = composer.getSnapshot().worktree;
		if (target) {
			if (
				activeSession?.hasConversation ||
				phase !== "idle" ||
				!validWorktreeName(target.name)
			) {
				toast({
					title: "Check the worktree selection before sending",
					tone: "error",
				});
				return false;
			}
			const { model, effort, mode, unattended } = activeSettings;
			const settings = session.sessionId
				? {
						model: model || undefined,
						effort: effort || undefined,
						mode: mode || undefined,
						unattended,
					}
				: (drafts[draftSettingsKey(sessionId, session.id)] ?? {});
			return startWorktree(target, backend, session.id, settings, {
				text,
				files,
				images,
				attachments,
			});
		}
		let id = session.sessionId;
		try {
			id ||= await createSessionForDraft();
		} catch {
			return false;
		}
		return sendChat(id, text, files, images, intent, attachments);
	};

	const browserOff = workspace?.browser === false;
	const openLiveTab = async (type: "browser" | "computer") => {
		const label = type === "browser" ? "Browser" : "Computer";
		try {
			const id = await createSessionForDraft();
			const tab: WorkspaceTab = {
				id: `${type}:${id}`,
				type,
				label,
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
				title: `Could not open ${label}`,
				description: errorText(error),
				tone: "error",
			});
		}
	};
	// The canvas needs a writable project and this device's preview server.
	const canDesign = !device && !sessionFiles;
	const showDesign = (path?: string) => {
		const tab: WorkspaceTab = {
			id: "design",
			type: "design",
			label: path?.split("/").pop() ?? "Design",
			path,
		};
		setTabs((current) =>
			current.some((item) => item.id === tab.id)
				? current.map((item) => (item.id === tab.id ? tab : item))
				: [...current, tab],
		);
		activateTab(tab);
	};
	const openDesign = () => {
		const open = tabs.find((tab) => tab.type === "design");
		if (open) activateTab(open);
		else showDesign();
	};
	const askForDesign = ({ text, files, attachment }: DesignRequest) => {
		const { text: written, attachments } = composer.getSnapshot();
		showSession();
		composer.update({
			attachments: attachments?.filter((item) => item.displayKind !== "design"),
		});
		setComposerSeed({
			text: [written.trim(), text].filter(Boolean).join("\n"),
			files,
			attachments: [attachment],
			nonce: Date.now(),
		});
	};
	const openBrowser = async () => {
		if (browserOff) return;
		if (device) {
			toast({ title: "The browser works only with sessions on this device" });
			return;
		}
		await openLiveTab("browser");
	};
	const openComputer = () => openLiveTab("computer");
	const consumeComposerSeed = (nonce: number) => {
		setComposerSeed((current) => (current?.nonce === nonce ? null : current));
	};

	const runSkill = (skill: SearchSkill) => {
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

	// A sidebar collapse can report several intermediate pane widths during
	// one ResizeObserver delivery. Only publish the final one to the tab row,
	// which is itself observed for overflow.
	const titlebarFrame = useRef(0);
	useEffect(() => () => cancelAnimationFrame(titlebarFrame.current), []);
	const handleRightPaneResize = ({ inPixels }: PanelSize) => {
		if (inPixels <= 0) return;
		cancelAnimationFrame(titlebarFrame.current);
		titlebarFrame.current = requestAnimationFrame(() => {
			appRef.current?.style.setProperty(
				"--right-pane-width",
				Math.round(inPixels) + "px",
			);
		});
	};
	// Let the titlebar track the divider in the same frame.
	const handleSessionsResize = ({ inPixels }: PanelSize) => {
		if (autoHideSessions) return;
		const open = inPixels >= 1;
		// Resizing the window can report an intermediate width below the
		// panel minimum just before it collapses. Keep the last usable width.
		const width = open ? Math.round(inPixels) : sessionsLayoutRef.current.width;
		appRef.current?.style.setProperty("--sessions-panel-width", `${width}px`);
		setSessionsOpen(open);
		if (width >= SESSIONS_PANEL_MIN_SIZE && width <= SESSIONS_PANEL_MAX_SIZE)
			saveSessionsLayout({ open, width });
	};
	/** Remembers the list for the next load; a drag reports many sizes. */
	const saveSessionsLayout = (layout: SessionsLayout) => {
		const saved = sessionsLayoutRef.current;
		if (saved.open === layout.open && saved.width === layout.width) return;
		sessionsLayoutRef.current = layout;
		setSidebarWidth(layout.width);
		// The list opens closed where the browser keeps no storage.
		writeStored("local", SESSIONS_LAYOUT_KEY, JSON.stringify(layout));
	};
	const toggleSessions = () => {
		if (autoHideSessions) {
			preview.toggle();
			return;
		}
		preview.close();
		const panel = sessionsPanelRef.current;
		if (!panel) return;
		const open = panel.isCollapsed();
		if (open) panel.resize(`${sessionsLayoutRef.current.width}px`);
		else panel.collapse();
		setSessionsOpen(open);
		// A resize has reported the width the panel took.
		saveSessionsLayout({ open, width: sessionsLayoutRef.current.width });
	};
	// One Changes tab holds the working tree, worktree reviews or a turn’s edits.
	const showNavigator = (
		type: NavigatorView,
		changes?: WorkspaceTab["changes"],
		worktree?: string,
	) => {
		const tab: WorkspaceTab = {
			id: type,
			type,
			label: type === "files" ? "Files" : "Changes",
			changes,
			worktree,
		};
		setTabs((current) =>
			current.some((item) => item.id === type)
				? current.map((item) => (item.id === type ? tab : item))
				: [...current, tab],
		);
		activateTab(tab);
	};
	const showWorktrees = (name = "") =>
		showNavigator("changes", undefined, name);
	const returnToOrigin = (review = false) => {
		const linked = workspace?.worktree;
		if (!linked) return;
		void switchProject(
			linked.origin,
			"original workspace",
			review
				? {
						backend: session.backendId ?? agentId,
						id: "",
						reviewWorktree: linked.name,
					}
				: undefined,
		);
	};
	const showTasks = () =>
		showWorkspaceTab(
			{ id: "tasks", type: "tasks", label: "Background tasks" },
			"keep",
		);
	const agentsShown = workspaceOpen && activeTab?.type === "tasks";
	const shortcut = (key: string) => (IS_MAC ? "⌃⌥" + key : "Ctrl+Alt+" + key);
	const desktopShortcut = (key: string) =>
		desktop ? (IS_MAC ? "⇧⌘" : "Ctrl+Shift+") + key : shortcut(key);
	const toggleTerminal = () => {
		if (workspaceVisible && activeTab?.type === "terminal") {
			hideWorkspace();
			return;
		}
		const terminal =
			activeTab?.type === "terminal"
				? activeTab
				: tabs.findLast((tab) => tab.type === "terminal");
		if (terminal) activateTab(terminal);
		else createTerminal();
	};
	const filesAction: WorkspaceAction = {
		label: "Files",
		icon: Folder,
		shortcut: shortcut("F"),
		run: () => showNavigator("files"),
	};
	const changesAction: WorkspaceAction = {
		label: "Changes",
		icon: SquareDiff,
		shortcut: desktopShortcut("D"),
		run: () => showNavigator("changes"),
	};
	const terminalAction: WorkspaceAction = {
		label: "Terminal",
		icon: Terminal,
		shortcut: desktop && IS_MAC ? "⌘J" : TERMINAL_SHORTCUT,
		run: createTerminal,
	};
	const browserActions: WorkspaceAction[] = browserOff
		? []
		: [
				{
					label: "Browser",
					icon: Globe,
					shortcut: desktopShortcut("B"),
					run: () => void openBrowser(),
				},
			];
	const workspaceActions: WorkspaceAction[] = [
		...(desktop
			? [changesAction, ...browserActions, filesAction, terminalAction]
			: [filesAction, changesAction, terminalAction, ...browserActions]),
		...(workspace?.computer
			? [
					{
						label: "Computer",
						icon: Monitor,
						run: () => void openComputer(),
					},
				]
			: []),
		...(canDesign
			? [
					{
						label: "Design",
						icon: Palette,
						run: openDesign,
					},
				]
			: []),
		{ label: "Background tasks", icon: Bot, run: showTasks },
	];
	const handleShortcutKey = useEffectEvent((e: KeyboardEvent) => {
		if (settingsPage || e.isComposing) return;
		if (
			desktop &&
			!searchType &&
			!e.altKey &&
			!e.defaultPrevented &&
			!document.querySelector('[aria-modal="true"]') &&
			(IS_MAC ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey)
		) {
			const key = e.key.toLowerCase();
			const action = e.shiftKey
				? key === "d"
					? () => showNavigator("changes")
					: key === "b" && !browserOff
						? () => void openBrowser()
						: undefined
				: key === "j" && IS_MAC
					? toggleTerminal
					: undefined;
			if (action) {
				e.preventDefault();
				e.stopPropagation();
				if (!e.repeat) action();
				return;
			}
		}
		if (
			desktop &&
			sessionVisible &&
			activeTaskSessionId &&
			!searchType &&
			!e.defaultPrevented &&
			!document.querySelector('[aria-modal="true"]')
		) {
			if (
				(e.metaKey || e.ctrlKey) &&
				e.shiftKey &&
				!e.altKey &&
				e.key.toLowerCase() === "a"
			) {
				e.preventDefault();
				e.stopPropagation();
				if (!e.repeat) toggleActivity();
				return;
			}
			if (
				e.key === "Escape" &&
				activityVisible &&
				(narrowSession ||
					activityButton.current === e.target ||
					(e.target instanceof Element &&
						e.target.closest("#session-activity"))) &&
				!document.querySelector(
					'[role="menu"], [role="dialog"], [role="listbox"]',
				)
			) {
				e.preventDefault();
				e.stopPropagation();
				closeActivity();
				return;
			}
		}
		if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.isComposing) {
			const key = e.key.toLowerCase();
			if (
				key === "," &&
				!e.defaultPrevented &&
				!e.shiftKey &&
				!document.querySelector('[aria-modal="true"]')
			) {
				e.preventDefault();
				e.stopPropagation();
				if (!e.repeat) openSettings();
				return;
			}
			if (key === "f" && e.shiftKey) {
				e.preventDefault();
				e.stopPropagation();
				searchCode();
				return;
			}
			if (key === "k" || key === "p") {
				e.preventDefault();
				e.stopPropagation();
				const next = key === "p" ? "Files" : "All";
				if (!e.repeat) setSearchType(searchType === next ? null : next);
				return;
			}
		}
		if (searchType) return;
		// Match on e.code: with Alt held macOS reports the composed character
		// in e.key, and Backquote sits on a dead key in several EU layouts.
		if (
			e.ctrlKey &&
			!e.metaKey &&
			((e.altKey && e.code === "KeyT") || (!e.altKey && e.code === "Backquote"))
		) {
			e.preventDefault();
			createTerminal();
		}
		if (e.ctrlKey && e.altKey && !e.metaKey && !e.shiftKey) {
			const action = new Map<string, () => void>([
				["KeyN", goToNextAttention],
				["KeyB", () => void openBrowser()],
				["KeyD", () => showNavigator("changes")],
				["KeyF", () => showNavigator("files")],
				["KeyW", workspaceVisible ? hideWorkspace : showWorkspace],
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
		window.addEventListener("keydown", onKey, true);
		return () => window.removeEventListener("keydown", onKey, true);
	}, []);

	// The drafts store is not reactive; read it each time search opens.
	const closedDrafts =
		searchType !== null ? composerDrafts.inactiveDrafts() : [];
	const searchActions: SearchAction[] = [
		...closedDrafts.map(({ tab, preview }) => ({
			id: `recover-draft:${tab.id}`,
			label: `Recover draft: ${preview}`,
			icon: <History size={12} />,
			run: () => selectSession(tab),
		})),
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
			id: "settings",
			label: "Open settings",
			alias: "Preferences appearance chat font size theme scrolling",
			hint: IS_MAC ? "⌘," : "Ctrl+,",
			icon: <Settings size={12} className="shrink-0 text-fg-dim" />,
			run: openSettings,
		},
		{
			id: "usage",
			label: "Show usage",
			alias: "Usage tokens models",
			icon: <ChartNoAxesColumn size={12} className="shrink-0 text-fg-dim" />,
			run: () => setSettingsPage("Usage"),
		},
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
			label: workspaceVisible ? "Hide workspace" : "Open workspace",
			icon: workspaceVisible ? (
				<PanelRightClose size={12} />
			) : (
				<PanelRightOpen size={12} />
			),
			hint: shortcut("W"),
			run: workspaceVisible ? hideWorkspace : showWorkspace,
		},
		...(canFullscreen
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
		...(desktop && canDesign
			? [
					{
						id: "design",
						label: "Open Design",
						alias: "Slides artboards canvas data",
						icon: <Palette size={12} />,
						run: openDesign,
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
						run: () => showWorktrees(),
					},
				]
			: []),
		...(browserOff
			? []
			: [
					{
						id: "new-browser",
						label: "New Browser",
						icon: <Globe size={12} className="text-fg-dim shrink-0" />,
						run: () => void openBrowser(),
					},
				]),
		...(workspace?.computer
			? [
					{
						id: "computer",
						label: "Computer",
						alias: "Computer Use",
						hint: "Share a window or display with the agent",
						icon: <Monitor size={12} className="text-fg-dim shrink-0" />,
						run: () => void openComputer(),
					},
				]
			: []),
		{
			id: "new-terminal",
			label: "New Terminal",
			alias: "New shell",
			hint: TERMINAL_SHORTCUT,
			icon: <Terminal size={12} className="text-fg-dim shrink-0" />,
			run: createTerminal,
		},
		{
			id: "find-in-files",
			label: "Search in files",
			alias: "Find in files",
			hint: IS_MAC ? "⇧⌘F" : "Ctrl+Shift+F",
			icon: <Search size={12} className="text-fg-dim shrink-0" />,
			run: searchCode,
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
	useLayoutEffect(() => {
		sessionHistory.visit(project, session, hasDraft);
	}, [project, session, hasDraft]);
	const deleteEntry = sessionDelete
		? listedSession(sessionDelete.id)
		: undefined;
	const deletesFiles =
		sessionDelete &&
		(client.scope.namespace === "swarm" ||
			(deleteEntry
				? deleteEntry.id === sessionDelete.id && deleteEntry.sessionFolder
				: sessionDelete.id === sessionId && workspace?.sessionFolder));
	const showNewSession =
		hasDraft || activeSession?.hasConversation || phase !== "idle";
	const draftError = !session.sessionId
		? draftErrors[JSON.stringify([backend, session.id])]
		: undefined;
	const desktopSession: DesktopSession | null = desktop
		? {
				git: projectFolder ? composerGit.data : null,
				usage,
				tasks: activeTasks,
				onOpenFolder: () => changeFolder(),
				onInstructions: projectFolder
					? () => setInstructionsOpen(true)
					: undefined,
				onSearch: searchSessions,
				onChanges: () => showNavigator("changes"),
				onDesign: canDesign ? showDesign : undefined,
				onWorktrees: () => showWorktrees(),
				onTerminal: createTerminal,
				worktree: workspace?.worktree,
				onReturn: returnToOrigin,
				onIntegrations: () => setSettingsPage("MCP"),
				onTask: openTask,
				onFork:
					activeSettings.canFork && !isDraft(sessionId) && phase === "idle"
						? (turnId) => void handleSessionFork(sessionId, turnId)
						: undefined,
			}
		: null;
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
				onChangeFolder={window.shell ? changeFolder : undefined}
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
				draftAgent={draftError ? backend : undefined}
				onSignedIn={
					draftError
						? () => void createSessionForDraft().catch(() => {})
						: undefined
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
		if (tab.type === "changes" && tab.worktree !== undefined) {
			return (
				<WorktreeReview
					key={tab.worktree}
					initialName={tab.worktree}
					git={gitState.data}
					onClose={() => showNavigator("changes")}
					onOpenProject={(path, name) => void switchProject(path, name)}
				/>
			);
		}
		if (tab.type === "changes" && tab.changes) {
			const turn = tab.changes;
			return (
				<TurnChanges
					turn={turn}
					onAllChanges={() => showNavigator("changes")}
					onOpenFile={openFile}
				/>
			);
		}
		if (tab.type === "files") {
			return (
				<PanelEmptyState
					icon={Folder}
					title="Open files appear here"
					hint={
						sessionFiles
							? "Choose a file in this session to preview it."
							: "Pick a file in the tree, click a file path in the conversation, or drop a file here to add it."
					}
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
					toolbar={terminalTools}
					id={tab.terminalId}
					launch={tab.terminalLaunch}
					placement={
						workspaceVisible && tab === activeTab
							? split
								? "split"
								: "fullscreen"
							: undefined
					}
					onExit={(error) => {
						if (error)
							toast({
								title: "Could not create terminal",
								description: errorText(error),
								tone: "error",
							});
						closeTabNow(tab.id);
					}}
					onTitle={setTerminalTitle}
				/>
			);
		}
		if (tab.type === "browser" && tab.sessionId) {
			return (
				<BrowserView
					onTitle={
						desktop
							? (title) =>
									setTabs((current) =>
										current.map((item) =>
											item.id === tab.id && item.label !== title
												? { ...item, label: title }
												: item,
										),
									)
							: undefined
					}
					sessionId={tab.sessionId}
					viewOnly={workspace?.browserViewOnly}
				/>
			);
		}
		if (tab.type === "computer" && tab.sessionId) {
			return (
				<ComputerUseView
					sessionId={tab.sessionId}
					onChat={() => openSession(tab.sessionId!)}
					onSharing={(sharing) =>
						setTabs((current) =>
							current.map((item) =>
								item.id === tab.id ? { ...item, sharing } : item,
							),
						)
					}
				/>
			);
		}
		if (tab.type === "design") {
			if (!canDesign)
				return (
					<PanelEmptyState
						icon={Palette}
						title="Design needs a local project"
					/>
				);
			return (
				<DesignView
					desktop={desktop}
					visible={workspaceVisible && activeTab === tab}
					path={tab.path}
					onPath={showDesign}
					onAsk={askForDesign}
					onOpenFile={openFile}
				/>
			);
		}
		if (tab.type === "task" && tab.taskId) {
			return (
				<TaskTab
					key={tab.id}
					sessionId={tab.sessionId ?? ""}
					taskId={tab.taskId}
					onReviewWorktree={gitState.data ? showWorktrees : undefined}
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
		if (tab.type === "file" && tab.path) {
			if (sessionFiles && (!sessionDirectory || tab.sessionId !== sessionId))
				return <PanelEmptyState icon={Folder} title={filesUnavailable} />;
			return (
				<FileTab
					toolbar={fileTools}
					key={JSON.stringify([sessionDirectory, tab.path])}
					sessionDirectory={sessionDirectory}
					path={tab.path}
					line={tab.line}
					column={tab.column}
					navigationKey={tab.navigationKey}
					find={tab.find}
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
						Loading…
					</div>
				}
			>
				{renderTabContent(tab)}
			</Suspense>
		</ErrorBoundary>
	);

	const staysConnected = (tab: WorkspaceTab) =>
		tab.type === "browser" ||
		tab.type === "computer" ||
		(desktop && tab.type === "design") ||
		tab.type === "terminal";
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
			{!sessionFiles &&
				(activeTab?.type === "file" || activeTab?.type === "files") && (
					<FileDropZone
						label="Drop to add to the project"
						accepts={bringsFiles}
						onDrop={(data) => void dropFiles(data)}
					/>
				)}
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

	const documentActions = activeTab?.type === "file" && (
		<>
			{activePreviewKind && (
				<div
					role="group"
					aria-label="File view"
					className="flex shrink-0 gap-0.5 rounded-md border border-border p-0.5 text-[11px]"
				>
					{(["preview", "code"] as const).map((view) => {
						const label =
							view === "preview"
								? previewLabel(activePreviewKind)
								: "Show source";
						return (
							<button
								key={view}
								type="button"
								aria-pressed={activeFileView === view}
								title={label}
								aria-label={label}
								className="rounded px-2 py-0.5 text-fg-dim hover:text-fg aria-pressed:bg-bg-active aria-pressed:text-fg"
								onClick={() => {
									keepTab(activeTab.id);
									setFileViews((previous) => ({
										...previous,
										[activeTab.id]: view,
									}));
								}}
							>
								{view === "preview" ? "View" : "Code"}
							</button>
						);
					})}
				</div>
			)}
			<div ref={setFileTools} className="contents" />
			<span className="toolbar-divider" />
		</>
	);
	const filesPanel =
		tabs.some((tab) => tab.type === "file" || tab.type === "files") &&
		(sessionFiles ? (
			sessionDirectory ? (
				<SessionFilesPanel
					directory={sessionDirectory}
					treeRef={fileTree}
					currentPath={activeTab?.type === "file" ? activeTab.path : undefined}
					onFileSelect={(path, disposition) =>
						openFile(path, undefined, undefined, disposition)
					}
				/>
			) : (
				<PanelEmptyState icon={Folder} title={filesUnavailable} />
			)
		) : (
			<WorkspaceFilesPanel
				treeRef={fileTree}
				currentPath={activeTab?.type === "file" ? activeTab.path : undefined}
				subscribe={subscribe}
				onSearchResult={(path, line, column, find, disposition) =>
					openFile(path, line, column, disposition, find)
				}
				onFileSelect={(path, disposition) =>
					openFile(path, undefined, undefined, disposition)
				}
				onFileMove={handleFileMove}
				platform={workspace?.platform}
			/>
		));
	const changesPanel = tabs.some(
		(tab) =>
			tab.type === "changes" || tab.type === "diff" || tab.type === "compare",
	) && (
		<DiffsPanel
			fullWidth={!split}
			onSearch={() => setSearchType("Files")}
			comparison={activeTab?.type === "compare" ? activeTab : undefined}
			listOnly={activeTab?.type === "diff"}
			onInteract={activeTab?.preview ? () => keepTab(activeTab.id) : undefined}
			onOpenDiff={openDiff}
			onOpenCompare={openCompare}
			onWorkingTree={() => showNavigator("changes")}
			onWorktrees={() => showWorktrees()}
			onOpenFile={(path, disposition) =>
				openFile(path, undefined, undefined, disposition)
			}
		/>
	);

	const centerMain = (
		<main
			ref={stack.viewport}
			data-workspace-stack={vertical || undefined}
			className="relative h-full min-w-0 overflow-hidden bg-bg"
		>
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
					data-pane-visible={sessionVisible || vertical}
					minSize={desktop ? (smallSplit ? "280px" : "320px") : "300px"}
					className="min-w-0 overflow-hidden"
				>
					<section
						ref={sessionRef}
						inert={vertical && !sessionVisible}
						className="relative flex h-full"
						aria-label="Session"
					>
						<Activity mode={sessionVisible || vertical ? "visible" : "hidden"}>
							<div
								className="h-full min-w-0 flex-1"
								inert={activityVisible && narrowSession}
							>
								<DesktopSessionContext value={desktopSession}>
									{sessionContent}
								</DesktopSessionContext>
							</div>
							{activityVisible && desktopSession && (
								<SessionActivity
									session={desktopSession}
									agent={formatAgentName(backend, agent?.name)}
									model={activeSettings.model}
									schedules={activeSchedules}
									overlay={narrowSession}
									onClose={closeActivity}
									onUsage={() => setSettingsPage("Usage")}
									onDevices={() => setSettingsPage("Devices")}
									onTasks={showTasks}
									onFiles={() => showNavigator("files")}
								/>
							)}
						</Activity>
					</section>
				</Panel>
				<ResizeHandle label="Resize workspace" hidden={!split} />
				<Panel
					id="pane-right"
					data-pane-visible={workspaceOpen}
					defaultSize={String(initialWidth) + "%"}
					minSize={desktop ? "280px" : "320px"}
					onResize={handleRightPaneResize}
					className="min-w-0 overflow-hidden"
				>
					<section
						ref={workspaceRef}
						id="workspace"
						inert={vertical && !workspaceVisible}
						aria-label="Workspace"
						className={split ? "h-full border-l border-border" : "h-full"}
					>
						<WorkspaceBody
							tab={activeTab}
							files={filesPanel}
							changes={changesPanel}
							documentActions={documentActions}
							onSearch={sessionFiles ? undefined : () => setSearchType("Files")}
							onBrowse={showNavigator}
							onCollapseFolders={() => fileTree.current?.collapseAll()}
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
			className="toolbar-button panel-toggle relative"
			onClick={toggleSessions}
			onPointerEnter={preview.enter}
			aria-expanded={sessionsDocked || preview.visible}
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
			data-titlebar-sessions
			className={`relative z-20 flex ${sessionsDocked ? "shrink-0" : ""}`}
			style={{
				// The preview can borrow space from the title, never the workspace tabs.
				width:
					sessionsDocked || (preview.visible && sessionVisible)
						? "var(--sessions-panel-width)"
						: undefined,
			}}
			onPointerEnter={preview.visible ? preview.cancel : undefined}
			onPointerLeave={preview.visible ? preview.leave : undefined}
		>
			<div
				className="window-titlebar-controls-spacer shrink-0"
				aria-hidden="true"
			/>
			<AppMenu canOpenFolder={!workspaceSwitching} />
			<div
				data-window-interactive
				className="session-navigation relative flex shrink-0 items-center px-1"
			>
				{sessionsToggle}
				<button
					type="button"
					className="toolbar-button session-history"
					title="Back to previous session"
					aria-label="Back to previous session"
					disabled={!back}
					onClick={() => revisit(back)}
				>
					<ChevronLeft size={17} />
				</button>
				<button
					type="button"
					className="toolbar-button session-history"
					title="Forward to next session"
					aria-label="Forward to next session"
					disabled={!forward}
					onClick={() => revisit(forward)}
				>
					<ChevronRight size={17} />
				</button>
			</div>
			{(sessionsDocked || preview.visible) && (
				<div
					data-sessions-toolbar
					data-window-interactive
					className="absolute inset-y-0 left-0 -z-10 flex w-(--sessions-panel-width) items-center justify-end border-r border-border bg-bg-surface pr-1.5"
				>
					<SessionsToolbar onSettings={openSettings} />
				</div>
			)}
		</div>
	);
	const sessionToolbar = (
		<div
			data-titlebar-session
			className="flex min-w-0 flex-1 items-center gap-1 px-2"
		>
			{sessionTitle ? (
				<div className="flex min-w-0 flex-1 items-center">
					<h1
						data-session-title
						className="min-w-0 truncate pl-2 pr-1 text-sm font-medium text-fg"
					>
						{sessionTitle}
					</h1>
					{desktop && (
						<SessionTitleActions
							key={sessionId}
							id={sessionId}
							onRename={setSessionRename}
							onFork={(id) => void handleSessionFork(id)}
							onDelete={(id, title) => setSessionDelete({ id, title })}
						/>
					)}
				</div>
			) : desktop ? (
				<span className="min-w-0 flex-1 truncate px-2 text-sm text-fg-dim">
					New session
				</span>
			) : (
				<div className="flex-1" />
			)}
			<div
				data-window-interactive
				data-titlebar-actions
				className="flex shrink-0 items-center gap-0.5"
			>
				{!desktop && (usage.inputTokens > 0 || usage.outputTokens > 0) && (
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
				{showNewSession && !sessionsDocked && (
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
				{desktop && activeTaskSessionId && (
					<button
						type="button"
						className="toolbar-button"
						ref={activityButton}
						aria-expanded={activityVisible}
						aria-controls={activityVisible ? "session-activity" : undefined}
						aria-label="Session activity"
						aria-keyshortcuts={IS_MAC ? "Meta+Shift+A" : "Control+Shift+A"}
						title={`Session activity · ${IS_MAC ? "⇧⌘A" : "Ctrl+Shift+A"}`}
						onClick={toggleActivity}
					>
						<List size={17} />
					</button>
				)}
				{vertical && <StackNavigation onClick={showWorkspace} />}
				{!vertical && !workspaceVisible && (
					<button
						type="button"
						aria-controls="workspace"
						aria-expanded={false}
						className="toolbar-button panel-toggle"
						title={"Open workspace · " + shortcut("W")}
						aria-label="Open workspace"
						onClick={showWorkspace}
					>
						<PanelRightOpen size={17} />
					</button>
				)}
			</div>
		</div>
	);
	const workspaceToolbar = workspaceVisible && (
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
			<WorkspaceControls
				strip={
					tabs.length > 0 && (
						<TabStrip
							tabs={tabs}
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
					)
				}
				actions={workspaceActions}
				fullscreen={fullscreen}
				onFullscreen={canFullscreen ? toggleFullscreen : undefined}
				onHide={mobile || vertical ? undefined : hideWorkspace}
			>
				{desktop && activeTab?.type === "terminal" && (
					<div
						ref={setTerminalTools}
						className="flex shrink-0 items-center border-r border-border-strong pr-1"
					/>
				)}
				{vertical && <StackNavigation toChat onClick={showSession} />}
			</WorkspaceControls>
		</div>
	);

	const sessionsList = (
		<aside
			data-sessions-panel
			aria-label="Session list"
			className="flex h-full flex-col overflow-hidden border-r border-border bg-bg-surface"
		>
			{device && (
				<div className="flex shrink-0 items-center gap-2 border-b border-border py-1.5 pr-1.5 pl-3 text-xs">
					<span className="min-w-0 flex-1 truncate text-fg-muted">
						Sessions on {device.name}
					</span>
					<button
						type="button"
						className="shrink-0 rounded px-2 py-1 text-fg-muted hover:bg-bg-hover hover:text-fg"
						disabled={workspaceSwitching}
						onClick={() => requestFolderChange(null, "wingman", "")}
					>
						This device
					</button>
				</div>
			)}
			<div className="min-h-0 flex-1">
				<SessionsPanel
					preview={preview.visible}
					currentSessionId={sessionId}
					opening={opening}
					onNewSession={() => handleNewSession()}
					newSession={desktop && !sessionTitle}
					onSearch={searchSessions}
					onOpenFolder={desktop ? changeFolder : undefined}
					switching={workspaceSwitching}
					onDesign={
						desktop && canDesign
							? () => {
									preview.close();
									openDesign();
								}
							: undefined
					}
					designOpen={workspaceOpen && activeTab?.type === "design"}
					onTasks={
						desktop
							? () => {
									preview.close();
									showTasks();
								}
							: undefined
					}
					onIntegrations={desktopSession?.onIntegrations}
					onSessionSelect={(id) => {
						preview.close();
						openSession(id);
					}}
					onResumeDraft={(target) => {
						preview.close();
						selectSession(target);
					}}
					onSessionDelete={(id, title) => {
						preview.close();
						setSessionDelete({ id, title });
					}}
					onSessionRename={desktop ? setSessionRename : undefined}
					onSessionFork={(id) => void handleSessionFork(id)}
					onOpenProject={(uri, name) => void switchProject(uri, name)}
				/>
			</div>
		</aside>
	);
	const sessionsPanelElement = (
		<SessionsDock
			key="sessions-panel"
			id="sessions-panel"
			panelRef={sessionsPanelRef}
			defaultSize={sessionsOpen ? `${sidebarWidth}px` : "0px"}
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
			{sessionsDocked && sessionsList}
		</SessionsDock>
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
			<MarkdownWorkspace
				value={{
					root: workspace?.path ?? "",
					chat: sessionFiles ? undefined : sessionId,
					sessionDirectory,
					open: ({ path, line, column }) => {
						// An HTML link in a reply is meant to be viewed. The file
						// tree still opens HTML as source, as do links to a line.
						if (!line && textPreviewKind(path) === "html")
							setFileViews((views) => ({
								...views,
								["file:" + path]: "preview",
							}));
						openFile(path, line, column);
					},
				}}
			>
				{centerMain}
			</MarkdownWorkspace>
		</Panel>
	);

	return (
		<LineRequests
			value={{
				scope: JSON.stringify([
					session.id,
					activeTab?.id,
					activeTab?.changes?.id,
					activeTab?.worktree,
				]),
				composer,
				showSession,
			}}
		>
			<div
				ref={appRef}
				data-desktop={desktop || undefined}
				data-auto-sidebar={autoHideSessions || undefined}
				data-stacked-toolbar={stackedToolbar || undefined}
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
						onSettings={openSettings}
						onSearch={searchSessions}
						opening={opening}
						title={sessionTitle}
						onResumeDraft={(target) => {
							preview.close();
							selectSession(target);
						}}
						connected={connected}
						activity={
							activeSession?.needsInput
								? "waiting"
								: phase !== "idle"
									? "working"
									: "idle"
						}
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
						index={tabs.findIndex((tab) => tab.id === tabMenu.tabId)}
						onMove={
							desktop && menuTab
								? (position) =>
										setTabs((current) => moveTab(current, menuTab.id, position))
								: undefined
						}
						preview={!!menuTab?.preview}
						onClose={() => setTabMenu(null)}
						onKeepOpen={keepTab}
						onCloseTab={(id) => closeTabs([id])}
						onCloseOthers={(id) =>
							closeTabs(
								tabs.filter((tab) => tab.id !== id).map((tab) => tab.id),
							)
						}
						onCloseAll={() => closeTabs(tabs.map((tab) => tab.id))}
					/>
				)}
				<Group
					id="wingman-layout"
					orientation="horizontal"
					className="relative z-10 min-h-0 flex-1 overflow-hidden"
				>
					{!mobile && !autoHideSessions && sessionsPanelElement}
					{!mobile && !autoHideSessions && sessionsResizeHandle}
					{centerPanelElement}
				</Group>

				{preview.visible && (
					<div
						data-sessions-preview
						onPointerEnter={preview.cancel}
						onPointerLeave={preview.leave}
						className="absolute bottom-0 left-0 z-40 w-(--sessions-panel-width) max-w-full overflow-hidden rounded-br-xl bg-bg-surface shadow-2xl"
						style={{ top: "var(--shell-titlebar-height, 48px)" }}
					>
						{sessionsList}
					</div>
				)}
				{sessionRename && (
					<RenameSession
						target={sessionRename}
						onClose={() => setSessionRename(null)}
					/>
				)}
				{instructionsOpen && projectFolder && (
					<ProjectInstructions
						project={workspace.name}
						onClose={() => setInstructionsOpen(false)}
					/>
				)}
				{settingsPage !== null && (
					<SettingsDialog
						page={settingsPage}
						onSelect={setSettingsPage}
						onClose={() => setSettingsPage(null)}
						sessionId={sessionId}
						usage={usage}
					/>
				)}
				{choosingFolder && device && (
					<DeviceFolderDialog
						device={device}
						onClose={() => setChoosingFolder(false)}
						onOpen={(path) => {
							setChoosingFolder(false);
							requestFolderChange(path);
						}}
					/>
				)}
				{searchType !== null && (
					<SearchDialog
						settings={activeSettings}
						setSettings={setActiveSettings}
						sessionId={sessionId}
						type={searchType}
						onTypeChange={setSearchType}
						onClose={() => setSearchType(null)}
						subscribe={subscribe}
						actions={searchActions}
						onRunSkill={runSkill}
						onSelectSession={(id) => openSession(id)}
						openFiles={tabs.flatMap((tab) =>
							tab.type === "file" && tab.path ? [tab.path] : [],
						)}
						onOpenFile={(path, line, column, find) =>
							openFile(path, line, column, "preview", find)
						}
					/>
				)}

				<Dialog
					open={closeRequest !== null}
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
		</LineRequests>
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
	index,
	onMove,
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
	index: number;
	onMove?: (position: number) => void;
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
	if (tabId && onMove && tabCount > 1) {
		items.push({
			label: "Move tab left",
			disabled: index <= 0,
			run: () => onMove(index - 1),
		});
		items.push({
			label: "Move tab right",
			disabled: index >= tabCount - 1,
			run: () => onMove(index + 2),
		});
	}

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
					className="flex w-full items-center px-3 py-1.5 text-left text-[13px] text-fg-muted transition-colors hover:bg-bg-hover hover:text-fg disabled:cursor-default disabled:opacity-40 disabled:hover:bg-transparent disabled:hover:text-fg-muted"
				>
					{item.label}
				</button>
			))}
		</FloatingMenu>
	);
}

// Windows renders the File menu in the title bar. AppKit owns the macOS
// commands and their shortcuts (see app/main.go).
const fileMenu = [
	{
		command: "new-session",
		label: "New Session",
		icon: SquarePen,
		shortcut: "Ctrl+N",
	},
	{
		command: "new-window",
		label: "New Window",
		icon: AppWindow,
		shortcut: "Ctrl+Shift+N",
	},
	null,
	{
		command: "open-folder",
		label: "Open Folder…",
		icon: FolderOpen,
		shortcut: "Ctrl+O",
	},
	{
		command: "settings",
		label: "Settings…",
		icon: Settings,
		shortcut: "Ctrl+,",
	},
	null,
	{
		command: "close-window",
		label: "Close Window",
		icon: X,
		shortcut: "Ctrl+Shift+W",
	},
	{ command: "close-all", label: "Close All", icon: CopyX, shortcut: "" },
];

function AppMenu({ canOpenFolder }: { canOpenFolder: boolean }) {
	const [open, setOpen] = useState(false);
	const [button, setButton] = useState<HTMLButtonElement | null>(null);

	const run = (command: string) => {
		if (command === "open-folder" && !canOpenFolder) return;
		setOpen(false);
		window.dispatchEvent(new CustomEvent("shell:command", { detail: command }));
	};
	const handleShortcut = useEffectEvent((event: KeyboardEvent) => {
		if (
			event.defaultPrevented ||
			event.isComposing ||
			!event.ctrlKey ||
			event.metaKey ||
			event.altKey
		)
			return;
		const shortcut = `Ctrl+${event.shiftKey ? "Shift+" : ""}${event.key.toUpperCase()}`;
		const item = fileMenu.find((entry) => entry?.shortcut === shortcut);
		if (!item) return;
		event.preventDefault();
		event.stopPropagation();
		if (!event.repeat) run(item.command);
	});
	useEffect(() => {
		if (window.shell?.platform !== "windows") return;
		const onKey = (event: KeyboardEvent) => handleShortcut(event);
		window.addEventListener("keydown", onKey, true);
		return () => window.removeEventListener("keydown", onKey, true);
	}, []);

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
				{fileMenu.map((item, index) => {
					if (!item)
						return (
							<div
								key={index}
								role="separator"
								className="my-1 border-t border-border"
							/>
						);
					const { command, label, icon: Icon, shortcut } = item;
					return (
						<button
							key={command}
							type="button"
							role="menuitem"
							disabled={command === "open-folder" && !canOpenFolder}
							className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-fg-muted transition-colors enabled:hover:bg-bg-hover enabled:hover:text-fg disabled:cursor-default disabled:opacity-40"
							onClick={() => run(command)}
						>
							<Icon size={13} className="shrink-0 text-fg-dim" />
							<span className="min-w-0 flex-1">{label}</span>
							{shortcut && (
								<span
									aria-hidden="true"
									className="ml-4 text-[10px] text-fg-dim"
								>
									{shortcut}
								</span>
							)}
						</button>
					);
				})}
			</FloatingMenu>
		</div>
	);
}
