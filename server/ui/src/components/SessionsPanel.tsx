import type {
	SessionChatInputRequest,
	SessionInputRequest,
	SessionToolConfirmationRequest,
} from "@microsoft/agent-host-protocol";
import {
	Archive,
	ArchiveRestore,
	Bell,
	BellOff,
	Check,
	ChevronDown,
	ChevronRight,
	CircleAlert,
	CircleHelp,
	Eye,
	EyeOff,
	FolderOpen,
	GitFork,
	ListFilter,
	Loader2,
	MessageSquare,
	MoreHorizontal,
	Plus,
	Search,
	Trash2,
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
	keepUnread,
	useFleet,
	useFleetView,
	useListAgents,
	useHere,
	useNotificationSetting,
	useNow,
	useSessionInputNeeded,
} from "../hooks/useFleet.ts";
import { useSessionAction } from "../hooks/useSessions.ts";
import { useWorkspaceInfo } from "../hooks/useWorkspaceInfo.ts";
import { display } from "../state/ahpSession.ts";
import {
	activityStart,
	type FleetChanges,
	type FleetChat,
	type FleetFilter,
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
	updateSection,
} from "../state/fleet.ts";
import { useWorkspace } from "../state/workspaceContext.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import type { SessionTarget } from "../mainLayout";
import { formatAgentName } from "../utils/agents";
import { AgentIcon } from "./AgentIcon";
import { SessionSectionMenu } from "./SessionSectionMenu";
import { useToast } from "./ui/Feedback";
import { FloatingMenu } from "./ui/Floating";

interface Props {
	/** The chat on screen, which the list marks as current. */
	currentSessionId: string;
	opening?: string;
	onSessionSelect: (id: string) => void;
	onResumeDraft: (draft: SessionTarget) => void;
	onSessionDelete?: (id: string, title: string) => void;
	onSessionFork?: (id: string) => void;
	/** Shows another project in the window, by its URI. */
	onOpenProject?: (uri: string, name: string) => void;
	/** Keep the larger touch targets on phones. */
	touch?: boolean;
	preview?: boolean;
	onSearch: () => void;
	onNewSession?: () => void;
	onOpenFolder?: () => void;
}

const FILTERS: { id: FleetFilter; label: string; empty: string }[] = [
	{ id: "all", label: "All sessions", empty: "No sessions yet" },
	{ id: "needs-input", label: "Needs you", empty: "Nothing needs you" },
	{ id: "running", label: "Running", empty: "Nothing is running" },
	{ id: "archived", label: "Archived", empty: "No archived sessions" },
];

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

/** The list's filter and notifications. On phones, search lives here too. */
export function SessionsToolbar({
	touch = false,
	onSearch,
}: {
	touch?: boolean;
	onSearch?: () => void;
}) {
	const toast = useToast();
	const agents = useAgents();
	const agentName = useAgentName(agents);
	const { loaded, starting, counts } = useFleet();
	const notifications = useNotificationSetting();
	const [view, setView] = useFleetView();
	const { filter, provider } = view;
	const [filterButton, setFilterButton] = useState<HTMLButtonElement | null>(
		null,
	);
	const [filterOpen, setFilterOpen] = useState(false);
	const iconButton = `flex shrink-0 items-center justify-center rounded text-fg-dim transition-colors hover:bg-bg-hover hover:text-fg ${touch ? "size-11" : "size-7"}`;

	return (
		<>
			{loaded && starting.length > 0 && (
				<Loader2
					size={11}
					className="mr-1.5 shrink-0 animate-spin text-fg-dim"
					role="status"
					aria-label={`Listing sessions of ${starting.map(agentName).join(", ")}`}
				/>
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
			<button
				ref={setFilterButton}
				type="button"
				className={`${iconButton} ${filter !== "all" || provider ? "text-fg" : ""}`}
				onClick={() => setFilterOpen((value) => !value)}
				title="Filter sessions"
				aria-label="Filter sessions"
				aria-haspopup="menu"
				aria-expanded={filterOpen}
			>
				<ListFilter size={touch ? 18 : 14} />
			</button>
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
			<FloatingMenu
				open={filterOpen}
				onOpenChange={setFilterOpen}
				reference={filterButton}
				placement="bottom-end"
				label="Filter sessions"
				className={`${touch ? "z-[160]" : "z-[100]"} min-w-[180px] rounded-md border border-border bg-bg-elevated py-1 shadow-xl`}
			>
				{FILTERS.map((item) => (
					<MenuRadio
						key={item.id}
						checked={filter === item.id}
						label={item.label}
						count={
							item.id === "needs-input"
								? counts.needsInput
								: item.id === "running"
									? counts.working
									: undefined
						}
						onSelect={() => {
							setView({ filter: item.id });
							setFilterOpen(false);
						}}
					/>
				))}
				{agents.length > 1 && (
					<>
						<div className="my-1 border-t border-border-subtle" />
						<MenuRadio
							checked={!provider}
							label="All agents"
							onSelect={() => {
								setView({ provider: "" });
								setFilterOpen(false);
							}}
						/>
						{agents.map((agent) => (
							<MenuRadio
								key={agent.id}
								checked={provider === agent.id}
								label={agentName(agent.id)}
								onSelect={() => {
									setView({ provider: agent.id });
									setFilterOpen(false);
								}}
							/>
						))}
					</>
				)}
			</FloatingMenu>
		</>
	);
}

function SessionShortcut({
	label,
	onSelect,
	dialog,
	children,
}: {
	label?: string;
	onSelect?: () => void;
	dialog?: boolean;
	children: ReactNode;
}) {
	if (!onSelect) return null;
	return (
		<button
			type="button"
			className="flex min-h-[34px] w-full items-center gap-2.5 rounded-lg px-2.5 text-sm text-fg hover:bg-bg-hover active:bg-bg-active"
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
	onSessionFork,
	onOpenProject,
	touch = false,
	preview = false,
	onSearch,
	onNewSession,
	onOpenFolder,
}: Props) {
	const client = workspaceClient();
	const act = useSessionAction();
	const { backend, composerDrafts: drafts } = useWorkspace();
	const agents = useAgents();
	const { sessions, loaded, error } = useFleet();
	const ownName = useWorkspaceInfo()?.name;
	const now = useNow();
	const here = useHere();
	const [view, setView] = useFleetView();
	const { filter, provider, groupBy } = view;
	const setFilter = (next: FleetFilter) => setView({ filter: next });
	const setProvider = (next: string) => setView({ provider: next });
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
		if (!node) return;
		node.scrollTop = fleetView.position.top;
		return () => {
			fleetView.rememberPosition({ top: node.scrollTop });
		};
	}, [fleetView]);
	const agentName = useAgentName(agents);
	useListAgents(backend, agents, provider, preview);
	const groups = useMemo(
		() =>
			groupFleet(sessions, {
				filter,
				provider,
				groupBy,
				agentName,
				here,
				ownProject: client.scope.project,
				ownName,
				now,
			}),
		[
			sessions,
			filter,
			provider,
			groupBy,
			agentName,
			here,
			client,
			ownName,
			now,
		],
	);
	const otherProject = (session: FleetSession) =>
		here(session) || session.sessionFolder
			? undefined
			: session.project?.displayName;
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
	const menuFork = !!menu && menu.chat.id !== menu.session.id;
	const { listedGroups, hiddenProjects } = useMemo(() => {
		const listed = shownGroups(groups, allProjects ? Infinity : PROJECT_GROUPS);
		return {
			listedGroups: listed.groups.map((group) =>
				sectionSessions(group, view.sections[group.id], now),
			),
			hiddenProjects: listed.hidden,
		};
	}, [groups, allProjects, view.sections, now]);
	const filtered = filter !== "all" || !!provider;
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
	const showDrafts = !filtered && pending.length > 0;
	const draftView = view.sections.drafts;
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
	const emptyText = FILTERS.find((item) => item.id === filter)?.empty ?? "";
	const noMatches = (id: string) => (
		<div className="px-4.5 py-1.5 text-xs text-fg-dim">
			No matches.{" "}
			<button
				type="button"
				className="text-fg-muted underline underline-offset-2 hover:text-fg"
				onClick={() =>
					setView({
						sections: updateSection(view, id, { activity: "all", show: "all" }),
					})
				}
			>
				Clear filters
			</button>
		</div>
	);

	return (
		<nav className="flex h-full w-full flex-col" aria-label="Sessions">
			{touch ? (
				<div className="flex min-h-12 shrink-0 items-center justify-end gap-1 px-2 pb-1.5">
					<SessionsToolbar touch onSearch={onSearch} />
				</div>
			) : (
				<div className="shrink-0 px-2 pt-2 pb-4">
					<SessionShortcut label="New session" onSelect={onNewSession}>
						<Plus size={17} /> New
					</SessionShortcut>
					<SessionShortcut label="Search sessions" onSelect={onSearch} dialog>
						<Search size={17} /> Search
					</SessionShortcut>
					<SessionShortcut onSelect={onOpenFolder}>
						<FolderOpen size={17} /> Open folder
					</SessionShortcut>
				</div>
			)}
			{(filter !== "all" || provider) && (
				<div className="flex shrink-0 flex-wrap items-center gap-1 px-2 pb-1.5">
					{filter !== "all" && (
						<FilterChip
							label={FILTERS.find((item) => item.id === filter)?.label ?? ""}
							onClear={() => setFilter("all")}
						/>
					)}
					{provider && (
						<FilterChip
							label={agentName(provider)}
							onClear={() => setProvider("")}
						/>
					)}
				</div>
			)}
			<div ref={list} className="min-h-0 flex-1 overflow-y-auto pb-2">
				{!loaded && !error && (
					<div className="flex h-full items-center justify-center">
						<Loader2 size={14} className="animate-spin text-fg-dim" />
					</div>
				)}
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
					<div className="px-3 py-8 text-center text-[11px] text-fg-dim">
						{emptyText}
						{filtered && (
							<button
								type="button"
								className="mt-2 block w-full text-fg-muted underline-offset-2 hover:underline"
								onClick={() => setView({ filter: "all", provider: "" })}
							>
								Show all sessions
							</button>
						)}
					</div>
				)}
				{sections.map((group) => {
					if (group === "drafts")
						return (
							<section key="drafts" aria-label="Drafts" className="mb-4">
								<SectionHeading touch={touch} />
								{draftRows.length === 0 && noMatches("drafts")}
								<div className="px-2">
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
									// A project's group names it already.
									project={group.project ? undefined : otherProject(session)}
									onOpen={openChat}
									onMenu={openMenu}
								/>
							))}
							{open && hidden > 0 && (
								<button
									type="button"
									className={`${moreButton} ml-2`}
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
				<FloatingMenu
					open
					onOpenChange={(open) => !open && setMenu(null)}
					reference={{ x: menu.x, y: menu.y }}
					label={`Actions for ${menu.chat.title}`}
					className={`${touch ? "z-[160]" : "z-[100]"} min-w-[160px] rounded-md border border-border bg-bg-elevated py-1 shadow-xl`}
				>
					<MenuItem
						icon={<MessageSquare size={12} />}
						label={menuFork ? "Open fork" : "Open session"}
						onSelect={() => {
							onSessionSelect(menu.chat.id);
							setMenu(null);
						}}
					/>
					<MenuItem
						icon={menu.chat.unread ? <Eye size={12} /> : <EyeOff size={12} />}
						label={menu.chat.unread ? "Mark as read" : "Mark as unread"}
						onSelect={() => {
							const { chat, session } = menu;
							setMenu(null);
							if (!chat.unread) keepUnread(chat.id);
							void act(() =>
								client.markRead(
									menuFork ? chat.id : session.session,
									chat.unread,
								),
							);
						}}
					/>
					{!menuFork && (
						<MenuItem
							icon={
								menu.session.archived ? (
									<ArchiveRestore size={12} />
								) : (
									<Archive size={12} />
								)
							}
							label={menu.session.archived ? "Unarchive" : "Archive"}
							onSelect={() => {
								const { session } = menu;
								setMenu(null);
								void act(() =>
									client.archive(session.session, !session.archived),
								);
							}}
						/>
					)}
					{onSessionFork &&
						client.canFork(menu.session.provider) &&
						menu.chat.state !== "working" &&
						menu.chat.state !== "needs-input" && (
							<MenuItem
								icon={<GitFork size={12} />}
								label="Fork chat"
								onSelect={() => {
									onSessionFork(menu.chat.id);
									setMenu(null);
								}}
							/>
						)}
					{onSessionDelete && (
						<>
							<div className="my-1 border-t border-border-subtle" />
							<MenuItem
								icon={<Trash2 size={12} />}
								label={menuFork ? "Delete fork" : "Delete session"}
								danger
								onSelect={() => {
									onSessionDelete(menu.chat.id, menu.chat.title);
									setMenu(null);
								}}
							/>
						</>
					)}
				</FloatingMenu>
			)}
		</nav>
	);
}

/** The heading stays reachable when a section is collapsed or filtered empty. */
function SectionHeading({
	group,
	expanded = true,
	touch,
	onToggle,
	onNew,
	onOpen,
}: {
	group?: FleetGroup;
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
		<div className="sticky top-0 z-[1] bg-bg-surface px-2">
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

function FilterChip({
	label,
	onClear,
}: {
	label: string;
	onClear: () => void;
}) {
	return (
		<span className="flex items-center gap-1 rounded-full bg-bg-active py-0.5 pr-1 pl-2 text-[11px] text-fg-muted">
			{label}
			<button
				type="button"
				className="flex size-4 items-center justify-center rounded-full hover:bg-bg-hover hover:text-fg"
				onClick={onClear}
				aria-label={`Clear filter ${label}`}
			>
				<X size={10} />
			</button>
		</span>
	);
}

function MenuRadio({
	checked,
	label,
	count,
	onSelect,
}: {
	checked: boolean;
	label: string;
	count?: number;
	onSelect: () => void;
}) {
	return (
		<button
			type="button"
			role="menuitemradio"
			aria-checked={checked}
			onClick={onSelect}
			className={`flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-[12px] transition-colors ${checked ? "bg-bg-active text-fg" : "text-fg-muted hover:bg-bg-hover hover:text-fg"}`}
		>
			<span className="flex-1 truncate">{label}</span>
			{!!count && <span className="text-fg-dim tabular-nums">{count}</span>}
			{checked && <Check size={12} className="shrink-0" />}
		</button>
	);
}

function MenuItem({
	icon,
	label,
	danger,
	onSelect,
}: {
	icon: ReactNode;
	label: string;
	danger?: boolean;
	onSelect: () => void;
}) {
	return (
		<button
			type="button"
			role="menuitem"
			onClick={onSelect}
			className={`flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-[12px] text-fg-muted transition-colors hover:bg-bg-hover ${danger ? "hover:text-danger" : "hover:text-fg"}`}
		>
			<span className="shrink-0">{icon}</span>
			{label}
		</button>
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
					aria-label="Needs input"
				/>
			);
		case "working":
			return (
				<Loader2
					size={12}
					className="shrink-0 animate-spin text-accent"
					aria-label="Working"
				/>
			);
		case "failed":
			return (
				<CircleAlert
					size={12}
					className={`shrink-0 ${unread ? "text-danger" : "text-danger/60"}`}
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

function ChangeCount({ changes }: { changes?: FleetChanges }) {
	if (!changes || (!changes.additions && !changes.deletions)) return null;
	return (
		<span
			className="shrink-0 tabular-nums"
			title={`${changes.files} ${changes.files === 1 ? "file" : "files"} changed`}
		>
			<span className="text-success">+{changes.additions}</span>{" "}
			<span className="text-danger">−{changes.deletions}</span>
		</span>
	);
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
	project,
	onOpen,
	onMenu,
}: {
	session: FleetSession;
	current?: string;
	opening?: string;
	touch: boolean;
	now: Date;
	agent?: string;
	project?: string;
	onOpen: (id: string) => void;
	onMenu: (
		event: { clientX: number; clientY: number },
		session: FleetSession,
		chat: FleetChat,
	) => void;
}) {
	const busy = session.state === "working" || session.state === "needs-input";
	const detail = busy
		? session.activity ||
			(session.state === "needs-input" ? "Needs your input" : "Working…")
		: session.state === "failed"
			? "Failed"
			: undefined;
	const origin = [agent, project].filter(Boolean).join(" · ");
	return (
		<div
			className="mx-2 mb-0.5"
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
			>
				<div className="flex min-w-0 items-baseline gap-2">
					<span
						className={`min-w-0 flex-1 truncate text-sm ${session.unread && !busy ? "font-medium" : ""}`}
					>
						{session.title}
					</span>
					{agent && <span className="sr-only">, {agent}</span>}
					{!busy && session.changes && (
						<span className="shrink-0 text-[11px]">
							<ChangeCount changes={session.changes} />
						</span>
					)}
				</div>
				{!detail && project && (
					<div
						className="truncate text-[11px] text-fg-dim"
						title={origin}
						data-session-origin
					>
						{project}
					</div>
				)}
				{detail && (
					<div className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11px] text-fg-dim">
						<span
							className={`min-w-0 truncate ${session.state === "needs-input" ? "text-warning" : session.state === "failed" ? "text-danger" : ""}`}
							title={detail}
						>
							{detail}
						</span>
						<span className="flex-1" />
						{/* What a session does must not hide where it does it: an
						    approval in the list is given for a project. */}
						{origin && (
							<span
								className="max-w-[45%] shrink-0 truncate"
								title={origin}
								data-session-origin
							>
								{project ?? agent}
							</span>
						)}
					</div>
				)}
			</ChatRow>
			{session.sessionState === "needs-input" && (
				<SessionRequests session={session} onOpen={onOpen} />
			)}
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
				>
					<div className="flex min-w-0 items-center gap-2">
						<span
							className={`min-w-0 flex-1 truncate text-sm ${fork.unread && fork.state === "idle" ? "font-medium" : ""}`}
						>
							{fork.title}
						</span>
						<span className="text-[11px] text-fg-dim">
							<ChangeCount changes={fork.changes} />
						</span>
					</div>
				</ChatRow>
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
	children,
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
	children: ReactNode;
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
				className={`flex min-w-0 flex-1 items-start gap-2 rounded-lg px-2.5 text-left ${touch ? "min-h-11 py-3" : "min-h-8 py-1.5"}`}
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
				title={agent ? `${chat.title} · ${agent.name}` : chat.title}
				aria-current={active ? "page" : undefined}
				aria-busy={opening || undefined}
			>
				<span className="mt-1 flex empty:hidden">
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
				<div className="min-w-0 flex-1">{children}</div>
				<span
					className={`flex h-5 min-w-4 shrink-0 items-center justify-end text-[11px] text-fg-dim tabular-nums ${touch ? "" : active ? "opacity-0" : "group-focus-within:opacity-0 group-hover:opacity-0"}`}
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
		</div>
	);
}

type Answerable = SessionToolConfirmationRequest | SessionChatInputRequest;
/** Approvals and questions; tool runs and sign-ins are not the user's to answer here. */
const answerable = (request: SessionInputRequest): request is Answerable =>
	request.kind === "toolConfirmation" || request.kind === "chatInput";

/** The approval or question a session waits on, answerable in the list when it is a yes or no. */
function SessionRequests({
	session,
	onOpen,
}: {
	session: FleetSession;
	onOpen: (id: string) => void;
}) {
	const act = useSessionAction();
	const requests = useSessionInputNeeded(session.session).filter(answerable);
	const [busy, setBusy] = useState(false);
	const request = requests[0];
	if (!request) return null;
	const message =
		request.kind === "toolConfirmation"
			? display(request.toolCall.invocationMessage) ||
				request.toolCall.displayName
			: (request.request.message ?? "");
	const options =
		request.kind === "toolConfirmation" && "options" in request.toolCall
			? (request.toolCall.options ?? [])
			: [];
	const yesNo =
		request.kind === "toolConfirmation" || !request.request.questions?.length;
	// The client answers with the first option of the reply's kind.
	const answer = async (approve: boolean) => {
		setBusy(true);
		await act(
			(client) =>
				client.respond(request.chat, request.id, {
					action: approve ? "accept" : "decline",
				}),
			"The answer was not delivered",
		);
		setBusy(false);
	};
	const button =
		"min-h-6 rounded border px-2 text-[11px] transition-colors disabled:cursor-wait disabled:opacity-60";
	return (
		<div
			className="mr-1 mb-1 ml-6 rounded-md border border-warning/30 bg-warning/5 px-2 py-1.5"
			data-session-request={request.id}
		>
			{message && (
				<p
					className="line-clamp-3 text-[11px] break-words whitespace-pre-wrap text-fg-muted"
					title={message}
				>
					{message}
				</p>
			)}
			<div className="mt-1.5 flex flex-wrap items-center gap-1.5">
				{yesNo ? (
					<>
						<button
							type="button"
							disabled={busy}
							className={`${button} border-button-primary-border bg-button-primary text-button-primary-fg hover:bg-button-primary-hover`}
							onClick={() => void answer(true)}
						>
							{options.find((option) => option.kind === "approve")?.label ??
								"Allow"}
						</button>
						<button
							type="button"
							disabled={busy}
							className={`${button} border-border text-fg-muted hover:bg-bg-hover hover:text-fg`}
							onClick={() => void answer(false)}
						>
							{options.find((option) => option.kind === "deny")?.label ??
								"Deny"}
						</button>
					</>
				) : (
					<button
						type="button"
						className={`${button} border-border text-fg-muted hover:bg-bg-hover hover:text-fg`}
						onClick={() => onOpen(request.chat)}
					>
						Answer…
					</button>
				)}
				{requests.length > 1 && (
					<button
						type="button"
						className="text-[11px] text-fg-dim hover:text-fg"
						onClick={() => onOpen(request.chat)}
					>
						+{requests.length - 1} more
					</button>
				)}
			</div>
		</div>
	);
}
