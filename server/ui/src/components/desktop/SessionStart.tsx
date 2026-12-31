import {
	ArrowLeft,
	FolderOpen,
	GitBranch,
	GitFork,
	History,
	StickyNote,
} from "lucide-react";
import { useFleet, useHere } from "../../hooks/useFleet";
import type { NewWorktree } from "../../api/worktrees";
import type { DesktopSession } from "./session";

const row =
	"flex h-9 w-full min-w-0 items-center gap-3 [&>svg]:shrink-0 rounded-lg px-3 text-left text-sm text-fg-dim hover:bg-bg-surface hover:text-fg";

export function SessionStart({
	session,
	worktree,
	onEnable,
	disabled,
}: {
	session: DesktopSession;
	worktree?: NewWorktree;
	onEnable: () => void;
	disabled: boolean;
}) {
	const { sessions } = useFleet();
	const here = useHere();
	const { git, onInstructions } = session;
	const otherWorking =
		git &&
		sessions.some((item) => here(item) && item.sessionState === "working");
	const changed = git?.files.length ?? 0;
	return (
		<div className="session-starters" role="group" aria-label="Start a session">
			{session.worktree && !worktree ? (
				<button
					type="button"
					className={row}
					onClick={() => session.onReturn()}
					disabled={disabled}
					title={`Return to ${session.worktree.origin}`}
				>
					<ArrowLeft size={16} /> Original workspace
				</button>
			) : (
				git?.head && (
					<button
						type="button"
						className={row}
						onClick={onEnable}
						disabled={disabled}
						title={
							worktree
								? "Edit the name or starting branch"
								: "Create a separate checkout when you send"
						}
					>
						<GitFork size={16} className={worktree ? "text-info" : undefined} />
						<span className="truncate">
							{worktree ? "wingman/" + worktree.name : "Turn on worktree"}
						</span>
						{(worktree || otherWorking) && (
							<span className="ml-auto max-w-[56%] truncate text-xs">
								{worktree
									? "From " + (worktree.base || "HEAD")
									: "Another session is running here"}
							</span>
						)}
					</button>
				)
			)}
			{onInstructions ? (
				<button
					type="button"
					className={row}
					onClick={onInstructions}
					aria-haspopup="dialog"
				>
					<StickyNote size={16} /> Project instructions
				</button>
			) : (
				<button
					type="button"
					className={row}
					onClick={session.onOpenFolder}
					aria-haspopup="dialog"
				>
					<FolderOpen size={16} /> Choose a project folder
				</button>
			)}
			{!git?.head && (
				<button
					type="button"
					className={row}
					onClick={session.onSearch}
					aria-haspopup="dialog"
				>
					<History size={16} /> Resume a session
				</button>
			)}
			{!worktree && changed > 0 && (
				<button
					type="button"
					className={row}
					onClick={session.onChanges}
					title={git?.branch ? "Review changes on " + git.branch : undefined}
				>
					<GitBranch size={16} />{" "}
					<span className="truncate">Continue uncommitted work</span>
					<span className="ml-auto shrink-0 text-xs">
						{changed} {changed === 1 ? "file" : "files"}
					</span>
				</button>
			)}
		</div>
	);
}
