import {
	ArrowLeft,
	Loader2,
	Menu,
	PanelRightOpen,
	Settings,
	SquarePen,
	X,
} from "lucide-react";
import { type ReactNode, useState } from "react";
import type { SessionTarget } from "../mainLayout";
import { useWorkspace } from "../state/workspaceContext.ts";
import { useAgents } from "../hooks/useAgents.ts";
import { formatAgentName } from "../utils/agents";
import { SessionsPanel } from "./SessionsPanel";
import { Dialog } from "./ui/Feedback";

interface Props {
	title?: string;
	connected: boolean;
	activity: "idle" | "working" | "waiting";
	currentSessionId: string;
	opening?: string;
	/** Sessions that wait for the user, counted on the menu button. */
	needsInput: number;
	onSearch: () => void;
	onSettings: () => void;
	onSelectBackend: (id: string) => void;
	onSelectSession: (id: string) => void;
	onResumeDraft: (target: SessionTarget) => void;
	onDeleteSession: (id: string, title: string) => void;
	onForkSession: (id: string) => void;
	onOpenProject: (uri: string, name: string) => void;
	onNewSession?: () => void;
	onBackToSession: () => void;
	onOpenWorkspace: () => void;
	workspaceToolbar: ReactNode;
}

// Navigation only: the existing workspace keeps rendering chat and files.
// Native agent selection avoids a popup nested behind a modal or its backdrop.
export function MobileNavigation(props: Props) {
	const { backend } = useWorkspace();
	const backends = useAgents();
	const [open, setOpen] = useState(false);
	const close = () => setOpen(false);
	return (
		<>
			<header
				data-mobile-navigation
				className="shrink-0 border-b border-border-subtle bg-bg"
			>
				{props.workspaceToolbar ? (
					<div className="flex h-14 min-w-0 items-center gap-2 px-3">
						<button
							type="button"
							className="flex min-h-11 shrink-0 items-center gap-1 text-[13px] text-fg-muted"
							onClick={props.onBackToSession}
							aria-label="Back to session"
						>
							<ArrowLeft size={18} /> Session
						</button>
						{props.workspaceToolbar}
					</div>
				) : (
					<>
						<div className="flex h-14 items-center gap-2 px-2">
							<button
								type="button"
								className="relative flex size-11 shrink-0 items-center justify-center rounded-lg text-fg-muted active:bg-bg-hover"
								aria-label={
									props.needsInput
										? `Show sessions, ${props.needsInput} ${props.needsInput === 1 ? "needs" : "need"} you`
										: "Show sessions"
								}
								onClick={() => setOpen(true)}
								aria-busy={!!props.opening}
							>
								{props.opening ? (
									<Loader2 size={21} className="animate-spin" />
								) : (
									<Menu size={21} />
								)}
								{props.needsInput > 0 && (
									<span
										aria-hidden="true"
										className="absolute top-1.5 right-1 min-w-[16px] rounded-full bg-warning px-1 text-center text-[10px] leading-4 font-semibold text-bg tabular-nums"
									>
										{props.needsInput}
									</span>
								)}
							</button>
							{backends.length > 1 ? (
								<select
									aria-label="Agent"
									value={backend}
									onChange={(event) =>
										props.onSelectBackend(event.target.value)
									}
									className="h-11 min-w-0 flex-1 rounded-lg bg-bg-surface px-3 text-base font-medium text-fg"
								>
									{backends.map((agent) => (
										<option key={agent.id} value={agent.id}>
											{formatAgentName(agent.id, agent.name)}
										</option>
									))}
								</select>
							) : (
								<span className="min-w-0 flex-1 truncate px-3 text-base font-medium text-fg">
									{formatAgentName(backend, backends[0]?.name)}
								</span>
							)}
							{props.onNewSession && (
								<button
									type="button"
									className="flex size-11 shrink-0 items-center justify-center rounded-lg text-fg-muted active:bg-bg-hover"
									aria-label="New session"
									onClick={props.onNewSession}
								>
									<SquarePen size={21} />
								</button>
							)}
							<button
								type="button"
								className="flex size-11 shrink-0 items-center justify-center rounded-lg text-fg-muted active:bg-bg-hover"
								aria-label="Open workspace"
								onClick={props.onOpenWorkspace}
							>
								<PanelRightOpen size={22} />
							</button>
						</div>
						<div className="flex min-w-0 items-center gap-2 px-3 pb-2 text-xs text-fg-dim">
							{props.title && (
								<span data-session-title className="min-w-0 flex-1 truncate">
									{props.title}
								</span>
							)}
							<span
								role="status"
								className={`ml-auto shrink-0 ${props.connected && props.activity !== "waiting" ? "text-fg-muted" : "text-warning"}`}
							>
								{!props.connected
									? "Reconnecting…"
									: props.activity === "waiting"
										? "Needs you"
										: props.activity === "working"
											? "Working…"
											: "Ready"}
							</span>
						</div>
					</>
				)}
			</header>
			<Dialog open={open} title="Sessions" onClose={close} initialFocus="first">
				<div
					data-mobile-sessions
					className="h-[60dvh] min-h-0 w-full overflow-hidden"
				>
					<SessionsPanel
						onSearch={() => {
							close();
							props.onSearch();
						}}
						touch
						opening={props.opening}
						currentSessionId={props.currentSessionId}
						onResumeDraft={(target) => {
							close();
							props.onResumeDraft(target);
						}}
						onSessionSelect={(id) => {
							close();
							props.onSelectSession(id);
						}}
						onSessionDelete={(id, title) => {
							close();
							props.onDeleteSession(id, title);
						}}
						onSessionFork={(id) => {
							close();
							props.onForkSession(id);
						}}
						onOpenProject={(uri, name) => {
							close();
							props.onOpenProject(uri, name);
						}}
					/>
				</div>

				<button
					type="button"
					aria-haspopup="dialog"
					className="mr-auto flex min-h-11 items-center gap-2 rounded-lg px-2 text-sm text-fg"
					onClick={() => {
						close();
						props.onSettings();
					}}
				>
					<Settings size={18} /> Settings
				</button>
				<button
					type="button"
					className="flex min-h-11 items-center gap-2 rounded-lg bg-bg-hover px-4 text-sm text-fg"
					onClick={close}
				>
					<X size={18} /> Close sessions
				</button>
			</Dialog>
		</>
	);
}
