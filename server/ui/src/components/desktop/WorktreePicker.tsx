import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
	ArrowLeft,
	Check,
	ChevronDown,
	ChevronRight,
	GitBranch,
	GitFork,
	List,
} from "lucide-react";
import { SquareDiff } from "../ui/icons";
import { useState } from "react";
import { runGitCommand } from "../../api/git";
import { queryKeys } from "../../api/query";
import type { NewWorktree } from "../../api/worktrees";
import { useFleet, useHere } from "../../hooks/useFleet";
import { useLocalBranches } from "../../hooks/useLocalBranches";
import { validWorktreeName } from "../../state/worktreeReview";
import { errorText } from "../../utils/errorText";
import {
	FloatingMenu,
	menuClass,
	MenuItem,
	MenuSeparator,
} from "../ui/Floating";
import { optionRow } from "../ui/MenuOptions";
import { CopyAction } from "./CheckoutActions";
import type { DesktopSession } from "./session";

type Props = {
	session: DesktopSession;
	starting: boolean;
	target?: NewWorktree;
	disabled: boolean;
	onChange: (target?: NewWorktree) => void;
};

export function WorktreePicker({
	session,
	starting,
	disabled,
	target,
	onChange,
}: Props) {
	const [open, setOpen] = useState(false);
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const [branches, showBranches] = useState(false);
	const [keyboard, setKeyboard] = useState(false);
	const changeOpen = (next: boolean) => {
		if (!next) showBranches(false);
		setOpen(next);
	};
	const { git, worktree, hasConversation } = session;
	const setup = !hasConversation && (starting || !!target);
	const copyBranch = hasConversation && !target && git?.branch;
	const current = git?.branch || git?.head.slice(0, 8) || "HEAD";
	const label = target ? "Worktree" : worktree?.name || current;
	const Icon = target || worktree ? GitFork : GitBranch;
	const branch = target ? target.base || "HEAD" : current;
	const title = target
		? `New worktree · wingman/${target.name} from ${branch}`
		: worktree
			? `Worktree · ${worktree.name} · ${branch}`
			: `Branch · ${branch}`;
	const close = () => changeOpen(false);
	return (
		<>
			<button
				type="button"
				ref={setButton}
				aria-haspopup="menu"
				aria-expanded={open}
				disabled={disabled || (!setup && !hasConversation && !worktree)}
				aria-label={title}
				title={title}
				className={`composer-branch picker-control flex min-w-0 max-w-[25%] items-center gap-1.5 rounded-md px-2 hover:bg-bg-hover hover:text-fg aria-expanded:bg-bg-hover ${target ? "bg-info/10 text-info" : "text-fg-muted"}`}
				onClick={(event) => {
					setKeyboard(event.detail === 0);
					changeOpen(!open);
				}}
			>
				<Icon size={15} className="shrink-0" />
				<span className="truncate">{label}</span>
				<ChevronDown size={12} className="shrink-0" />
			</button>
			<FloatingMenu
				open={open}
				focusOnOpen={keyboard}
				reference={button}
				onOpenChange={changeOpen}
				label="Branch and worktree"
				placement="bottom-start"
				className={`${menuClass} w-[300px]`}
			>
				{setup && branches ? (
					<BranchChoices
						{...{ session, target, onChange }}
						back={() => showBranches(false)}
						close={close}
					/>
				) : (
					<>
						{worktree && (
							<div className="flex items-center gap-2 px-2.5 py-1.5 text-[12px] text-fg-muted">
								<GitFork size={15} />
								<span className="truncate">Worktree · {worktree.name}</span>
							</div>
						)}
						{setup && (
							<>
								<button
									type="button"
									role="menuitem"
									className={optionRow}
									onClick={() => showBranches(true)}
								>
									<GitBranch size={15} />
									<span className="shrink-0">
										{target ? "Start from" : "Branch"}
									</span>
									<span className="ml-auto truncate text-fg-muted">
										{branch}
									</span>
									<ChevronRight size={14} className="shrink-0 text-fg-dim" />
								</button>
								<button
									role="menuitemcheckbox"
									type="button"
									aria-checked={!!target}
									className={optionRow}
									onClick={() => {
										onChange(
											target
												? undefined
												: {
														base: git?.branch ?? "",
														name: "task-" + crypto.randomUUID().slice(0, 8),
													},
										);
									}}
								>
									<GitFork size={15} />
									<span>{worktree ? "New worktree" : "Worktree"}</span>
									<span
										aria-hidden
										className={`ml-auto flex h-[17px] w-8 items-center rounded-full p-0.5 ${target ? "justify-end bg-info" : "bg-fg-dim/70"}`}
									>
										<span className="size-[13px] rounded-full bg-white shadow-sm" />
									</span>
								</button>
								{target && (
									<div className="px-2.5 pt-1 pb-1.5 text-[12px] text-fg-muted">
										<label>
											Worktree name
											<input
												spellCheck={false}
												autoComplete="off"
												maxLength={63}
												className="my-1.5 h-8 w-full rounded-md border border-border bg-bg px-2 text-[13px] text-fg focus:border-focus"
												aria-invalid={!validWorktreeName(target.name)}
												value={target.name}
												onChange={(event) =>
													onChange({ ...target, name: event.target.value })
												}
												onKeyDown={(event) => {
													if (
														event.key === "Enter" &&
														!event.nativeEvent.isComposing
													) {
														event.preventDefault();
														event.stopPropagation();
														if (validWorktreeName(target.name)) close();
													}
													if (["Home", "End"].includes(event.key))
														event.stopPropagation();
												}}
											/>
										</label>
										{validWorktreeName(target.name) ? (
											<p>
												Created when you send or start voice. Uncommitted edits
												stay here.
											</p>
										) : (
											<p role="alert" className="text-warning">
												Start with a letter or number. Use letters, numbers,
												hyphens or underscores.
											</p>
										)}
									</div>
								)}
							</>
						)}
						{copyBranch && (
							<CopyAction
								label="Copy branch name"
								value={copyBranch}
								close={close}
							/>
						)}
						{(copyBranch || (setup && worktree)) && <MenuSeparator />}
						{worktree && (
							<>
								<MenuItem
									icon={<ArrowLeft size={15} />}
									label="Original workspace"
									onClick={() => {
										close();
										session.onReturn();
									}}
								/>
								<MenuItem
									icon={<SquareDiff size={15} />}
									label="Review in original workspace"
									onClick={() => {
										close();
										session.onReturn(true);
									}}
								/>
							</>
						)}
						{hasConversation && (
							<>
								<MenuItem
									icon={<SquareDiff size={15} />}
									label="View changes"
									hint={git?.files.length || undefined}
									onClick={() => {
										close();
										session.onChanges();
									}}
								/>
								<MenuItem
									icon={<List size={15} />}
									label="Worktrees"
									onClick={() => {
										close();
										session.onWorktrees();
									}}
								/>
							</>
						)}
					</>
				)}
			</FloatingMenu>
		</>
	);
}

function BranchChoices({
	session,
	target,
	onChange,
	back,
	close,
}: Pick<Props, "target" | "session" | "onChange"> & {
	back: () => void;
	close: () => void;
}) {
	const [filter, setFilter] = useState("");
	const { names, error, loading } = useLocalBranches();
	const { sessions } = useFleet();
	const here = useHere();
	const queryClient = useQueryClient();
	const checkout = useMutation({
		mutationFn: (name: string) =>
			runGitCommand({ type: "checkout_branch", name }),
		onSuccess: () => {
			void queryClient.invalidateQueries({ queryKey: queryKeys.git.all });
			void queryClient.invalidateQueries({ queryKey: queryKeys.files.all });
			close();
		},
	});
	const current = session.git?.branch;
	const active = target ? target.base : current;
	const matches = names.filter((name) =>
		name.toLowerCase().includes(filter.toLowerCase().trim()),
	);
	const warning = target
		? ""
		: session.git?.files.length
			? "Commit your changes before switching this folder, or turn on Worktree."
			: sessions.some((item) => here(item) && item.sessionState === "working")
				? "Another session is working in this folder. Use a worktree to keep it on its branch."
				: "";
	return (
		<div className="flex max-h-[320px] flex-col text-[13px]">
			<div className="flex items-center gap-1 border-b border-border pb-1">
				<button
					type="button"
					role="menuitem"
					aria-label="Back to branch and worktree"
					className="toolbar-button"
					onClick={back}
				>
					<ArrowLeft size={15} />
				</button>
				<input
					className="h-8 min-w-0 flex-1 bg-transparent px-1 outline-none!"
					placeholder="Search branches"
					aria-label="Search branches"
					spellCheck={false}
					value={filter}
					onChange={(e) => setFilter(e.target.value)}
					onKeyDown={(e) => {
						if (e.key === "Home" || e.key === "End") e.stopPropagation();
					}}
				/>
			</div>
			<div className="px-2.5 pt-2 pb-1 text-[12px] text-fg-dim">
				{target ? "Start from" : "Switch folder to"}
			</div>
			{warning && (
				<p className="px-2.5 py-1 text-[12px] text-fg-muted">{warning}</p>
			)}
			{(error || checkout.error) && (
				<p className="px-2.5 py-1 text-danger" role="alert">
					{errorText(checkout.error || error)}
				</p>
			)}
			<div className="overflow-y-auto">
				{!current && target && !filter && (
					<button
						type="button"
						role="menuitemradio"
						className={optionRow}
						aria-checked={!active}
						onClick={() => {
							onChange({ ...target, base: "" });
							close();
						}}
					>
						HEAD · {session.git?.head.slice(0, 8)}
						{!active && <Check size={15} />}
					</button>
				)}
				{matches.map((name) => (
					<button
						key={name}
						type="button"
						role="menuitemradio"
						aria-checked={name === active}
						title={name}
						className={optionRow}
						disabled={checkout.isPending || (!!warning && name !== current)}
						onClick={() => {
							if (target) {
								onChange({ ...target, base: name });
								close();
							} else if (current === name) close();
							else checkout.mutate(name);
						}}
					>
						<span className="min-w-0 flex-1 truncate">{name}</span>
						{name === active && <Check size={15} className="text-info" />}
					</button>
				))}
				{!matches.length && (
					<p className="p-2.5 text-fg-muted">
						{loading ? "Loading branches…" : "No matching local branches"}
					</p>
				)}
			</div>
		</div>
	);
}
