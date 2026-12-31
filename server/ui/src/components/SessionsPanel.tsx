import {
	Bell,
	BellOff,
	Clock3,
	ChevronDown,
	ChevronRight,
	CircleAlert,
	CircleHelp,
	FolderOpen,
	GitFork,
	Loader2,
	MessageSquare,
	MoreHorizontal,
	Palette,
	Plug,
	Plus,
	Search,
	Settings,
	X,
} from "lucide-react";
import {
	memo,
	type ReactNode,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
	useSyncExternalStore,
} from "react";
import { useAgents } from "../hooks/useAgents.ts";
import {
	useFleet,
	useFleetView,
	useListAgents,
	useHere,
	useNotificationSetting,
	useNow,
	useSessionPins,
	useFleetSettings,
	type SessionListSettings,
} from "../hooks/useFleet.ts";

import { useWorkspaceInfo } from "../hooks/useWorkspaceInfo.ts";
import {
	activityStart,
	type FleetChat,
	type FleetGroup,
	type FleetSession,
	type FleetState,
	groupFleet,
	hasUnread,
	LIVE_GROUPS,
	relativeTime,
	sectionSessions,
	shownGroups,
	shownSessions,
} from "../state/fleet.ts";
import { useWorkspace } from "../state/workspaceContext.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import type { SessionTarget } from "../mainLayout";
import { formatAgentName } from "../utils/agents";
import { IS_MAC } from "../utils/platform";
import { AgentIcon } from "./AgentIcon";
import { ComposerFolderPicker } from "./ComposerFolderPicker";
import { SessionSectionMenu } from "./SessionSectionMenu";
import { useToast } from "./ui/Feedback";
import { SessionActions, type RenameTarget } from "./SessionActions";

interface Props {
	/** The chat on screen, which the list marks as current. */
	currentSessionId: string;
	opening?: string;
	onSessionSelect: (id: string) => void;
	onResumeDraft: (draft: SessionTarget) => void;
	onSessionDelete?: (id: string, title: string) => void;
	onSessionRename?: (target: RenameTarget) => void;
	onSessionFork?: (id: string) => void;
	/** Shows another project in the window, by its URI. */
	onOpenProject?: (uri: string, name: string) => void;
	/** Keep the larger touch targets on phones. */
	touch?: boolean;
	preview?: boolean;
	onSearch: () => void;
	onNewSession?: () => void;
	newSession?: boolean;
	onOpenFolder?: (folder?: string | null) => void;
	onDesign?: () => void;
	designOpen?: boolean;
	onTasks?: () => void;
	onIntegrations?: () => void;
	switching?: boolean;
}

/** How many sessions a group shows before it asks, and how many more each time. */
const GROUP_ROWS = 8;
const MORE_ROWS = 25;
/** How many other projects the list shows before it asks. */
const PROJECT_GROUPS = 8;
const moreButton =
	"block rounded-md px-2.5 py-1.5 text-left text-xs text-fg-dim hover:bg-bg-hover hover:text-fg";
type Menu = {
	chat: FleetChat;
	session: FleetSession;
	x: number;
	y: number;
};

function useAgentName(agents: ReturnType<typeof useAgents>) {
	return useMemo(() => {
		const names = new Map(
			agents.map((agent) => [agent.id, formatAgentName(agent.id, agent.name)]),
		);
		return (id: string) => names.get(id) ?? formatAgentName(id);
	}, [agents]);
}

/** The sidebar's trailing controls. Phones have a labeled Settings action below the list. */
export function SessionsToolbar({
	touch = false,
	onSearch,
	onSettings,
}: {
	touch?: boolean;
	onSearch?: () => void;
	onSettings?: () => void;
}) {
	const toast = useToast();
	const agents = useAgents();
	const agentName = useAgentName(agents);
	const { loaded, starting, error } = useFleet();
	const notifications = useNotificationSetting();
	const iconButton = `flex shrink-0 items-center justify-center rounded text-fg-dim transition-colors hover:bg-bg-hover hover:text-fg ${touch ? "size-11" : "size-7"}`;

	return (
		<>
			{((!loaded && !error) || starting.length > 0) && (
				<span
					className="mr-1 shrink-0 text-fg-dim"
					role="status"
					aria-label={
						starting.length > 0
							? `Listing sessions of ${starting.map(agentName).join(", ")}`
							: "Loading sessions"
					}
				>
					<Loader2 size={13} className="animate-spin" />
				</span>
			)}
			{onSearch && (
				<button
					type="button"
					className={iconButton}
					aria-haspopup="dialog"
					onClick={onSearch}
					title="Search sessions"
					aria-label="Search sessions"
				>
					<Search size={18} />
				</button>
			)}
			{notifications.supported && (
				<button
					type="button"
					className={iconButton}
					onClick={() =>
						void notifications.set(!notifications.enabled).then((done) => {
							if (!done)
								toast({
									title: "Notifications are blocked",
									description:
										"Allow notifications for this site in the browser settings.",
									tone: "error",
								});
						})
					}
					title={
						notifications.enabled
							? "Turn off notifications"
							: "Notify me when a session needs me or finishes"
					}
					aria-label={
						notifications.enabled
							? "Turn off notifications"
							: "Turn on notifications"
					}
					aria-pressed={notifications.enabled}
				>
					{notifications.enabled ? (
						<Bell size={touch ? 18 : 14} />
					) : (
						<BellOff size={touch ? 18 : 14} />
					)}
				</button>
			)}
			{onSettings && (
				<button
					type="button"
					className={iconButton}
					title={IS_MAC ? "Settings (⌘,)" : "Settings (Ctrl+,)"}
					aria-label="Settings"
					aria-haspopup="dialog"
					onClick={onSettings}
				>
					<Settings size={16} />
				</button>
			)}
		</>
	);
}

function SessionShortcut({
	label,
	onSelect,
	dialog,
	current,
	children,
}: {
	label?: string;
	onSelect?: () => void;
	dialog?: boolean;
	current?: boolean;
	children: ReactNode;
}) {
	if (!onSelect) return null;
	return (
		<button
			type="button"
			className="flex min-h-[34px] w-full items-center gap-2.5 rounded-lg px-2.5 text-sm text-fg hover:bg-bg-hover active:bg-bg-active aria-[current=page]:bg-bg-active"
			aria-current={current ? "page" : undefined}
			aria-label={label}
			aria-haspopup={dialog ? "dialog" : undefined}
			onClick={(event) => {
				// Give the dialog a focus target to restore even in WebKit,
				// where clicking a button doesn't focus it.
				if (dialog) event.currentTarget.focus();
				onSelect();
			}}
		>
			{children}
		</button>
	);
}

/** Every agent's sessions. Live work and drafts stay ahead of the history. */
export function SessionsPanel({
	currentSessionId,
	opening,
	onSessionSelect,
	onResumeDraft,
	onSessionDelete,
	onSessionRename,
	onSessionFork,
	onOpenProject,
	touch = false,
	preview = false,
	onSearch,
	onNewSession,
	newSession,
	onOpenFolder,
	onDesign,
	designOpen,
	onTasks,
	onIntegrations,
	switching = false,
}: Props) {
	const client = workspaceClient();
	const { value: pinned } = useSessionPins();
	const { backend, composerDrafts: drafts } = useWorkspace();
	const agents = useAgents();
	const { sessions, loaded: listed, error } = useFleet();
	const workspace = useWorkspaceInfo();
	const ownName = workspace?.name;
	const settings = useFleetSettings();
	const loaded = listed && !settings.isPending;
	const { groupBy, sections: sectionViews } = settings;
	const now = useNow();
	const here = useHere();
	const [view, setView] = useFleetView();
	const { archived } = view;
	const [menu, setMenu] = useState<Menu | null>(null);
	const { fleetView } = client;
	const list = useRef<HTMLDivElement>(null);
	const [more, setMore] = useState(fleetView.position.more);
	const [allProjects, setAllProjects] = useState(
		fleetView.position.allProjects,
	);
	useLayoutEffect(() => {
		fleetView.rememberPosition({ more, allProjects });
	}, [fleetView, more, allProjects]);
	// When a project changes, the old list releases its scroll position
	// before the new one is painted. Long groups stay expanded throughout.
	useLayoutEffect(() => {
		const node = list.current;
		if (!node || !loaded) return;
		node.scrollTop = fleetView.position.top;
		return () => {
			fleetView.rememberPosition({ top: node.scrollTop });
		};
	}, [fleetView, loaded]);
	const agentName = useAgentName(agents);
	useListAgents(backend, agents, undefined, preview);
	const groups = useMemo(
		() =>
			groupFleet(sessions, {
				pinned: onSessionRename ? pinned : undefined,
				archived,
				groupBy,
				agentName,
				here,
				ownProject: client.scope.project,
				ownName,
				now,
			}),
		[
			sessions,
			archived,
			groupBy,
			agentName,
			here,
			client,
			ownName,
			now,
			pinned,
			onSessionRename,
		],
	);
	const expanded = (group: FleetGroup) =>
		LIVE_GROUPS.has(group.id) ||
		(view.expanded[group.id] ?? group.project?.here ?? true);
	// A row renders again only when its session changes, so what the rows
	// call keeps its identity while the panel renders.
	const select = useRef(onSessionSelect);
	useEffect(() => {
		select.current = onSessionSelect;
	});
	const openChat = useCallback((id: string) => select.current(id), []);
	const openMenu = useCallback(
		(
			event: { clientX: number; clientY: number },
			session: FleetSession,
			chat: FleetChat,
		) => setMenu({ session, chat, x: event.clientX, y: event.clientY }),
		[],
	);

	const { listedGroups, hiddenProjects } = useMemo(() => {
		const listed = shownGroups(groups, allProjects ? Infinity : PROJECT_GROUPS);
		return {
			listedGroups: listed.groups.map((group) =>
				sectionSessions(group, sectionViews[group.id], now),
			),
			hiddenProjects: listed.hidden,
		};
	}, [groups, allProjects, sectionViews, now]);
	const inactive = useSyncExternalStore(
		drafts.subscribe,
		drafts.inactiveDrafts,
	);
	const pending = useMemo(() => {
		const listed = new Set(
			sessions.flatMap((s) => [s.id, ...s.forks.map((f) => f.id)]),
		);
		return inactive.filter(
			({ tab }) => !tab.sessionId || !listed.has(tab.sessionId),
		);
	}, [inactive, sessions]);
	const showDrafts = !archived && pending.length > 0;
	const draftView = sectionViews.drafts;
	const draftRows = useMemo(() => {
		if (!draftView) return pending;
		const since = activityStart(draftView.activity, now);
		const rows = pending.filter((draft) => draft.updated >= since);
		if (draftView.sortBy === "title")
			rows.sort((a, b) =>
				a.preview.localeCompare(b.preview, undefined, { numeric: true }),
			);
		return rows;
	}, [draftView, pending, now]);
	// Keep approvals and running sessions ahead of unfinished drafts.
	const sections: (FleetGroup | "drafts")[] = loaded ? [...listedGroups] : [];
	if (showDrafts) {
		const lastLive = listedGroups.findLastIndex((group) =>
			LIVE_GROUPS.has(group.id),
		);
		sections.splice(lastLive + 1, 0, "drafts");
	}
	const noMatches = (id: string) => (
		<div className="px-2.5 py-1.5 text-xs text-fg-dim">
			No matches.{" "}
			<button
				type="button"
				className="text-fg-muted underline underline-offset-2 hover:text-fg"
				onClick={() =>
					settings.setSection(id, { activity: "all", show: "all" })
				}
			>
				Clear filters
			</button>
		</div>
	);

	return (
		<nav
			className="@container flex h-full w-full flex-col"
			aria-label="Sessions"
		>
			{touch ? (
				<div className="flex min-h-12 shrink-0 items-center justify-end gap-1 px-2 pb-1.5">
					<SessionsToolbar touch onSearch={onSearch} />
				</div>
			) : (
				<div className="shrink-0 px-2 pt-2 pb-4">
					<SessionShortcut
						label="New session"
						onSelect={onNewSession}
						current={newSession && !designOpen}
					>
						<Plus size={17} /> New
					</SessionShortcut>
					<SessionShortcut label="Search sessions" onSelect={onSearch} dialog>
						<Search size={17} /> Search
					</SessionShortcut>
					{onOpenFolder && workspace && (
						<ComposerFolderPicker
							sidebar
							workspace={workspace}
							onChangeFolder={onOpenFolder}
							onBrowseFiles={() => onOpenFolder()}
							switching={switching}
						/>
					)}
					<SessionShortcut
						label="Design mode"
						onSelect={onDesign}
						current={designOpen}
					>
						<Palette size={17} /> Design
					</SessionShortcut>
					<SessionShortcut onSelect={onTasks}>
						<Clock3 size={17} /> Tasks
					</SessionShortcut>
					<SessionShortcut onSelect={onIntegrations} dialog>
						<Plug size={17} /> Integrations
					</SessionShortcut>
				</div>
			)}
			{archived && groups.length > 0 && (
				<div className="flex shrink-0 px-2 pb-1.5">
					<button
						type="button"
						className="flex items-center gap-1 rounded-full bg-bg-active px-2 py-1 text-xs text-fg-muted hover:text-fg"
						onClick={() => setView({ archived: false })}
						aria-label="Show all sessions"
					>
						Archived <X size={12} />
					</button>
				</div>
			)}
			<div
				ref={list}
				className="session-scroll min-h-0 flex-1 overflow-y-auto pb-2"
			>
				{error && !loaded && (
					<div
						role="alert"
						className="px-3 py-8 text-center text-sm text-danger"
					>
						<p>Could not load sessions.</p>
						<button
							type="button"
							className="mt-2 min-h-11 rounded-md border border-border px-4"
							onClick={() => void client.catalog.reload().catch(() => {})}
						>
							Retry
						</button>
					</div>
				)}
				{loaded && !showDrafts && groups.length === 0 && (
					<div className="flex flex-col items-center gap-1.5 px-3 py-3 text-center text-[13px] text-fg-dim">
						{archived
							? "No archived sessions"
							: sessions.length
								? "No active sessions"
								: "No sessions yet"}
						{(archived || sessions.length > 0) && (
							<button
								type="button"
								className={`rounded-lg bg-bg-active px-2.5 text-sm text-fg hover:bg-bg-hover ${touch ? "min-h-11" : "min-h-7"}`}
								onClick={() => setView({ archived: !archived })}
							>
								{archived ? "Show all sessions" : "View archived"}
							</button>
						)}
					</div>
				)}
				{sections.map((group) => {
					if (group === "drafts")
						return (
							<section key="drafts" aria-label="Drafts" className="mb-4">
								<SectionHeading touch={touch} settings={settings} />
								{draftRows.length === 0 && noMatches("drafts")}
								<div>
									{draftRows.map(({ tab, preview }) => (
										<button
											key={tab.id}
											type="button"
											title={preview}
											className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-sm text-fg-muted hover:bg-bg-hover hover:text-fg ${touch ? "min-h-11" : "min-h-[34px]"}`}
											onClick={() => onResumeDraft(tab)}
										>
											<MessageSquare
												size={14}
												className="shrink-0 text-fg-dim"
											/>
											<span className="truncate">{preview}</span>
										</button>
									))}
								</div>
							</section>
						);

					const open = expanded(group);
					const rows = open
						? shownSessions(
								group,
								GROUP_ROWS + (more[group.id] ?? 0),
								currentSessionId,
							)
						: [];
					const hidden = group.sessions.length - rows.length;
					return (
						<section
							key={group.id}
							aria-label={group.label}
							className="mb-4 last:mb-0"
						>
							<SectionHeading
								group={group}
								settings={settings}
								expanded={open}
								touch={touch}
								onToggle={() =>
									setView({
										expanded: { ...view.expanded, [group.id]: !open },
									})
								}
								onNew={group.project?.here ? onNewSession : undefined}
								onOpen={
									group.project && !group.project.here && onOpenProject
										? () => onOpenProject(group.project!.uri, group.label)
										: undefined
								}
							/>
							{open && group.sessions.length === 0 && noMatches(group.id)}
							{rows.map((session) => (
								<SessionRow
									key={session.session}
									session={session}
									current={rowChat(session, currentSessionId)}
									opening={rowChat(session, opening)}
									touch={touch}
									now={now}
									agent={
										(groupBy !== "agent" || LIVE_GROUPS.has(group.id)) &&
										(agents.length > 1 || session.provider !== "wingman")
											? agentName(session.provider)
											: undefined
									}
									onOpen={openChat}
									onMenu={openMenu}
								/>
							))}
							{open && hidden > 0 && (
								<button
									type="button"
									className={moreButton}
									onClick={() =>
										setMore({
											...more,
											[group.id]: (more[group.id] ?? 0) + MORE_ROWS,
										})
									}
								>
									Show {Math.min(hidden, MORE_ROWS)} more
									{hidden > MORE_ROWS && (
										<span className="text-fg-dim"> of {hidden}</span>
									)}
								</button>
							)}
						</section>
					);
				})}
				{loaded && hiddenProjects > 0 && (
					<button
						type="button"
						className={`${moreButton} mt-2 ml-2`}
						onClick={() => setAllProjects(true)}
					>
						Show {hiddenProjects} more{" "}
						{hiddenProjects === 1 ? "project" : "projects"}
					</button>
				)}
			</div>
			{menu && (
				<SessionActions
					session={menu.session}
					chat={menu.chat}
					reference={{ x: menu.x, y: menu.y }}
					onClose={() => setMenu(null)}
					touch={touch}
					onOpen={onSessionSelect}
					onRename={onSessionRename}
					onFork={onSessionFork}
					onDelete={onSessionDelete}
				/>
			)}
		</nav>
	);
}

/** The heading stays reachable when a section is collapsed or filtered empty. */
function SectionHeading({
	group,
	settings,
	expanded = true,
	touch,
	onToggle,
	onNew,
	onOpen,
}: {
	group?: FleetGroup;
	settings: SessionListSettings;
	expanded?: boolean;
	touch: boolean;
	onToggle?: () => void;
	onNew?: () => void;
	onOpen?: () => void;
}) {
	const id = group?.id ?? "drafts";
	const label = group?.label ?? "Drafts";
	const live = LIVE_GROUPS.has(id);
	const Chevron = expanded ? ChevronDown : ChevronRight;
	const action = onNew ?? onOpen;
	const actionLabel = onNew
		? `New session in ${label}`
		: `Open project ${label}`;
	return (
		<div className="sticky top-0 z-[1] bg-bg-surface">
			<div className="group/heading flex min-h-8 items-center gap-0.5 rounded-lg pr-1 pl-2.5 text-fg-dim hover:bg-bg-hover hover:text-fg focus-within:bg-bg-hover has-[[aria-haspopup=menu][aria-expanded=true]]:bg-bg-hover has-[[aria-haspopup=menu][aria-expanded=true]]:text-fg">
				{group && !live ? (
					<h3 className="min-w-0 flex-1">
						<button
							type="button"
							className={`flex w-full items-center gap-1.5 rounded text-left text-[13px] font-medium hover:text-fg ${touch ? "min-h-11" : "min-h-8"}`}
							onClick={onToggle}
							aria-expanded={expanded}
							title={group.project?.uri ? decodeURI(group.project.uri) : label}
						>
							<span className="min-w-0 truncate">{label}</span>
							<Chevron size={13} className="shrink-0" aria-hidden="true" />
							{!expanded && (
								<span className="text-[11px] font-normal tabular-nums">
									{group.sessions.length}
								</span>
							)}
							{!expanded && group.sessions.some(hasUnread) && (
								<span
									className="size-1.5 shrink-0 rounded-full bg-info"
									role="img"
									aria-label="Unread"
								/>
							)}
						</button>
					</h3>
				) : (
					<h3
						className={`flex min-w-0 flex-1 items-center gap-1.5 text-xs font-medium ${id === "needs-input" ? "text-warning" : ""}`}
					>
						{label}
						{group && (
							<span className="font-normal tabular-nums">
								{group.sessions.length}
							</span>
						)}
					</h3>
				)}
				<SessionSectionMenu
					id={id}
					settings={settings}
					label={label}
					touch={touch}
					projectAction={!!action}
				/>
				{action && (
					<button
						type="button"
						className={`flex shrink-0 items-center justify-center rounded-md text-fg-muted hover:bg-bg-active hover:text-fg ${touch ? "size-11" : "size-6 opacity-0 group-focus-within/heading:opacity-100 group-hover/heading:opacity-100 group-has-[[aria-haspopup=menu][aria-expanded=true]]/heading:opacity-100"}`}
						onClick={action}
						aria-label={actionLabel}
						title={actionLabel}
					>
						{onNew ? <Plus size={17} /> : <FolderOpen size={touch ? 18 : 15} />}
					</button>
				)}
			</div>
		</div>
	);
}

function StatusIcon({
	state,
	unread,
	fork,
	agent,
}: {
	state: FleetState;
	unread: boolean;
	fork?: boolean;
	/** The agent of a session, when the list holds those of several. */
	agent?: { id: string; name: string };
}) {
	switch (state) {
		case "needs-input":
			return (
				<CircleHelp
					size={12}
					className="shrink-0 text-warning"
					role="img"
					aria-label="Needs input"
				/>
			);
		case "working":
			return (
				<Loader2
					size={12}
					className="shrink-0 animate-spin text-accent"
					role="img"
					aria-label="Working"
				/>
			);
		case "failed":
			return (
				<CircleAlert
					size={12}
					className={`shrink-0 ${unread ? "text-danger" : "text-danger/60"}`}
					role="img"
					aria-label="Failed"
				/>
			);
	}
	// A session at rest shows whose it is, which a second line used to say.
	// The row names the agent in words after its title.
	if (agent && !fork)
		return (
			<span
				className="flex size-3 shrink-0 items-center justify-center opacity-70"
				aria-hidden="true"
			>
				<AgentIcon id={agent.id} size={12} />
			</span>
		);
	return fork ? (
		<GitFork size={13} className="shrink-0 text-fg-dim" aria-hidden="true" />
	) : null;
}

// Changing the active or loading chat should only rerender its own row.
function rowChat(session: FleetSession, id?: string) {
	return id &&
		(session.id === id || session.forks.some((fork) => fork.id === id))
		? id
		: undefined;
}

/** A session with its forks. The list holds thousands and the host reports
 * every step of those that work: a row renders again when its own changes. */
const SessionRow = memo(function SessionRow({
	session,
	current,
	opening,
	touch,
	now,
	agent,
	onOpen,
	onMenu,
}: {
	session: FleetSession;
	current?: string;
	opening?: string;
	touch: boolean;
	now: Date;
	agent?: string;
	onOpen: (id: string) => void;
	onMenu: (
		event: { clientX: number; clientY: number },
		session: FleetSession,
		chat: FleetChat,
	) => void;
}) {
	return (
		<div
			className="mb-0.5"
			data-session-row={session.session}
			data-session-state={session.sessionState}
		>
			<ChatRow
				chat={session}
				session={session}
				agent={agent ? { id: session.provider, name: agent } : undefined}
				active={session.id === current}
				opening={session.id === opening}
				age={relativeTime(session.modifiedAt, now)}
				touch={touch}
				onOpen={onOpen}
				onMenu={onMenu}
			/>
			{session.forks.map((fork) => (
				<ChatRow
					key={fork.id}
					chat={fork}
					session={session}
					fork
					active={fork.id === current}
					opening={fork.id === opening}
					touch={touch}
					onOpen={onOpen}
					onMenu={onMenu}
				/>
			))}
		</div>
	);
});

function ChatRow({
	chat,
	session,
	fork,
	agent,
	active,
	opening,
	age,
	touch,
	onOpen,
	onMenu,
}: {
	chat: FleetChat;
	session: FleetSession;
	fork?: boolean;
	agent?: { id: string; name: string };
	active: boolean;
	opening: boolean;
	age?: string;
	touch: boolean;
	onOpen: (id: string) => void;
	onMenu: (
		event: { clientX: number; clientY: number },
		session: FleetSession,
		chat: FleetChat,
	) => void;
}) {
	return (
		<div
			data-session-id={chat.id}
			className={`group relative flex items-stretch rounded-lg text-fg transition-colors ${fork ? "ml-4" : ""} ${active ? "bg-bg-active" : "hover:bg-bg-hover"}`}
			onContextMenu={(event) => {
				if (touch) return;
				event.preventDefault();
				onMenu(event, session, chat);
			}}
		>
			<button
				type="button"
				className={`flex min-w-0 flex-1 items-center gap-2 rounded-lg px-2.5 text-left ${touch ? "min-h-11 py-3" : "min-h-8 py-1.5"}`}
				onClick={() => onOpen(chat.id)}
				onKeyDown={(event) => {
					if (
						event.key === "ContextMenu" ||
						(event.key === "F10" && event.shiftKey)
					) {
						event.preventDefault();
						const box = event.currentTarget.getBoundingClientRect();
						onMenu(
							{ clientX: box.left + 16, clientY: box.bottom },
							session,
							chat,
						);
					}
				}}
				title={[
					chat.title,
					agent?.name,
					!session.sessionFolder && session.project?.displayName,
				]
					.filter(Boolean)
					.join(" · ")}
				aria-current={active ? "page" : undefined}
				aria-busy={opening || undefined}
			>
				<span className="flex empty:hidden">
					{opening ? (
						<span role="status">
							<Loader2 size={12} className="animate-spin" aria-hidden="true" />
							<span className="sr-only">
								Opening {session.project?.displayName || chat.title}…
							</span>
						</span>
					) : (
						<StatusIcon
							state={chat.state}
							unread={chat.unread}
							fork={fork}
							agent={agent}
						/>
					)}
				</span>
				<span
					className={`min-w-0 flex-1 truncate text-sm ${chat.unread && (chat.state === "idle" || chat.state === "failed") ? "font-medium" : ""}`}
				>
					{chat.title}
				</span>
				{agent && <span className="sr-only">{agent.name}</span>}
				<span
					className={`flex h-5 min-w-4 shrink-0 items-center justify-end text-[11px] text-fg-dim tabular-nums ${touch || chat.state === "needs-input" ? "" : active ? "opacity-0" : "group-focus-within:opacity-0 group-hover:opacity-0"}`}
				>
					{chat.unread && chat.state === "idle" ? (
						<span
							className="mr-1 size-1.5 rounded-full bg-info"
							role="img"
							aria-label="Unread"
						/>
					) : (
						age
					)}
				</span>
			</button>
			{chat.state !== "needs-input" && (
				<button
					type="button"
					className={`flex shrink-0 items-center justify-center rounded-md text-fg-muted hover:text-fg ${touch ? "min-h-11 w-11 active:bg-bg-hover" : "absolute top-0 right-0.5 size-8"} ${touch || active ? "" : "opacity-0 group-focus-within:opacity-100 group-hover:opacity-100"}`}
					aria-label={`Actions for ${chat.title}`}
					aria-haspopup="menu"
					onClick={(event) => {
						const box = event.currentTarget.getBoundingClientRect();
						onMenu({ clientX: box.left, clientY: box.bottom }, session, chat);
					}}
				>
					<MoreHorizontal size={touch ? 18 : 16} />
				</button>
			)}
		</div>
	);
}
