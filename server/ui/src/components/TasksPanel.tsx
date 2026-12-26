import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	AlertCircle,
	Bot,
	ChevronDown,
	ChevronRight,
	CircleSlash,
	Clock,
	Eye,
	Loader2,
	Pause,
	PauseCircle,
	Play,
	Square,
	Trash2,
} from "lucide-react";
import { useState, type ReactNode } from "react";
import { queryKeys } from "../api/query";
import {
	deleteSchedule,
	listSchedules,
	listTasks,
	setSchedulePaused,
	stopTask,
} from "../api/tasks";
import type { ScheduleEntry, TaskEntry } from "../types/protocol";
import { formatElapsed } from "../utils/tasks";
import { PanelEmptyState } from "./ui/EmptyState";
import { Dialog, dialogButtonClass, useToast } from "./ui/Feedback";
import {
	FloatingMenu,
	menuClass,
	MenuItem,
	MenuSeparator,
} from "./ui/Floating";

interface Props {
	sessionId: string;
	sessionRunning?: boolean;
	onOpenTask?: (task: TaskEntry) => void;
}

type MenuState =
	| { x: number; y: number; kind: "schedule"; schedule: ScheduleEntry }
	| { x: number; y: number; kind: "task"; task: TaskEntry };

export function TasksPanel({ sessionId, sessionRunning, onOpenTask }: Props) {
	const toast = useToast();
	const queryClient = useQueryClient();
	const tasksQuery = useQuery({
		queryKey: queryKeys.tasks.list(sessionId),
		enabled: !!sessionId,
		queryFn: ({ signal }) => listTasks(sessionId, signal),
		refetchInterval: (query) =>
			sessionRunning ||
			query.state.data?.some((task) => task.status === "running")
				? 3000
				: false,
	});
	const schedulesQuery = useQuery({
		queryKey: queryKeys.tasks.schedules(sessionId),
		enabled: !!sessionId,
		queryFn: ({ signal }) => listSchedules(sessionId, signal),
		refetchInterval: (query) =>
			sessionRunning
				? 3000
				: (query.state.data?.length ?? 0) > 0
					? 30000
					: false,
	});
	const tasks = tasksQuery.data ?? [];
	const schedules = schedulesQuery.data ?? [];
	const queryError = tasksQuery.error ?? schedulesQuery.error;
	const error = queryError
		? queryError instanceof Error
			? queryError.message
			: String(queryError)
		: null;
	const [menu, setMenu] = useState<MenuState | null>(null);
	const [deleteTarget, setDeleteTarget] = useState<ScheduleEntry | null>(null);
	const refresh = () =>
		queryClient.invalidateQueries({
			queryKey: queryKeys.tasks.session(sessionId),
		});
	const reportError = (title: string, error: unknown) =>
		toast({
			title,
			description: error instanceof Error ? error.message : String(error),
			tone: "error",
		});
	const { mutate: removeSchedule } = useMutation({
		mutationFn: (id: string) => deleteSchedule(sessionId, id),
		onSuccess: refresh,
		onError: (error) => reportError("Scheduled task is still there", error),
	});
	const { mutate: setScheduleStatus } = useMutation({
		mutationFn: ({ id, action }: { id: string; action: "pause" | "resume" }) =>
			setSchedulePaused(sessionId, id, action === "pause"),
		onSuccess: refresh,
		onError: (error, { action }) =>
			reportError(`Scheduled task was not ${action}d`, error),
	});
	const { mutate: stop } = useMutation({
		mutationFn: (id: string) => stopTask(sessionId, id),
		onSuccess: refresh,
		onError: (error) => reportError("Task is still running", error),
	});

	const running = tasks.filter((task) => task.status === "running");
	const finished = tasks.filter((task) => task.status !== "running");
	const taskRow = (task: TaskEntry) => {
		const active = task.status === "running";
		return (
			<div
				key={task.id}
				className={rowClass}
				onContextMenu={(event) => {
					event.preventDefault();
					setMenu({ x: event.clientX, y: event.clientY, kind: "task", task });
				}}
			>
				<button
					type="button"
					className="row-button flex min-w-0 flex-1 items-center gap-2 px-3 py-2.5 text-left"
					onClick={() => onOpenTask?.(task)}
					title={task.description}
				>
					<TaskStatusIcon status={task.status} />
					<span className="min-w-0 flex-1">
						<span className="flex min-w-0 items-center gap-2">
							<span className="truncate">{task.description}</span>
							<span className="shrink-0 text-[12px] text-fg-dim">
								{task.agent_type}
							</span>
							<ChevronRight size={14} className="shrink-0 text-fg-dim" />
						</span>
						{active && task.activity && (
							<span className="block truncate font-mono text-[12px] text-fg-dim">
								{task.activity}
							</span>
						)}
					</span>
					<span className="shrink-0 text-[12.5px] text-fg-dim tabular-nums">
						{!active && (
							<span className={task.status === "done" ? "sr-only" : "mr-2"}>
								{task.status}
							</span>
						)}
						{formatElapsed(task.elapsed_seconds)}
					</span>
				</button>
				{active && (
					<button
						type="button"
						className="toolbar-button relative z-10 mr-1.5 hover:text-danger!"
						title={
							task.agent_type === "command" ? "Stop command" : "Stop agent"
						}
						onClick={() => stop(task.id)}
					>
						<Square size={13} />
					</button>
				)}
			</div>
		);
	};

	return (
		<div className="relative flex h-full flex-col overflow-hidden bg-transparent">
			<div className="flex flex-1 flex-col gap-3 overflow-y-auto p-2.5">
				{error && (
					<div className="shrink-0 rounded-lg bg-danger/10 px-3 py-2 text-[12.5px] text-danger">
						{error}
					</div>
				)}
				{tasks.length === 0 && schedules.length === 0 && (
					<PanelEmptyState
						icon={Bot}
						title="No tasks"
						hint="Delegated agents, background commands, and scheduled tasks for this session appear here."
					/>
				)}
				<TaskGroup title="Running" count={running.length}>
					{running.map(taskRow)}
				</TaskGroup>
				<TaskGroup title="Scheduled" count={schedules.length}>
					{schedules.map((s) => {
						const paused = s.status === "paused";
						const action = paused ? "Resume" : "Pause";
						return (
							<div
								key={s.id}
								className={rowClass}
								onContextMenu={(event) => {
									event.preventDefault();
									setMenu({
										x: event.clientX,
										y: event.clientY,
										kind: "schedule",
										schedule: s,
									});
								}}
							>
								<div className="min-w-0 flex-1 px-3 py-2.5" title={s.prompt}>
									<div className="truncate">{s.prompt}</div>
									<div className="truncate text-[12px] text-fg-dim">
										{s.schedule}
										{paused ? " · paused" : s.next_in && ` · ${s.next_in}`}
										{s.script && " · pre-check"}
										{s.failures ? ` · failing x${s.failures}` : ""}
									</div>
								</div>
								<button
									type="button"
									className="group/action toolbar-button mr-1.5"
									title={`${action} scheduled task`}
									onClick={() =>
										setScheduleStatus({
											id: s.id,
											action: paused ? "resume" : "pause",
										})
									}
								>
									<span className="group-hover:hidden group-focus/action:hidden pointer-coarse:hidden">
										{paused ? <PauseCircle size={15} /> : <Clock size={15} />}
									</span>
									<span className="hidden group-hover:block group-focus/action:block pointer-coarse:block">
										{paused ? <Play size={14} /> : <Pause size={14} />}
									</span>
								</button>
							</div>
						);
					})}
				</TaskGroup>
				<TaskGroup title="Finished" count={finished.length}>
					{finished.map(taskRow)}
				</TaskGroup>
			</div>
			{menu && (
				<AgentContextMenu
					menu={menu}
					onClose={() => setMenu(null)}
					onOpenTask={onOpenTask}
					onRemoveSchedule={setDeleteTarget}
					onSetScheduleStatus={(id, action) =>
						setScheduleStatus({ id, action })
					}
					onStopTask={stop}
				/>
			)}
			<Dialog
				open={deleteTarget !== null}
				title="Delete scheduled task?"
				description={
					deleteTarget
						? `“${deleteTarget.prompt}” will no longer run.`
						: undefined
				}
				onClose={() => setDeleteTarget(null)}
			>
				<button
					type="button"
					className={dialogButtonClass}
					onClick={() => setDeleteTarget(null)}
				>
					Cancel
				</button>
				<button
					type="button"
					className={`${dialogButtonClass} border-danger/40 text-danger hover:bg-danger/10`}
					onClick={() => {
						const target = deleteTarget;
						setDeleteTarget(null);
						if (target) removeSchedule(target.id);
					}}
				>
					Delete
				</button>
			</Dialog>
		</div>
	);
}

function AgentContextMenu({
	menu,
	onClose,
	onOpenTask,
	onRemoveSchedule,
	onSetScheduleStatus,
	onStopTask,
}: {
	menu: MenuState;
	onClose: () => void;
	onOpenTask?: (task: TaskEntry) => void;
	onRemoveSchedule: (schedule: ScheduleEntry) => void;
	onSetScheduleStatus: (id: string, action: "pause" | "resume") => void;
	onStopTask: (id: string) => void;
}) {
	return (
		<FloatingMenu
			open
			onOpenChange={(open) => !open && onClose()}
			reference={{ x: menu.x, y: menu.y }}
			label="Agent actions"
			className={menuClass}
		>
			{menu.kind === "task" ? (
				<>
					<MenuItem
						icon={<Eye size={15} />}
						label="Open"
						onClick={() => {
							onClose();
							onOpenTask?.(menu.task);
						}}
					/>
					{menu.task.status === "running" && (
						<>
							<MenuSeparator />
							<MenuItem
								icon={<Square size={13} />}
								label="Stop"
								danger
								onClick={() => {
									onClose();
									onStopTask(menu.task.id);
								}}
							/>
						</>
					)}
				</>
			) : (
				<>
					{menu.schedule.status === "paused" ? (
						<MenuItem
							icon={<Play size={15} />}
							label="Resume"
							onClick={() => {
								onClose();
								onSetScheduleStatus(menu.schedule.id, "resume");
							}}
						/>
					) : (
						<MenuItem
							icon={<Pause size={15} />}
							label="Pause"
							onClick={() => {
								onClose();
								onSetScheduleStatus(menu.schedule.id, "pause");
							}}
						/>
					)}
					<MenuSeparator />
					<MenuItem
						icon={<Trash2 size={15} />}
						label="Delete"
						danger
						onClick={() => {
							onClose();
							onRemoveSchedule(menu.schedule);
						}}
					/>
				</>
			)}
		</FloatingMenu>
	);
}

const rowClass =
	"group relative flex min-h-11 shrink-0 items-center rounded-lg bg-bg-surface text-[13px] text-fg transition-colors hover:bg-bg-hover";

function TaskGroup({
	title,
	count,
	children,
}: {
	title: string;
	count: number;
	children: ReactNode;
}) {
	const [open, setOpen] = useState(true);
	if (count === 0) return null;
	const Icon = open ? ChevronDown : ChevronRight;
	return (
		<section aria-label={title} className="flex shrink-0 flex-col gap-1.5">
			<button
				type="button"
				aria-expanded={open}
				className="flex h-6 items-center gap-1.5 self-start rounded-md px-1 text-[12.5px] text-fg-dim hover:text-fg"
				onClick={() => setOpen(!open)}
			>
				{title} <span className="tabular-nums">{count}</span>
				<Icon size={14} />
			</button>
			{open && children}
		</section>
	);
}

function TaskStatusIcon({ status }: { status: TaskEntry["status"] }) {
	switch (status) {
		case "running":
			return (
				<Loader2 size={14} className="shrink-0 animate-spin text-fg-muted" />
			);
		case "failed":
			return <AlertCircle size={14} className="shrink-0 text-danger" />;
		case "stopped":
			return <CircleSlash size={14} className="shrink-0 text-warning" />;
		default:
			return null;
	}
}
