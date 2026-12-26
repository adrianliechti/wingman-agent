import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	ArrowLeft,
	Bot,
	Check,
	ChevronRight,
	GitBranch,
	GitFork,
	Loader2,
	Plus,
	RefreshCw,
	Trash2,
	X,
} from "lucide-react";
import { useState } from "react";
import { queryKeys } from "../api/query";
import {
	applyWorktree,
	discardWorktree,
	listWorktrees,
	openWorktree,
	previewWorktree,
	removeWorktree,
	type Worktree,
	type WorktreeList,
	type WorktreePreview,
} from "../api/worktrees";
import {
	blockedReason,
	selectableFiles,
	validWorktreeName,
	worktreeState,
} from "../state/worktreeReview";
import type { GitStatus } from "../types/protocol";
import { statusColor } from "../utils/diffStatus";
import { errorText } from "../utils/errorText";
import { ReviewDiff } from "./chat/ReviewDiff";
import {
	Dialog,
	dialogButtonClass,
	dialogPrimaryButtonClass,
} from "./ui/Feedback";

const iconButton =
	"flex size-8 shrink-0 items-center justify-center rounded-md text-fg-muted hover:bg-bg-hover hover:text-fg disabled:opacity-40";
const dangerButton = `${dialogButtonClass} border-danger/40 text-danger! hover:bg-danger/10`;
const listKey = ["server", "worktrees"] as const;

type Props = {
	initialName: string;
	git?: GitStatus | null;
	dirtyPaths: ReadonlySet<string>;
	onClose: () => void;
	onOpenProject: (path: string, name: string) => void;
};

function fileCount(n: number) {
	return `${n} ${n === 1 ? "file" : "files"}`;
}

export function WorktreesDialog({
	initialName,
	git,
	dirtyPaths,
	onClose,
	onOpenProject,
}: Props) {
	const client = useQueryClient();
	const [selection, setSelection] = useState(initialName);
	const [confirm, setConfirm] = useState<Worktree | null>(null);
	const [busy, setBusy] = useState(false);
	const [failure, setFailure] = useState("");
	const [notice, setNotice] = useState("");
	const list = useQuery({
		queryKey: listKey,
		queryFn: ({ signal }) => listWorktrees(signal),
		retry: false,
		gcTime: 0,
		refetchOnWindowFocus: false,
		refetchInterval: (query) =>
			!selection &&
			!busy &&
			query.state.data?.items.some((item) => item.agent && item.inUse)
				? 5000
				: false,
	});
	const target = list.data?.items.find((item) => item.name === selection);
	const preview = useQuery({
		queryKey: ["worktree-preview", selection, target?.agent],
		queryFn: ({ signal }) => previewWorktree(target!, signal),
		enabled: !!target && !target.current && !(target.agent && target.inUse),
		gcTime: 0,
		retry: false,
		refetchOnWindowFocus: false,
	});
	const branch = git?.branch || git?.head?.slice(0, 8) || "this workspace";
	const error =
		failure ||
		(list.error && errorText(list.error)) ||
		(target && preview.error && errorText(preview.error));
	const loading = list.isFetching || preview.isFetching;
	const select = (name: string) => {
		setFailure("");
		setNotice("");
		setConfirm(null);
		setSelection(name);
	};
	const close = () => {
		if (busy) return;
		if (confirm) setConfirm(null);
		else if (selection) select("");
		else onClose();
	};
	const refresh = () => {
		setFailure("");
		setNotice("");
		setConfirm(null);
		void list.refetch();
		if (target) void preview.refetch();
	};
	const perform = async (action: () => Promise<void>) => {
		setBusy(true);
		setFailure("");
		setNotice("");
		try {
			await action();
		} catch (e) {
			setFailure(errorText(e));
		} finally {
			setBusy(false);
			setConfirm(null);
		}
	};
	const changed = async (message: string) => {
		select("");
		setNotice(message);
		await list.refetch();
		void client.invalidateQueries({ queryKey: queryKeys.git.all });
		void client.invalidateQueries({ queryKey: queryKeys.tasks.all });
	};
	const open = (name: string) =>
		void perform(async () => {
			const result = await openWorktree(name);
			onOpenProject(result.path, name);
		});
	const apply = (paths: string[]) =>
		void perform(async () => {
			if (!target || !preview.data) return;
			const result = await applyWorktree(target, preview.data.revision, paths);
			const message = `Applied ${fileCount(result.applied.length)} to ${branch}. Rerun your checks on the combined changes.`;
			await changed(message);
			if (result.warning) setFailure(result.warning);
			else if (result.conflicts?.length)
				setFailure(
					result.conflicts
						.map((file) => `${file.path} — ${file.reason}`)
						.join("\n"),
				);
		});
	const remove = () =>
		void perform(async () => {
			if (!confirm) return;
			if (confirm.agent) {
				if (!preview.data || target?.name !== confirm.name) return;
				await discardWorktree(confirm.name, preview.data.head);
				await changed(`Discarded the remaining changes from ${confirm.name}.`);
			} else {
				await removeWorktree(confirm.name);
				await changed(`Removed worktree ${confirm.name}.`);
			}
		});

	return (
		<Dialog
			panelClassName={`flex max-h-[calc(100dvh-2rem)] flex-col overflow-hidden bg-bg ${selection ? "h-[min(680px,90dvh)] max-w-5xl" : "h-[min(620px,90dvh)] max-w-[820px] md:h-[440px]"}`}
			open
			title="Worktrees"
			onClose={close}
			initialFocus="first"
		>
			<div className="flex min-h-0 flex-1 flex-col text-[12px] text-fg">
				<header className="flex h-14 shrink-0 items-center gap-2 border-b border-border-subtle px-3 sm:px-5">
					{selection ? (
						<button
							type="button"
							className={iconButton}
							aria-label="Back to worktrees"
							onClick={() => select("")}
							disabled={busy}
						>
							<ArrowLeft size={16} />
						</button>
					) : (
						<GitFork size={17} className="shrink-0 text-fg-muted" />
					)}
					<h2
						className="min-w-0 max-w-[43%] truncate text-[13px] font-semibold sm:text-[14px]"
						title={selection || undefined}
					>
						{target?.agent && <span className="hidden sm:inline">Agent </span>}
						{selection || "Worktrees"}
					</h2>
					<div className="flex min-w-0 flex-1 items-center gap-1.5 truncate text-fg-muted">
						{selection ? (
							<ChevronRight size={14} className="shrink-0" />
						) : (
							<span className="px-1 text-fg-dim">/</span>
						)}
						<GitBranch size={13} className="hidden shrink-0 sm:block" />
						<span className="truncate" title={branch}>
							{branch}
						</span>
						{target && preview.data && (
							<span
								className="ml-auto hidden font-mono text-[11px] text-fg-dim md:block"
								title={`Base ${preview.data.base} · Snapshot ${preview.data.head}`}
							>
								{preview.data.base.slice(0, 8)} →{" "}
								{preview.data.head.slice(0, 8)}
							</span>
						)}
					</div>
					{busy && <Loader2 size={14} className="animate-spin" />}
					<button
						className={iconButton}
						title="Refresh"
						aria-label="Refresh worktrees"
						onClick={refresh}
						disabled={busy || loading}
					>
						<RefreshCw size={14} className={loading ? "animate-spin" : ""} />
					</button>
					<button
						className={iconButton}
						aria-label="Close worktrees"
						onClick={onClose}
						disabled={busy}
					>
						<X size={17} />
					</button>
				</header>
				{error && (
					<div
						role="alert"
						className="max-h-24 shrink-0 overflow-auto bg-danger/10 px-5 py-3 whitespace-pre-wrap break-words text-danger"
					>
						{error}
					</div>
				)}
				{notice && (
					<div
						role="status"
						className="flex shrink-0 items-center gap-2 bg-success/10 px-5 py-3 text-success"
					>
						<Check size={14} />
						{notice}
					</div>
				)}
				{!selection && list.data ? (
					<WorktreeBrowser
						data={list.data}
						git={git}
						branch={branch}
						disabled={busy || !!confirm}
						onOpen={open}
						onReview={select}
						onRemove={setConfirm}
						onReturn={(path) => onOpenProject(path, "original workspace")}
					/>
				) : target && preview.data ? (
					<WorktreeChanges
						key={preview.data.revision}
						preview={preview.data}
						item={target}
						dirtyPaths={dirtyPaths}
						disabled={busy || loading || !!confirm || !!error}
						onApply={apply}
						onDiscard={() => setConfirm(target)}
					/>
				) : (
					<div className="grid min-h-0 flex-1 place-items-center px-6 text-center text-fg-muted">
						{loading
							? "Loading worktrees…"
							: selection && !target
								? "This worktree no longer has changes to review."
								: error
									? "Refresh to try again."
									: "Wait for the agent to finish, then refresh."}
					</div>
				)}
				{confirm && (
					<div
						role="alertdialog"
						aria-label={confirm.agent ? "Discard changes" : "Remove worktree"}
						className="flex shrink-0 flex-wrap items-center gap-3 border-t border-border bg-bg-surface px-4 py-3"
					>
						<div className="min-w-0 flex-[1_1_220px]">
							<div className="font-semibold break-words">
								{confirm.agent
									? `Discard all remaining changes from ${confirm.name}?`
									: `Remove worktree ${confirm.name}?`}
							</div>
							<div className="mt-1 text-fg-muted">
								{confirm.agent
									? "This cannot be undone. Applied files stay in your workspace."
									: "Unsaved work blocks removal. A branch with unmerged commits is kept."}
							</div>
						</div>
						<button
							className={dialogButtonClass}
							disabled={busy}
							onClick={() => setConfirm(null)}
						>
							Cancel
						</button>
						<button className={dangerButton} disabled={busy} onClick={remove}>
							{confirm.agent ? "Discard changes" : "Remove worktree"}
						</button>
					</div>
				)}
			</div>
		</Dialog>
	);
}

type BrowserProps = {
	data: WorktreeList;
	git?: GitStatus | null;
	branch: string;
	disabled: boolean;
	onOpen: (name: string) => void;
	onReview: (name: string) => void;
	onRemove: (item: Worktree) => void;
	onReturn: (path: string) => void;
};

function WorktreeBrowser({
	data,
	git,
	branch,
	disabled,
	onOpen,
	onReview,
	onRemove,
	onReturn,
}: BrowserProps) {
	const [name, setName] = useState("");
	const valid = validWorktreeName(name);
	const exists = data.items.some((item) => item.name === name);
	const canCreate = valid && !exists && !!git?.head && !disabled;
	return (
		<div className="flex min-h-0 flex-1 flex-col overflow-y-auto md:flex-row md:overflow-hidden">
			<section className="shrink-0 border-b border-border-subtle bg-bg-surface p-4 md:w-[32%] md:min-w-64 md:overflow-y-auto md:border-r md:border-b-0 md:p-5">
				{data.origin && (
					<button
						type="button"
						className={`${dialogButtonClass} mb-5 w-full`}
						disabled={disabled}
						onClick={() => onReturn(data.origin!)}
					>
						<ArrowLeft size={14} /> Original workspace
					</button>
				)}
				<h3 className="text-[13px] font-semibold">New worktree</h3>
				<p className="mt-2 leading-relaxed break-words text-fg-muted">
					{git?.head ? (
						<>
							Start a separate workspace from{" "}
							<strong className="font-medium text-fg">{branch}</strong> at{" "}
							<code>{git.head.slice(0, 8)}</code>.{" "}
							{git.files.length > 0 && (
								<>Your changes to {fileCount(git.files.length)} stay here.</>
							)}
						</>
					) : (
						"Make the first commit in this repository to create a worktree."
					)}
				</p>
				<form
					className="mt-4"
					onSubmit={(event) => {
						event.preventDefault();
						if (canCreate) onOpen(name);
					}}
				>
					<label
						className="text-[11px] font-medium text-fg-muted"
						htmlFor="worktree-name"
					>
						Worktree name
					</label>
					<input
						id="worktree-name"
						className="mt-1.5 h-9 w-full rounded-md border border-border bg-bg px-2.5 text-base text-fg outline-none placeholder:text-fg-dim focus:border-focus md:text-[12px]"
						autoComplete="off"
						spellCheck={false}
						placeholder="login-fix"
						maxLength={63}
						value={name}
						disabled={disabled}
						onChange={(event) => setName(event.target.value)}
					/>
					<div
						className={`mt-2 min-h-5 break-words text-[11px] ${name && (!valid || exists) ? "text-warning" : "text-fg-muted"}`}
					>
						{exists ? (
							"That name is already in use."
						) : !valid && name ? (
							"Start with a letter or digit. Use letters, digits, - and _."
						) : (
							<span className="inline-flex max-w-full items-center gap-1.5">
								<GitBranch size={12} className="shrink-0" />
								<span className="truncate">wingman/{name || "name"}</span>
							</span>
						)}
					</div>
					<button
						className={`${dialogPrimaryButtonClass} mt-3 w-full`}
						disabled={!canCreate}
					>
						<Plus size={14} /> Create and open
					</button>
				</form>
			</section>
			<div className="min-w-0 flex-1 px-4 py-2 md:overflow-y-auto md:px-5">
				{[true, false].map((agent) => {
					const items = data.items.filter((item) => item.agent === agent);
					return (
						<section key={String(agent)} className="py-3">
							<h3 className="mb-2 flex items-center gap-2 text-[13px] font-semibold">
								{agent ? "Agent changes" : "Named worktrees"}{" "}
								<span className="text-[11px] font-normal text-fg-dim">
									{items.length}
								</span>
							</h3>
							{items.length === 0 && (
								<p className="py-2 leading-relaxed text-fg-muted">
									{agent
										? "When an agent works in a private worktree, its changes appear here for review."
										: "Create a worktree to keep a task on its own branch."}
								</p>
							)}
							{items.map((item) => {
								const locked = item.inUse && !item.open;
								const Icon = agent ? Bot : GitBranch;
								return (
									<div
										key={item.name}
										className="flex flex-wrap items-center gap-x-2 gap-y-2 border-t border-border-subtle py-3"
									>
										<Icon size={15} className="shrink-0 text-fg-muted" />
										<div
											className="min-w-0 flex-[1_1_155px]"
											title={item.path || item.name}
										>
											<div className="truncate font-medium">
												{item.description || item.name}
											</div>
											<div className="mt-1 truncate text-[11px] text-fg-muted">
												{item.description && `${item.name} · `}
												{worktreeState(item)} · {fileCount(item.changes)}
												{!agent &&
													` uncommitted · ${item.branch || item.head.slice(0, 8)}`}
											</div>
										</div>
										{!item.current && (
											<div className="ml-auto flex items-center gap-1.5">
												<button
													className={
														agent ? dialogPrimaryButtonClass : dialogButtonClass
													}
													disabled={disabled || locked}
													aria-label={agent ? undefined : `Review ${item.name}`}
													onClick={() => onReview(item.name)}
												>
													{agent && item.path && !locked
														? "Recover and review"
														: "Review"}
												</button>
												{!agent && (
													<>
														<button
															className={dialogButtonClass}
															disabled={disabled || locked}
															onClick={() => onOpen(item.name)}
														>
															Open
														</button>
														<button
															className={`${iconButton} hover:text-danger`}
															title={
																item.changes
																	? "Save changes before removing"
																	: "Remove worktree"
															}
															aria-label={`Remove ${item.name}`}
															disabled={disabled || locked || item.changes > 0}
															onClick={() => onRemove(item)}
														>
															<Trash2 size={14} />
														</button>
													</>
												)}
											</div>
										)}
									</div>
								);
							})}
						</section>
					);
				})}
			</div>
		</div>
	);
}

type ChangesProps = {
	preview: WorktreePreview;
	item: Worktree;
	dirtyPaths: ReadonlySet<string>;
	disabled: boolean;
	onApply: (paths: string[]) => void;
	onDiscard: () => void;
};

function WorktreeChanges({
	preview,
	item,
	dirtyPaths,
	disabled,
	onApply,
	onDiscard,
}: ChangesProps) {
	const files = preview.files;
	const eligible = selectableFiles(files, dirtyPaths, item.agent);
	const [selected, setSelected] = useState(
		() => new Set(eligible.filter((f) => !f.omitted).map((f) => f.path)),
	);
	const [path, setPath] = useState(files[0]?.path);
	const current = files.find((file) => file.path === path);
	const paths = eligible
		.filter((file) => selected.has(file.path))
		.map((file) => file.path);
	const all = paths.length === eligible.length && eligible.length > 0;
	const toggle = (name: string) => {
		const next = new Set(selected);
		if (next.has(name)) next.delete(name);
		else next.add(name);
		setSelected(next);
	};
	const reason = current && blockedReason(current, dirtyPaths);
	const showModes =
		current &&
		current.beforeMode &&
		current.afterMode &&
		current.beforeMode !== current.afterMode;
	return (
		<>
			<div className="flex min-h-0 flex-1 flex-col md:flex-row">
				<section className="flex max-h-[32%] shrink-0 flex-col border-b border-border-subtle bg-bg-surface md:max-h-none md:w-[30%] md:min-w-60 md:border-r md:border-b-0">
					<label className="flex h-10 shrink-0 items-center gap-2 border-b border-border-subtle px-4 font-medium">
						<input
							type="checkbox"
							aria-label="Select all available files"
							ref={(element) => {
								if (element) element.indeterminate = paths.length > 0 && !all;
							}}
							disabled={disabled || eligible.length === 0}
							checked={all}
							onChange={() =>
								setSelected(
									new Set(all ? [] : eligible.map((file) => file.path)),
								)
							}
						/>
						{fileCount(files.length)}{" "}
						<span className="ml-auto font-normal text-fg-muted">
							{paths.length} selected
						</span>
					</label>
					<div className="overflow-y-auto py-1">
						{files.map((file) => {
							const blocked = blockedReason(file, dirtyPaths);
							const available = !blocked && (item.agent || !file.identical);
							return (
								<div
									key={file.path}
									className={`flex items-center gap-2 px-4 ${path === file.path ? "bg-bg-hover" : "hover:bg-bg-hover/50"}`}
								>
									<input
										type="checkbox"
										aria-label={`Apply ${file.path}`}
										title={blocked || undefined}
										disabled={disabled || !available}
										checked={available && selected.has(file.path)}
										onChange={() => toggle(file.path)}
									/>
									<button
										type="button"
										className="flex h-9 min-w-0 flex-1 items-center gap-2 text-left"
										title={file.path}
										aria-pressed={path === file.path}
										onClick={() => setPath(file.path)}
									>
										<span className="min-w-0 flex-1 truncate">{file.path}</span>
										<span
											className={`shrink-0 text-[11px] ${statusColor(file.status, !!blocked)}`}
										>
											{dirtyPaths.has(file.path)
												? "Unsaved"
												: file.conflict
													? "Conflict"
													: file.identical
														? "Same"
														: file.status}
										</span>
									</button>
								</div>
							);
						})}
					</div>
				</section>
				<section className="flex min-h-0 min-w-0 flex-1 flex-col bg-bg">
					{current ? (
						<>
							<header className="flex min-h-10 shrink-0 items-center gap-2 border-b border-border-subtle px-4">
								<span
									className="min-w-0 flex-1 truncate font-mono text-[11px]"
									title={current.path}
								>
									{current.path}
								</span>
								{showModes ? (
									<span className="shrink-0 text-fg-muted">
										{current.beforeMode?.toString(8)} →{" "}
										{current.afterMode?.toString(8)}
									</span>
								) : null}
								<span className="text-[11px] text-fg-muted">
									{current.conflict ? "Original change" : "Merge preview"}
								</span>
							</header>
							{reason && (
								<p className="shrink-0 bg-warning/10 px-4 py-2 text-warning">
									{reason}
									{current.conflict && " · This file will be skipped."}
								</p>
							)}
							<div className="min-h-0 flex-1">
								{current.omitted ||
								current.identical ||
								current.before === current.after ? (
									<div className="grid h-full place-items-center p-5 text-center text-fg-muted">
										{current.omitted ||
											(current.identical
												? "The workspace already contains this version."
												: showModes
													? "Only file permissions changed."
													: current.status === "D"
														? "Empty file deleted."
														: "Empty file added.")}
									</div>
								) : (
									<ReviewDiff key={current.path} file={current} />
								)}
							</div>
						</>
					) : (
						<p className="m-auto p-4 text-fg-muted">
							No changes to review in this workspace.
						</p>
					)}
				</section>
			</div>
			<footer className="flex shrink-0 flex-wrap items-center gap-2 border-t border-border-subtle px-4 py-3">
				<p className="min-w-0 flex-[1_1_250px] leading-relaxed text-fg-muted">
					{preview.outside > 0
						? `${fileCount(preview.outside)} outside this workspace. Review from the repository root.`
						: item.agent
							? "Selected files are applied without committing. Other changes stay pending."
							: "Copies the selected edits here. The source worktree stays intact."}
				</p>
				{item.agent && (
					<button
						className={dangerButton}
						disabled={disabled || preview.outside > 0}
						onClick={onDiscard}
					>
						Discard all…
					</button>
				)}
				<button
					className={dialogPrimaryButtonClass}
					disabled={disabled || paths.length === 0}
					onClick={() => onApply(paths)}
				>
					<Check size={14} /> Apply {fileCount(paths.length)}
				</button>
			</footer>
		</>
	);
}
