import { useQuery } from "@tanstack/react-query";
import {
	Bot,
	ChartNoAxesColumn,
	ChevronRight,
	CircleAlert,
	CircleCheck,
	CircleSlash,
	Clock3,
	Folder,
	GitBranch,
	Laptop,
	Loader2,
	Plug,
	StickyNote,
	Terminal,
	X,
} from "lucide-react";
import { useEffect, useRef } from "react";
import { listMCPServers } from "../../api/mcp";
import { queryKeys } from "../../api/query";
import { useWorkspaceInfo } from "../../hooks/useWorkspaceInfo";
import type { ScheduleEntry, TaskEntry } from "../../types/protocol";
import { formatElapsed } from "../../utils/tasks";
import { contextRemainingPercent, formatTokens } from "../../utils/usage";
import { MoreMenu, MenuItem } from "../ui/Floating";
import { CopyAction } from "./CheckoutActions";
import type { DesktopSession } from "./session";

const row =
	"flex w-full min-w-0 items-center gap-2.5 rounded-md px-2 py-2 text-left text-[13px] text-fg-muted hover:bg-bg-hover hover:text-fg";
const heading =
	"flex items-center justify-between px-2 pt-3 pb-1.5 text-[13px] font-medium";

export function SessionActivity({
	session,
	agent,
	model,
	schedules,
	overlay,
	onClose,
	onUsage,
	onTasks,
	onFiles,
	onDevices,
}: {
	session: DesktopSession;
	agent: string;
	model: string;
	schedules: ScheduleEntry[];
	overlay: boolean;
	onClose: () => void;
	onUsage: () => void;
	onTasks: () => void;
	onFiles: () => void;
	onDevices: () => void;
}) {
	const workspace = useWorkspaceInfo();
	const { git, usage, tasks, onInstructions } = session;
	const branch = git?.branch || git?.head?.slice(0, 8);
	const remaining = contextRemainingPercent(
		usage.lastInputTokens,
		usage.contextWindow,
	);
	const servers = useQuery({
		queryKey: queryKeys.mcp,
		queryFn: ({ signal }) => listMCPServers(signal),
	});
	const connected = servers.data?.filter(
		(server) => server.state === "connected",
	).length;
	const close = useRef<HTMLButtonElement>(null);
	useEffect(() => {
		if (overlay) close.current?.focus();
	}, [overlay]);
	const open = (action: () => void) => {
		if (overlay) onClose();
		action();
	};
	return (
		<>
			{overlay && (
				<div
					aria-hidden="true"
					className="absolute inset-0 z-30 bg-black/30"
					onClick={onClose}
				/>
			)}
			<aside
				id="session-activity"
				aria-label="Session activity"
				className={`h-full w-80 max-w-full shrink-0 divide-y divide-border overflow-y-auto border-l border-border bg-bg text-sm ${overlay ? "absolute inset-y-0 right-0 z-40 shadow-xl" : ""}`}
			>
				<section className="px-2 pb-3">
					<h2 className={heading}>
						Environment
						<button
							type="button"
							aria-label="Close activity"
							className="toolbar-button size-6!"
							ref={close}
							onClick={onClose}
						>
							<X size={15} />
						</button>
					</h2>
					<div className={row}>
						<Laptop size={15} className="shrink-0" />
						<span className="truncate">
							{workspace?.device?.name ?? "Local"}
						</span>
						{workspace?.relay && (
							<button
								type="button"
								className="ml-auto text-xs underline underline-offset-2"
								onClick={onDevices}
							>
								Devices
							</button>
						)}
					</div>
					<button
						type="button"
						className={row}
						title={workspace?.path}
						onClick={() => open(onFiles)}
					>
						<Folder size={15} />
						<span className="flex-1 truncate">
							{workspace?.sessionFolder ? "Session files" : workspace?.name}
						</span>
						<ChevronRight size={14} />
					</button>
					{branch && (
						<div className="flex items-center">
							<button
								type="button"
								className={row + " flex-1"}
								title={branch}
								onClick={() => open(session.onChanges)}
							>
								<GitBranch size={15} />
								<span className="flex-1 truncate">{branch}</span>
								<span className="text-xs text-fg-dim">
									{session.worktree
										? "Worktree"
										: git?.files.length
											? `${git.files.length} changed`
											: "Clean"}
								</span>
							</button>
							<MoreMenu label="Branch actions">
								{(close) => (
									<>
										{git?.branch && (
											<CopyAction
												label="Copy branch name"
												value={git.branch}
												close={close}
											/>
										)}
										<MenuItem
											icon={<Terminal size={15} />}
											label="Open in terminal pane"
											onClick={() => {
												close();
												open(session.onTerminal);
											}}
										/>
										{session.worktree && (
											<MenuItem
												icon={<GitBranch size={15} />}
												label="Review in original workspace"
												onClick={() => {
													close();
													open(() => session.onReturn(true));
												}}
											/>
										)}
									</>
								)}
							</MoreMenu>
						</div>
					)}
					{onInstructions && (
						<button type="button" className={row} onClick={onInstructions}>
							<StickyNote size={15} />
							Project instructions
						</button>
					)}
				</section>
				<section className="px-2 pb-3">
					<h2 className={heading}>Session usage</h2>
					<div
						className="mx-2 mt-1 mb-2 truncate text-[13px] text-fg-muted"
						title={model}
					>
						{agent}
						{model && " · " + model}
					</div>
					{remaining !== null && (
						<div className="mx-2 mb-3">
							<div className="mb-1.5 flex justify-between text-xs text-fg-dim">
								<span>Context</span>
								<span>
									{formatTokens(usage.lastInputTokens)} /{" "}
									{formatTokens(usage.contextWindow)}
								</span>
							</div>
							<div
								role="meter"
								aria-label="Context used"
								aria-valuenow={100 - remaining}
								aria-valuemin={0}
								aria-valuemax={100}
								className="h-1.5 rounded-full bg-bg-active"
							>
								<div
									className="h-full rounded-full bg-info"
									style={{ width: `${100 - remaining}%` }}
								/>
							</div>
						</div>
					)}
					{(usage.inputTokens > 0 || usage.outputTokens > 0) && (
						<dl className="mx-2 mb-2 grid grid-cols-[1fr_auto] gap-1 text-[13px] text-fg-dim tabular-nums [&>dd]:text-right [&>dd]:text-fg-muted">
							<dt>Input tokens</dt>
							<dd>{usage.inputTokens.toLocaleString()}</dd>
							<dt>Cached input</dt>
							<dd>{usage.cachedTokens.toLocaleString()}</dd>
							<dt>Output tokens</dt>
							<dd>{usage.outputTokens.toLocaleString()}</dd>
						</dl>
					)}
					<button type="button" className={row} onClick={onUsage}>
						<ChartNoAxesColumn size={15} />
						View usage
						<ChevronRight className="ml-auto" size={14} />
					</button>
				</section>
				<section className="px-2 pb-3">
					<h2 className={heading}>Activity</h2>
					{tasks.map((task) => (
						<TaskRow
							key={task.id}
							task={task}
							onOpen={() => open(() => session.onTask(task))}
						/>
					))}
					{schedules.map((item) => (
						<button
							type="button"
							key={item.id}
							className={row}
							title={item.prompt}
							onClick={() => open(onTasks)}
						>
							<Clock3 size={15} />
							<span className="flex-1 truncate">{item.prompt}</span>
							<span className="text-xs text-fg-dim">
								{item.next_in || item.status}
							</span>
						</button>
					))}
					<button type="button" className={row} onClick={() => open(onTasks)}>
						<Bot size={15} />
						Background tasks
						<ChevronRight className="ml-auto" size={14} />
					</button>
					<button
						type="button"
						className={row}
						onClick={session.onIntegrations}
					>
						<Plug size={15} />
						Integrations
						{!!servers.data?.length && (
							<span className="ml-auto text-xs text-fg-dim">
								{connected} connected
							</span>
						)}
						<ChevronRight
							className={servers.data?.length ? "" : "ml-auto"}
							size={14}
						/>
					</button>
				</section>
			</aside>
		</>
	);
}

function TaskRow({ task, onOpen }: { task: TaskEntry; onOpen: () => void }) {
	const Icon = {
		running: Loader2,
		done: CircleCheck,
		failed: CircleAlert,
		stopped: CircleSlash,
	}[task.status];
	return (
		<button
			type="button"
			className={row}
			title={task.description}
			onClick={onOpen}
		>
			<Icon
				size={15}
				className={
					task.status === "running"
						? "animate-spin"
						: task.status === "failed"
							? "text-danger"
							: "text-fg-dim"
				}
			/>
			<span className="min-w-0 flex-1">
				<span className="block truncate">{task.description}</span>
				<span className="block truncate text-xs text-fg-dim">
					{task.activity || task.status}
				</span>
			</span>
			<span className="text-xs text-fg-dim tabular-nums">
				{formatElapsed(task.elapsed_seconds)}
			</span>
		</button>
	);
}

export function TaskProgress({ session }: { session: DesktopSession }) {
	const { tasks } = session;
	const running = tasks.some((task) => task.status === "running");
	if (!running) return null;
	return (
		<details
			open
			className="mb-4 rounded-xl border border-border bg-bg-surface p-2"
		>
			<summary className="cursor-pointer px-2 py-1 text-[13px]">
				Background tasks ·{" "}
				{tasks.filter((task) => task.status === "done").length} of{" "}
				{tasks.length} complete
			</summary>
			<div className="max-h-48 overflow-y-auto">
				{tasks.map((task) => (
					<TaskRow
						key={task.id}
						task={task}
						onOpen={() => session.onTask(task)}
					/>
				))}
			</div>
		</details>
	);
}
