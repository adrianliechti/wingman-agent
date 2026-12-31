import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	ArrowDownToLine,
	ArrowUpFromLine,
	Check,
	CheckCircle2,
	Copy,
	Paperclip,
	FileCode,
	ChevronDown,
	Code2,
	FileText,
	GitBranch,
	GitFork,
	GitCompareArrows,
	GitCommitHorizontal,
	Loader2,
	Minus,
	Plus,
	RefreshCw,
	RotateCcw,
	Search,
} from "lucide-react";
import {
	useEffect,
	useContext,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
	useCallback,
} from "react";
import {
	Group,
	Panel,
	type PanelSize,
	Separator,
	usePanelRef,
} from "react-resizable-panels";
import { revertDiff } from "../api/diffs";
import {
	fetchGitComparison,
	gitStatusQuery,
	fetchGitBranches,
	getGitBranches,
	initializeGitRepository,
	runGitCommand,
	type GitCommand,
	type GitCommandType,
} from "../api/git";
import { invalidateGitIndexQueries, queryKeys } from "../api/query";
import type {
	DiffSummary,
	DiffLayer,
	CompareMode,
	GitBranch as GitBranchInfo,
	GitFileStatus,
	GitStatus,
} from "../types/protocol";
import type { TabDisposition } from "../types/tabs";
import { PanelEmptyState } from "./ui/EmptyState";
import { Dialog, dialogButtonClass } from "./ui/Feedback";
import {
	FloatingMenu,
	FloatingSurface,
	menuClass,
	MenuItem,
	MenuSeparator,
} from "./ui/Floating";
import { GitHistoryPanel } from "./GitCompareControls";
import type { WorkspaceTab } from "../mainLayout";
import { workspaceClient } from "../state/workspaceClient";
import { ChangeScope } from "./ChangeScope";
import { useChangeScope } from "../hooks/useChangeScope";
import { ComparisonTitle } from "./ComparisonTitle";
import { LineRequestContext } from "../state/lineRequestContext";
import { useToast } from "./ui/Feedback";
import {
	ChangeReview,
	type ReviewFile,
	type ReviewControls,
} from "./ChangeReview";
import { ErrorPanel } from "./ErrorScreen";

interface Props {
	comparison?: WorkspaceTab;
	listOnly?: boolean;
	fullWidth?: boolean;
	onSearch?: () => void;
	onInteract?: () => void;
	onOpenDiff?: (
		path: string,
		layer?: DiffLayer,
		disposition?: TabDisposition,
	) => void;
	onOpenCompare?: (
		base: string,
		head: string,
		mode: CompareMode,
		disposition?: TabDisposition,
	) => void;
	onWorkingTree?: () => void;
	onWorktrees?: () => void;
	onOpenFile?: (path: string, disposition?: TabDisposition) => void;
}

interface GitMenuState {
	x: number;
	y: number;
	file: ReviewFile;
	staged: boolean;
	controls?: ReviewControls;
}

const EMPTY_GIT_STATUS: GitStatus = {
	branch: "",
	head: "",
	ahead: 0,
	behind: 0,
	has_remote: false,
	files: [],
};
const EMPTY_BRANCHES: GitBranchInfo[] = [];

export function DiffsPanel(props: Props) {
	const queryClient = useQueryClient();
	const statusQuery = useQuery(gitStatusQuery);
	const [busy, setBusy] = useState("");
	const [message, setMessage] = useState("");
	const [operationError, setError] = useState("");
	const error = operationError || statusQuery.error?.message || "";
	const [notice, setNotice] = useState("");
	const [revertTarget, setRevertTarget] = useState<DiffSummary | null>(null);
	const load = (action?: GitCommandType) => {
		if (
			action === "stage" ||
			action === "stage_all" ||
			action === "unstage" ||
			action === "unstage_all"
		) {
			return invalidateGitIndexQueries(queryClient);
		}
		return queryClient.invalidateQueries(
			{ queryKey: queryKeys.git.all },
			{ cancelRefetch: false },
		);
	};
	useEffect(() => {
		if (!notice) return;
		const timeout = window.setTimeout(() => setNotice(""), 3000);
		return () => window.clearTimeout(timeout);
	}, [notice]);

	const request = async (command: GitCommand) => {
		setBusy(command.type);
		setError("");
		setNotice("");
		let ok = false;
		try {
			const output = await runGitCommand(command);
			if (output) setNotice(output);
			await load(command.type);
			ok = true;
		} catch (e) {
			setError(e instanceof Error ? e.message : String(e));
		}
		setBusy("");
		return ok;
	};

	const confirmRevert = async () => {
		const diff = revertTarget;
		if (!diff) return;
		setBusy("revert");
		try {
			await revertDiff(diff.path);
			await load();
			setRevertTarget(null);
		} catch (e) {
			setError(e instanceof Error ? e.message : String(e));
		}
		setBusy("");
	};

	if (statusQuery.data === null) return <GitInitPrompt />;
	if (statusQuery.isPending) return <EmptyChanges loading />;
	return (
		<>
			<GitChanges
				{...props}
				status={statusQuery.data ?? EMPTY_GIT_STATUS}
				busy={busy}
				message={message}
				error={error}
				notice={notice}
				onMessage={setMessage}
				onRequest={request}
				onCommit={async () => {
					if (await request({ type: "commit", message })) setMessage("");
				}}
				onRevert={(file) => setRevertTarget(gitFileAsDiff(file))}
			/>
			<RevertDialog
				diff={revertTarget}
				onClose={() => setRevertTarget(null)}
				onConfirm={() => void confirmRevert()}
			/>
		</>
	);
}

function GitInitPrompt() {
	const queryClient = useQueryClient();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");

	const init = async () => {
		setBusy(true);
		setError("");
		try {
			await initializeGitRepository();
			await Promise.all([
				queryClient.invalidateQueries({ queryKey: queryKeys.workspace }),
				queryClient.invalidateQueries({ queryKey: queryKeys.git.all }),
			]);
		} catch (e) {
			setError(e instanceof Error ? e.message : String(e));
		}
		setBusy(false);
	};

	return (
		<div className="flex h-full flex-col overflow-hidden bg-transparent">
			<PanelEmptyState
				icon={GitBranch}
				title="Not a Git repository"
				hint="Initialize one to track, review, and commit changes."
			>
				<button
					type="button"
					disabled={busy}
					onClick={() => void init()}
					className="flex h-8 items-center gap-1.5 rounded-lg bg-bg-hover px-3 text-[13px] text-fg hover:bg-bg-active disabled:opacity-40"
				>
					{busy && <Loader2 size={14} className="animate-spin" />}
					Initialize Repository
				</button>
			</PanelEmptyState>
			{error && <InlineMessage kind="error" text={error} />}
		</div>
	);
}

function RevertDialog({
	diff,
	onClose,
	onConfirm,
}: {
	diff: DiffSummary | null;
	onClose: () => void;
	onConfirm: () => void;
}) {
	const verb = diff
		? diff.status === "added"
			? "Delete"
			: diff.status === "deleted"
				? "Restore"
				: "Discard changes"
		: "Revert";
	return (
		<Dialog
			open={diff !== null}
			title={`${verb}?`}
			description={
				diff
					? `This operation affects “${diff.path}” and cannot be undone in Wingman.`
					: undefined
			}
			onClose={onClose}
		>
			<button type="button" className={dialogButtonClass} onClick={onClose}>
				Cancel
			</button>
			<button
				type="button"
				className={`${dialogButtonClass} border-danger/40 text-danger hover:bg-danger/10`}
				onClick={onConfirm}
			>
				{verb}
			</button>
		</Dialog>
	);
}

function useLayer(layer: DiffLayer, enabled: boolean) {
	return useQuery({
		queryKey: [...queryKeys.diffs.all, "summary", layer],
		enabled,
		queryFn: async () => {
			const client = workspaceClient().changesets;
			return client.summary(client.layer(layer));
		},
	}).data;
}

function GitChanges({
	comparison,
	listOnly,
	fullWidth,
	onSearch,
	onInteract,
	status,
	busy,
	message,
	error,
	notice,
	onMessage,
	onRequest,
	onOpenDiff,
	onOpenCompare,
	onWorkingTree,
	onWorktrees,
	onOpenFile,
	onCommit,
	onRevert,
}: Props & {
	status: GitStatus;
	busy: string;
	message: string;
	error: string;
	notice: string;
	onMessage: (value: string) => void;
	onRequest: (command: GitCommand) => Promise<boolean>;
	onCommit: () => Promise<void>;
	onRevert: (file: GitFileStatus) => void;
}) {
	const client = useQueryClient();
	const chat = useContext(LineRequestContext);
	const toast = useToast();
	const [menu, setMenu] = useState<GitMenuState | null>(null);
	const [historyOpen, setHistoryOpen] = useState(false);
	const [stackCommitAction, setStackCommitAction] = useState(false);
	const historyPanelRef = usePanelRef();
	const commitBoxRef = useRef<HTMLDivElement>(null);
	const commitMeasureRef = useRef<HTMLTextAreaElement>(null);
	const commitButtonRef = useRef<HTMLButtonElement>(null);
	const scope = useChangeScope(
		status,
		!!window.shell && !comparison && !listOnly,
	);
	const comparing = !!comparison || !!scope.base;
	const stagedCount = status.files.filter((file) => file.staged).length;
	const hasStaged = stagedCount > 0 && !comparing;
	const staged = useLayer("staged", hasStaged);
	const changed = useLayer(
		"unstaged",
		!comparing && status.files.some((file) => file.changed),
	);
	const base = comparison?.compareBase ?? scope.base ?? "",
		head = comparison?.compareHead ?? (scope.base ? ":worktree" : ""),
		mode = comparison?.compareMode ?? (scope.base ? "merge-base" : "direct");
	const compared = useQuery({
		queryKey: queryKeys.git.compare(base, head, mode),
		enabled: comparing,
		staleTime: 0,
		queryFn: ({ signal }) => fetchGitComparison(base, head, mode, signal),
	});
	const files = useMemo<ReviewFile[]>(() => {
		if (comparing)
			return (
				compared.data?.files.map((file) => ({ ...file, key: file.path })) ?? []
			);
		const layerFiles = (layer: DiffLayer) => {
			const isStaged = layer === "staged";
			const byPath = new Map(
				(isStaged ? staged : changed)?.map((file) => [file.path, file]),
			);
			return status.files
				.filter((file) => (isStaged ? file.staged : file.changed))
				.map((git): ReviewFile => {
					const code = gitStatusLabel(git, isStaged);
					return {
						...byPath.get(git.path),
						key: layer + ":" + git.path,
						git,
						layer,
						path: git.path,
						original_path:
							git.original_path ?? byPath.get(git.path)?.original_path,
						status:
							code === "D"
								? "deleted"
								: code === "A" || code === "?"
									? "added"
									: "modified",
					};
				});
		};
		return [...layerFiles("staged"), ...layerFiles("unstaged")];
	}, [comparing, compared.data, status.files, staged, changed]);
	const disabled = busy !== "";
	const selectedGit = menu?.file.git;
	const openMenu = (
		event: React.MouseEvent,
		file: ReviewFile,
		isStaged: boolean,
		controls?: ReviewControls,
	) => {
		event.preventDefault();
		const button = event.currentTarget.getBoundingClientRect();
		const clicked = event.type === "click";
		setMenu({
			x: clicked ? button.left : event.clientX,
			y: clicked ? button.bottom : event.clientY,
			file,
			staged: isStaged,
			controls,
		});
	};
	const toggleHistory = () => {
		const panel = historyPanelRef.current;
		if (!panel) return;
		if (panel.isCollapsed()) {
			setHistoryOpen(true);
			panel.resize("300px");
		} else {
			setHistoryOpen(false);
			panel.collapse();
		}
	};
	const handleHistoryResize = ({ inPixels }: PanelSize) => {
		setHistoryOpen(inPixels > 38);
	};
	const measureCommitLayout = useCallback(() => {
		const box = commitBoxRef.current;
		const measure = commitMeasureRef.current;
		const button = commitButtonRef.current;
		if (!message.trim() || !box || !measure || !button) {
			setStackCommitAction(false);
			return;
		}
		// Measure at the width the field would have beside the button. Keeping
		// that width stable avoids the layout flipping when the button moves.
		measure.style.width = `${Math.max(1, box.clientWidth - button.offsetWidth - 2)}px`;
		const style = window.getComputedStyle(measure);
		const singleLineHeight =
			Number.parseFloat(style.lineHeight) +
			Number.parseFloat(style.paddingTop) +
			Number.parseFloat(style.paddingBottom);
		setStackCommitAction(
			/[\r\n]/.test(message) || measure.scrollHeight > singleLineHeight + 1,
		);
	}, [message]);
	useLayoutEffect(() => {
		measureCommitLayout();
		const box = commitBoxRef.current;
		if (!box || typeof ResizeObserver === "undefined") return;
		const observer = new ResizeObserver(measureCommitLayout);
		observer.observe(box);
		return () => observer.disconnect();
	}, [measureCommitLayout]);

	const toolbar = comparison ? (
		compared.data ? (
			<ComparisonTitle comparison={compared.data} />
		) : (
			<span className="flex-1 truncate">{comparison.label}</span>
		)
	) : (
		<>
			{scope.control && <ChangeScope {...scope.control} />}
			<BranchPicker
				compact={!!scope.control}
				status={status}
				disabled={disabled}
				onRequest={onRequest}
				onCompare={onOpenCompare}
			/>
			{busy === "pull" || busy === "push" ? (
				<span
					role="status"
					className="flex shrink-0 items-center gap-1.5 px-1 text-xs text-fg-dim"
				>
					<Loader2 size={13} className="animate-spin" />
					{busy === "pull" ? "Pulling…" : "Pushing…"}
				</span>
			) : (
				(status.ahead > 0 || status.behind > 0) && (
					<span
						className="shrink-0 rounded-full bg-bg-surface px-2 text-[11.5px] leading-5 text-fg-muted tabular-nums"
						title={`${status.ahead} to push, ${status.behind} to pull`}
					>
						{status.ahead > 0 && `↑${status.ahead}`}
						{status.ahead > 0 && status.behind > 0 && " "}
						{status.behind > 0 && `↓${status.behind}`}
					</span>
				)
			)}
			<div className="flex-1" />
		</>
	);
	const toolbarMenu = (close: () => void) => (
		<>
			{window.shell && !listOnly && (
				<MenuItem
					icon={<RefreshCw size={15} />}
					label="Reload changes"
					disabled={disabled}
					onClick={() => {
						close();
						void invalidateGitIndexQueries(client);
					}}
				/>
			)}
			{scope.base && (
				<MenuItem
					icon={<GitCommitHorizontal size={15} />}
					label="Uncommitted changes"
					hint={status.files.length}
					onClick={() => {
						close();
						scope.uncommitted();
					}}
				/>
			)}
			<MenuItem
				icon={<ArrowDownToLine size={15} />}
				label="Pull"
				hint={status.behind || undefined}
				disabled={disabled || !status.upstream}
				onClick={() => {
					close();
					void onRequest({ type: "pull" });
				}}
			/>
			<MenuItem
				icon={<ArrowUpFromLine size={15} />}
				label={status.upstream ? "Push" : "Publish branch"}
				hint={status.ahead || undefined}
				disabled={disabled || !status.has_remote}
				onClick={() => {
					close();
					void onRequest({ type: "push" });
				}}
			/>
			{onWorktrees && (
				<>
					<MenuSeparator />
					<MenuItem
						icon={<GitFork size={15} />}
						label="Worktrees"
						disabled={disabled}
						onClick={() => {
							close();
							onWorktrees();
						}}
					/>
				</>
			)}
		</>
	);
	const empty = comparing ? (
		compared.error ? (
			scope.base ? (
				<div className="flex h-full flex-col items-center justify-center gap-2 p-4 text-center text-xs text-fg-muted">
					<p role="alert">{compared.error.message}</p>
					<button
						type="button"
						className={dialogButtonClass}
						onClick={scope.uncommitted}
					>
						Show uncommitted changes
					</button>
				</div>
			) : (
				<ErrorPanel
					title="This tab stopped rendering"
					error={compared.error}
					errorInfo={null}
				/>
			)
		) : (
			<div className="flex h-full items-center justify-center gap-2 p-4 text-xs text-fg-dim">
				{compared.isPending
					? "Comparing revisions…"
					: "No file changes between these revisions"}
			</div>
		)
	) : (
		!error && <EmptyChanges />
	);
	return (
		<ChangeReview
			files={files}
			channel={compared.data?.channel}
			toolbar={toolbar}
			menu={comparison ? undefined : toolbarMenu}
			empty={empty}
			disabled={disabled}
			listOnly={listOnly}
			onSearch={onSearch}
			fullWidth={fullWidth}
			onInteract={onInteract}
			onOpenFile={(path) => onOpenFile?.(path, "keep")}
			onOpenDiff={
				comparing
					? undefined
					: (file) =>
							onOpenDiff?.(
								file.path,
								file.git?.conflict ? undefined : file.layer,
								"keep",
							)
			}
			onStage={(isStaged, file) =>
				void onRequest(
					file
						? {
								type: isStaged ? "unstage" : "stage",
								paths: gitFilePaths(file),
							}
						: { type: isStaged ? "unstage_all" : "stage_all" },
				)
			}
			onContextMenu={(event, file, controls) => {
				if (file.git || window.shell)
					openMenu(event, file, file.layer === "staged", controls);
			}}
			wrapList={(list) => (
				<Group
					id="git-changes-layout"
					orientation="vertical"
					className="h-full overflow-hidden bg-transparent"
				>
					<Panel
						id="git-current-changes"
						minSize="80px"
						className="min-h-0 overflow-hidden"
					>
						<div className="flex h-full min-h-0 flex-col overflow-hidden bg-transparent">
							{list}
							{error && <InlineMessage kind="error" text={error} />}
							{notice && !error && (
								<InlineMessage kind="notice" text={notice} />
							)}
							{hasStaged && (
								<form
									onSubmit={(e) => {
										e.preventDefault();
										if (!disabled && message.trim()) void onCommit();
									}}
									className="shrink-0 border-t border-border-subtle p-2"
								>
									<div className="mb-2 px-1.5 text-[12px] text-fg-dim">
										<span>
											Commit {stagedCount} staged{" "}
											{stagedCount === 1 ? "file" : "files"}
										</span>
									</div>
									<div
										ref={commitBoxRef}
										className={`relative min-h-8 rounded-lg border border-transparent bg-bg-surface transition-colors focus-within:border-border-strong ${
											stackCommitAction
												? "flex flex-col items-stretch"
												: "flex items-end"
										}`}
									>
										<textarea
											ref={commitMeasureRef}
											value={message}
											readOnly
											aria-hidden="true"
											tabIndex={-1}
											rows={1}
											className="pointer-events-none fixed left-0 top-0 -z-10 h-0 resize-none overflow-hidden px-2.5 py-1.5 text-[13px] leading-[18px] opacity-0"
										/>
										<textarea
											value={message}
											onChange={(e) => onMessage(e.target.value)}
											placeholder="Commit message…"
											aria-label="Commit message"
											rows={1}
											className={`field-sizing-content min-h-7 max-h-24 min-w-0 resize-none overflow-y-auto bg-transparent px-2.5 py-1.5 text-[13px] leading-[18px] text-fg placeholder:text-fg-dim outline-none ${
												stackCommitAction ? "w-full flex-none" : "flex-1"
											}`}
										/>
										{message.trim() && (
											<button
												ref={commitButtonRef}
												type="submit"
												disabled={disabled}
												title="Commit staged changes"
												className={`mb-0.5 mr-0.5 flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2 text-[12.5px] text-fg-muted transition-colors hover:bg-bg-hover hover:text-fg disabled:cursor-not-allowed disabled:opacity-25 ${
													stackCommitAction ? "self-end" : ""
												}`}
											>
												{busy === "commit" ? (
													<Loader2 size={14} className="animate-spin" />
												) : (
													<GitCommitHorizontal size={14} />
												)}
												Commit
											</button>
										)}
									</div>
								</form>
							)}
							{menu && (
								<FloatingMenu
									open
									onOpenChange={(open) => !open && setMenu(null)}
									reference={{ x: menu.x, y: menu.y }}
									label={`Actions for ${menu.file.path}`}
									className={menuClass}
								>
									{window.shell && (
										<>
											{chat && menu.file.status !== "deleted" && (
												<MenuItem
													icon={<Paperclip size={15} />}
													label="Attach as context"
													onClick={() => {
														setMenu(null);
														const { files, submitting } =
															chat.composer.getSnapshot();
														if (submitting) {
															toast({
																title:
																	"Wait for the current message to finish sending.",
															});
															return;
														}
														if (!files.includes(menu.file.path))
															chat.composer.update({
																files: [...files, menu.file.path],
															});
														chat.showSession();
													}}
												/>
											)}
											<MenuItem
												icon={<Copy size={15} />}
												label="Copy relative path"
												onClick={() => {
													setMenu(null);
													void navigator.clipboard
														.writeText(menu.file.path)
														.catch(() =>
															toast({
																title: "Could not copy the file path",
																tone: "error",
															}),
														);
												}}
											/>
											{menu.controls && (
												<MenuItem
													icon={<FileCode size={15} />}
													label={
														menu.controls.wholeFile
															? "Show changes only"
															: "Show whole file"
													}
													onClick={() => {
														setMenu(null);
														menu.controls?.toggleWholeFile();
													}}
												/>
											)}
											<MenuSeparator />
										</>
									)}
									{selectedGit && (
										<MenuItem
											icon={<FileText size={15} />}
											label="Open Changes"
											onClick={() => {
												setMenu(null);
												onOpenDiff?.(
													menu.file.path,
													selectedGit.conflict
														? undefined
														: menu.staged
															? "staged"
															: "unstaged",
													"keep",
												);
											}}
										/>
									)}
									{menu.file.status !== "deleted" && (
										<MenuItem
											icon={<Code2 size={15} />}
											label="Open File"
											onClick={() => {
												setMenu(null);
												onOpenFile?.(menu.file.path, "keep");
											}}
										/>
									)}
									{selectedGit && (
										<>
											<MenuItem
												icon={
													menu.staged ? <Minus size={15} /> : <Plus size={15} />
												}
												label={
													menu.staged ? "Unstage Changes" : "Stage Changes"
												}
												onClick={() => {
													const paths = gitFilePaths(selectedGit);
													setMenu(null);
													void onRequest(
														menu.staged
															? { type: "unstage", paths }
															: { type: "stage", paths },
													);
												}}
											/>
											{!menu.staged && (
												<>
													<MenuSeparator />
													<MenuItem
														icon={<RotateCcw size={15} />}
														label="Discard Changes"
														danger
														onClick={() => {
															const file = selectedGit;
															setMenu(null);
															onRevert(file);
														}}
													/>
												</>
											)}
										</>
									)}
								</FloatingMenu>
							)}
						</div>
					</Panel>
					{onOpenCompare && (
						<>
							<Separator
								aria-label="Resize Git history"
								disabled={!historyOpen}
								className={`relative z-20 -my-1.5 h-3 shrink-0 bg-transparent outline-none ${
									historyOpen ? "cursor-row-resize" : "pointer-events-none"
								}`}
							/>
							<Panel
								id="git-history"
								panelRef={historyPanelRef}
								defaultSize="37px"
								minSize="120px"
								maxSize="75%"
								collapsedSize="37px"
								collapsible
								groupResizeBehavior="preserve-pixel-size"
								onResize={handleHistoryResize}
								className="min-h-0 overflow-hidden"
							>
								<GitHistoryPanel
									open={historyOpen}
									disabled={disabled}
									shownCommit={comparison?.compareHead}
									onCompare={onOpenCompare}
									onWorkingTree={onWorkingTree}
									onToggle={toggleHistory}
								/>
							</Panel>
						</>
					)}
				</Group>
			)}
		/>
	);
}

function BranchPicker({
	compact,
	status,
	disabled,
	onRequest,
	onCompare,
}: {
	compact?: boolean;
	status: GitStatus;
	disabled: boolean;
	onRequest: (command: GitCommand) => Promise<boolean>;
	onCompare?: (base: string, head: string, mode: CompareMode) => void;
}) {
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const searchRef = useRef<HTMLInputElement>(null);
	const [open, setOpen] = useState(false);
	const [query, setQuery] = useState("");
	const [creating, setCreating] = useState(false);
	const [newBranch, setNewBranch] = useState("");
	const queryClient = useQueryClient();
	const branchesQuery = useQuery({
		queryKey: queryKeys.git.branches,
		enabled: false,
		queryFn: ({ signal }) => getGitBranches(signal),
	});
	const refreshBranches = useMutation({
		mutationFn: fetchGitBranches,
		onSuccess: (branches) => {
			queryClient.setQueryData(queryKeys.git.branches, branches);
			void queryClient.invalidateQueries({ queryKey: queryKeys.git.status });
		},
	});
	const refetchBranches = branchesQuery.refetch;
	const refetchRemoteBranches = refreshBranches.mutate;
	const branches = branchesQuery.data?.branches ?? EMPTY_BRANCHES;
	const warning = branchesQuery.data?.warning ?? "";
	const branchError = refreshBranches.error ?? branchesQuery.error;
	const loadError = branchError
		? branchError instanceof Error
			? branchError.message
			: String(branchError)
		: "";
	const loading = branchesQuery.isFetching || refreshBranches.isPending;

	useEffect(() => {
		if (!open) return;
		void (async () => {
			await refetchBranches();
			refetchRemoteBranches();
		})();
		requestAnimationFrame(() => searchRef.current?.focus());
	}, [open, refetchBranches, refetchRemoteBranches]);

	const filtered = useMemo(() => {
		const needle = query.trim().toLowerCase();
		if (!needle) return branches;
		return branches.filter((branch) =>
			`${branch.remote ? `${branch.remote}/` : ""}${branch.name}`
				.toLowerCase()
				.includes(needle),
		);
	}, [branches, query]);
	const local = filtered.filter((branch) => !branch.remote);
	const remote = filtered.filter((branch) => branch.remote);

	const close = () => {
		setOpen(false);
		setQuery("");
		setCreating(false);
		setNewBranch("");
	};
	const checkout = async (branch: GitBranchInfo) => {
		if (branch.current) {
			close();
			return;
		}
		if (
			await onRequest({
				type: "checkout_branch",
				name: branch.name,
				...(branch.remote ? { remote: branch.remote } : {}),
			})
		) {
			close();
		}
	};
	const compare = (branch: GitBranchInfo) => {
		const ref = branch.remote ? `${branch.remote}/${branch.name}` : branch.name;
		onCompare?.(ref, ":worktree", "merge-base");
		close();
	};
	const create = async () => {
		const name = newBranch.trim();
		if (!name) return;
		if (await onRequest({ type: "create_branch", name })) close();
	};

	return (
		<div className={compact ? "shrink-0" : "-ml-1.5 min-w-0"}>
			<button
				ref={setButton}
				type="button"
				disabled={disabled}
				onClick={() => setOpen((value) => !value)}
				title={status.upstream || status.branch || "Git branches"}
				aria-label={compact ? "Git branches" : undefined}
				aria-haspopup="dialog"
				aria-expanded={open}
				className="flex h-7 max-w-full min-w-0 items-center gap-1.5 rounded-md px-1.5 text-[13px] text-fg transition-colors hover:bg-bg-hover aria-expanded:bg-bg-hover disabled:opacity-40"
			>
				{compact ? (
					<GitBranch size={15} className="text-fg-muted" />
				) : (
					<>
						<span className="truncate">{status.branch || "Git"}</span>
						<ChevronDown size={14} className="shrink-0 text-fg-dim" />
					</>
				)}
			</button>

			<FloatingSurface
				open={open}
				onOpenChange={(nextOpen) => {
					if (nextOpen) setOpen(true);
					else close();
				}}
				reference={button}
				placement="bottom-start"
				role="dialog"
				label="Git branches"
				className="z-[100] w-[300px] overflow-hidden rounded-xl border border-border-strong bg-bg-elevated shadow-xl"
			>
				<div className="p-2 border-b border-border-subtle">
					<div className="flex h-8 items-center rounded-lg bg-bg-hover">
						<Search size={14} className="ml-2.5 shrink-0 text-fg-dim" />
						<input
							ref={searchRef}
							autoCapitalize="none"
							autoComplete="off"
							autoCorrect="off"
							spellCheck={false}
							value={query}
							onChange={(event) => setQuery(event.target.value)}
							placeholder="Find a branch…"
							aria-label="Find a branch"
							className="h-full min-w-0 flex-1 bg-transparent px-2 text-[13px] text-fg outline-none placeholder:text-fg-dim"
						/>
						<button
							type="button"
							disabled={loading}
							onClick={() => void refetchRemoteBranches()}
							title="Fetch and refresh branches"
							className="flex h-full w-8 items-center justify-center text-fg-dim hover:text-fg disabled:opacity-40"
						>
							<RefreshCw size={14} className={loading ? "animate-spin" : ""} />
						</button>
					</div>
				</div>

				{warning && (
					<div
						className="px-3 py-2 text-[12px] leading-4 text-warning border-b border-border-subtle"
						title={warning}
					>
						Remote refresh failed. Showing cached branches.
					</div>
				)}
				{loadError && (
					<div className="px-3 py-2 text-[12px] leading-4 text-danger border-b border-border-subtle">
						{loadError}
					</div>
				)}

				<div className="max-h-56 overflow-y-auto py-1">
					{loading && branches.length === 0 ? (
						<div className="h-16 flex items-center justify-center text-fg-dim">
							<Loader2 size={13} className="animate-spin" />
						</div>
					) : (
						<>
							<BranchSection
								title="Local"
								branches={local}
								disabled={disabled}
								onSelect={checkout}
								onCompare={onCompare ? compare : undefined}
							/>
							<BranchSection
								title="Remote"
								branches={remote}
								disabled={disabled}
								onSelect={checkout}
								onCompare={onCompare ? compare : undefined}
							/>
							{filtered.length === 0 && !loadError && (
								<div className="px-3 py-5 text-center text-[12.5px] text-fg-dim">
									No matching branches
								</div>
							)}
						</>
					)}
				</div>

				<div className="border-t border-border-subtle p-1.5">
					{creating ? (
						<form
							onSubmit={(event) => {
								event.preventDefault();
								if (!disabled) void create();
							}}
							className="flex items-center gap-1.5"
						>
							<input
								autoFocus
								autoCapitalize="none"
								autoComplete="off"
								autoCorrect="off"
								spellCheck={false}
								value={newBranch}
								onChange={(event) => setNewBranch(event.target.value)}
								placeholder="feature/name"
								aria-label="New branch name"
								className="h-8 min-w-0 flex-1 rounded-lg bg-bg-hover px-2.5 text-[13px] text-fg outline-none placeholder:text-fg-dim"
							/>
							<button
								type="submit"
								disabled={disabled || !newBranch.trim()}
								className="h-8 rounded-lg bg-fg px-3 text-[13px] font-medium text-bg disabled:opacity-30"
							>
								Create
							</button>
						</form>
					) : (
						<button
							type="button"
							disabled={disabled}
							onClick={() => setCreating(true)}
							className="flex h-8 w-full items-center gap-2 rounded-lg px-2.5 text-[13px] text-fg-muted hover:bg-bg-hover hover:text-fg disabled:opacity-35"
						>
							<Plus size={15} />
							Create new branch
						</button>
					)}
				</div>
			</FloatingSurface>
		</div>
	);
}

function BranchSection({
	title,
	branches,
	disabled,
	onSelect,
	onCompare,
}: {
	title: string;
	branches: GitBranchInfo[];
	disabled: boolean;
	onSelect: (branch: GitBranchInfo) => Promise<void>;
	onCompare?: (branch: GitBranchInfo) => void;
}) {
	if (branches.length === 0) return null;
	return (
		<div className="py-1">
			<div className="flex h-6 items-center px-3.5 text-[12px] text-fg-dim">
				{title}
			</div>
			{branches.map((branch) => {
				const label = branch.remote
					? `${branch.remote}/${branch.name}`
					: branch.name;
				return (
					<div
						key={`${branch.remote || "local"}:${branch.name}`}
						className="group mx-1.5 flex h-8 items-center rounded-lg hover:bg-bg-hover"
					>
						<button
							type="button"
							disabled={disabled && !branch.current}
							onClick={() => void onSelect(branch)}
							className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-lg px-2 text-left text-[13px] text-fg disabled:cursor-not-allowed disabled:opacity-40"
						>
							<span className="w-4 shrink-0 text-fg-muted">
								{branch.current && <Check size={15} />}
							</span>
							<span className="truncate">
								{branch.remote && (
									<span className="text-fg-dim">{branch.remote}/</span>
								)}
								{branch.name}
							</span>
						</button>
						{onCompare && (
							<button
								type="button"
								disabled={disabled}
								onClick={() => onCompare(branch)}
								title={`Compare ${label} with working tree`}
								aria-label={`Compare ${label} with working tree`}
								className="mr-1 flex size-6 shrink-0 items-center justify-center rounded-md text-fg-dim hover:bg-bg-active hover:text-fg disabled:opacity-30"
							>
								<GitCompareArrows size={14} />
							</button>
						)}
					</div>
				);
			})}
		</div>
	);
}

function EmptyChanges({ loading }: { loading?: boolean }) {
	if (loading) {
		return (
			<PanelEmptyState
				icon={Loader2}
				iconClassName="animate-spin text-fg-dim"
				title="Loading…"
			/>
		);
	}
	return (
		<PanelEmptyState
			icon={CheckCircle2}
			title="Working tree clean"
			hint="New, modified, and deleted files appear here."
		/>
	);
}

function InlineMessage({
	kind,
	text,
}: {
	kind: "error" | "notice";
	text: string;
}) {
	return (
		<div
			className={`mx-2 mb-1 px-2 py-1.5 rounded-lg text-[12px] whitespace-pre-wrap max-h-20 overflow-auto ${kind === "error" ? "bg-danger/10 text-danger" : "bg-bg-surface text-fg-dim"}`}
		>
			{text}
		</div>
	);
}

function gitFilePaths(file: GitFileStatus) {
	return file.original_path && file.original_path !== file.path
		? [file.path, file.original_path]
		: [file.path];
}

function gitFileAsDiff(file: GitFileStatus): DiffSummary {
	return {
		path: file.path,
		status:
			file.worktree_status === "?"
				? "added"
				: file.worktree_status === "D"
					? "deleted"
					: "modified",
	};
}

function gitStatusLabel(file: GitFileStatus, staged: boolean) {
	if (file.conflict) return "!";
	const value = staged ? file.index_status : file.worktree_status;
	return value && value !== "." ? value : "M";
}
