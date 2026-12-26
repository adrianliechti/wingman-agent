import { useQuery } from "@tanstack/react-query";
import {
	ChevronDown,
	ChevronRight,
	ClipboardCopy,
	FileDiff,
	Loader2,
} from "lucide-react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { useEffect, useRef, useState } from "react";
import { getGitHistory } from "../api/git";
import { queryKeys } from "../api/query";
import type { CompareMode, GitCommit } from "../types/protocol";
import type { TabDisposition } from "../types/tabs";
import {
	FloatingMenu,
	menuClass,
	MenuItem,
	MenuSeparator,
} from "./ui/Floating";

type OpenCompare = (
	base: string,
	head: string,
	mode: CompareMode,
	disposition?: TabDisposition,
) => void;

interface CommitMenu {
	x: number;
	y: number;
	commit: GitCommit;
}

const EMPTY_COMMITS: GitCommit[] = [];

export function GitHistoryPanel({
	open,
	disabled,
	shownCommit,
	onCompare,
	onWorkingTree,
	onToggle,
}: {
	open: boolean;
	disabled: boolean;
	/** The revision under review, or undefined for the working tree. */
	shownCommit?: string;
	onCompare: OpenCompare;
	onWorkingTree?: () => void;
	onToggle: () => void;
}) {
	"use no memo"; // TanStack Virtual's imperative instance must not be compiler-memoized.

	const historyQuery = useQuery({
		queryKey: queryKeys.git.history,
		enabled: open,
		staleTime: 0,
		queryFn: ({ signal }) => getGitHistory(signal),
	});
	const loading = historyQuery.isPending || historyQuery.isFetching;
	const error = historyQuery.error
		? historyQuery.error instanceof Error
			? historyQuery.error.message
			: String(historyQuery.error)
		: "";
	const commits = historyQuery.data ?? EMPTY_COMMITS;
	const [selection, setSelection] = useState<string[]>([]);
	const [menu, setMenu] = useState<CommitMenu | null>(null);
	const [alternateCopy, setAlternateCopy] = useState(false);
	const historyScrollRef = useRef<HTMLDivElement>(null);
	// oxlint-disable-next-line react/incompatible-library -- Compiler memoization is explicitly disabled for this component.
	const historyVirtualizer = useVirtualizer({
		count: commits.length,
		getScrollElement: () => historyScrollRef.current,
		estimateSize: () => 48,
		getItemKey: (index) => commits[index]?.hash ?? index,
		overscan: 8,
	});

	useEffect(() => {
		const hashes = new Set(commits.map((commit) => commit.hash));
		setSelection((current) => current.filter((hash) => hashes.has(hash)));
	}, [commits]);
	useEffect(() => {
		if (!menu) return;
		const update = (event: KeyboardEvent) => setAlternateCopy(event.altKey);
		window.addEventListener("keydown", update);
		window.addEventListener("keyup", update);
		return () => {
			window.removeEventListener("keydown", update);
			window.removeEventListener("keyup", update);
		};
	}, [menu]);

	const openSelection = (revisions: string[], disposition: TabDisposition) => {
		if (revisions.length === 2) {
			onCompare(revisions[0], revisions[1], "direct", disposition);
			return;
		}
		const commit = commits.find((entry) => entry.hash === revisions[0]);
		if (!commit) return;
		onCompare(
			commit.parents[0] ?? ":empty",
			commit.hash,
			"direct",
			disposition,
		);
	};
	const toggleSelection = (hash: string) => {
		const next = selection.includes(hash)
			? selection.filter((value) => value !== hash)
			: selection.length === 0
				? [hash]
				: [selection[0], hash];
		setSelection(next);
		openSelection(next.length > 0 ? next : [hash], "preview");
	};
	const openCommit = (commit: GitCommit) => {
		openSelection([commit.hash], "keep");
		setMenu(null);
	};
	const copyCommit = async (commit: GitCommit) => {
		const hash = alternateCopy ? commit.hash.slice(0, 7) : commit.hash;
		await navigator.clipboard.writeText(hash);
		setMenu(null);
	};

	return (
		<div className="flex h-full min-h-0 flex-col border-t border-border-subtle">
			<button
				type="button"
				onClick={onToggle}
				aria-expanded={open}
				className="flex h-9 w-full shrink-0 items-center gap-2 px-3.5 text-[13px] text-fg-muted hover:text-fg"
			>
				{open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
				Commits
			</button>
			{open && (
				<div className="flex min-h-0 flex-1 flex-col">
					{onWorkingTree && (
						<button
							type="button"
							aria-current={!shownCommit || undefined}
							className="mx-1.5 h-8 shrink-0 truncate rounded-lg px-2 text-left text-[13px] text-fg hover:bg-bg-surface aria-[current]:bg-bg-hover"
							onClick={onWorkingTree}
						>
							Uncommitted changes
						</button>
					)}
					{commits.length === 0 ? (
						<div className="min-h-0 flex-1 overflow-y-auto py-1 text-[12.5px]">
							{loading ? (
								<div className="flex h-16 items-center justify-center text-fg-dim">
									<Loader2 size={14} className="animate-spin" />
								</div>
							) : error ? (
								<div className="px-3.5 py-3 text-danger">{error}</div>
							) : (
								<div className="px-3.5 py-3 text-fg-dim">No commits yet</div>
							)}
						</div>
					) : (
						<div
							ref={historyScrollRef}
							data-virtual-git-history
							aria-label="Git commit history"
							className="min-h-0 flex-1 overflow-y-auto py-1"
						>
							<div
								className="relative w-full"
								style={{ height: historyVirtualizer.getTotalSize() }}
							>
								{historyVirtualizer.getVirtualItems().map((virtualRow) => {
									const commit = commits[virtualRow.index];
									return (
										<div
											key={virtualRow.key}
											data-index={virtualRow.index}
											className="absolute left-0 top-0 w-full"
											style={{
												height: virtualRow.size,
												transform: `translateY(${virtualRow.start}px)`,
											}}
										>
											<CommitRow
												commit={commit}
												position={selection.indexOf(commit.hash)}
												singleSelected={selection.length === 1}
												shown={commit.hash === shownCommit}
												disabled={disabled}
												onOpen={() => openSelection([commit.hash], "preview")}
												onSelect={() => toggleSelection(commit.hash)}
												onDoubleClick={() =>
													openSelection([commit.hash], "keep")
												}
												onContextMenu={(event) => {
													event.preventDefault();
													setAlternateCopy(event.altKey);
													setMenu({
														x: event.clientX,
														y: event.clientY,
														commit,
													});
												}}
											/>
										</div>
									);
								})}
							</div>
						</div>
					)}
				</div>
			)}
			{menu && (
				<FloatingMenu
					open
					onOpenChange={(nextOpen) => !nextOpen && setMenu(null)}
					reference={{ x: menu.x, y: menu.y }}
					label={`Actions for ${menu.commit.summary || menu.commit.hash.slice(0, 7)}`}
					className={menuClass}
				>
					<MenuItem
						icon={<FileDiff size={15} />}
						label="Open commit changes"
						onClick={() => openCommit(menu.commit)}
					/>
					<MenuSeparator />
					<MenuItem
						icon={<ClipboardCopy size={15} />}
						label={alternateCopy ? "Copy short hash" : "Copy commit hash"}
						hint="Alt"
						onClick={() => void copyCommit(menu.commit)}
					/>
				</FloatingMenu>
			)}
		</div>
	);
}

function CommitRow({
	commit,
	position,
	singleSelected,
	shown,
	disabled,
	onOpen,
	onSelect,
	onDoubleClick,
	onContextMenu,
}: {
	commit: GitCommit;
	position: number;
	singleSelected: boolean;
	shown: boolean;
	disabled: boolean;
	onOpen: () => void;
	onSelect: () => void;
	onDoubleClick: () => void;
	onContextMenu: (event: React.MouseEvent<HTMLDivElement>) => void;
}) {
	const commitLabel = commit.summary || commit.hash.slice(0, 7);
	const refs = commit.refs ?? [];
	const selected = position >= 0;
	const selectionRole = !selected
		? null
		: singleSelected
			? "commit"
			: position === 0
				? "base"
				: "comparison";
	const selectionAction = selectionRole
		? `Clear ${selectionRole} selection for ${commitLabel}`
		: `Select ${commitLabel} for comparison`;
	return (
		<div
			data-git-commit={commit.hash}
			onContextMenu={onContextMenu}
			className={`group relative mx-1.5 flex h-12 items-center rounded-lg pr-2 ${shown ? "bg-bg-hover" : "hover:bg-bg-surface"} ${disabled ? "opacity-40" : ""}`}
		>
			<button
				type="button"
				disabled={disabled}
				onClick={onOpen}
				onDoubleClick={onDoubleClick}
				aria-label={`Open changes for ${commitLabel}`}
				title={`${commit.summary}\n${commit.hash}\nDouble-click to keep open`}
				className="row-button min-w-0 flex-1 px-2 text-left"
			>
				<span className="flex min-w-0 items-center gap-1.5 text-[13px] leading-5 text-fg">
					<span className="min-w-0 truncate">
						{commit.summary || "Untitled commit"}
					</span>
					{refs.length > 0 && (
						<span
							className="flex max-w-[45%] shrink-0 gap-1 rounded-full bg-bg-active px-1.5 text-[11px] leading-4 text-fg-muted"
							title={refs.join(", ")}
						>
							<span className="truncate">{refs[0]}</span>
							{refs.length > 1 && <span>+{refs.length - 1}</span>}
						</span>
					)}
				</span>
				<span className="flex min-w-0 items-center gap-1 text-[12px] leading-4 text-fg-dim">
					<span className="shrink-0 font-mono text-[11.5px]">
						{commit.hash.slice(0, 7)}
					</span>
					<span className="truncate">
						· {commit.author} · {formatCommitDate(commit.authored_at)}
					</span>
				</span>
			</button>
			<button
				type="button"
				data-commit-select
				disabled={disabled}
				onClick={onSelect}
				aria-pressed={selected}
				aria-label={selectionAction}
				title={selectionAction}
				className="relative z-10 flex size-6 shrink-0 items-center justify-center opacity-0 group-hover:opacity-100 focus-visible:opacity-100 aria-pressed:opacity-100 pointer-coarse:opacity-100"
			>
				<span
					className={`flex size-4 items-center justify-center rounded-full border text-[9px] leading-none font-semibold ${selected ? "border-fg bg-fg text-bg" : "border-fg-dim hover:border-fg"}`}
				>
					{selected && (singleSelected || position > 0 ? "C" : "B")}
				</span>
			</button>
		</div>
	);
}

function formatCommitDate(value: string) {
	const date = new Date(value);
	if (Number.isNaN(date.getTime())) return value;
	const now = new Date();
	const minutes = Math.max(0, (now.getTime() - date.getTime()) / 60_000);
	if (minutes < 60) return `${Math.floor(minutes)}m ago`;
	if (minutes < 24 * 60) return `${Math.floor(minutes / 60)}h ago`;
	if (minutes < 7 * 24 * 60) return `${Math.floor(minutes / 60 / 24)}d ago`;
	return date.toLocaleDateString(undefined, {
		month: "short",
		day: "numeric",
		year: date.getFullYear() === now.getFullYear() ? undefined : "numeric",
	});
}
