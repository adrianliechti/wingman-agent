import { useQuery, useQueryClient } from "@tanstack/react-query";
import { LockKeyhole, RefreshCw, Search, X, Loader2 } from "lucide-react";
import { queryKeys } from "../api/query";
import { useState, useMemo, useRef, type Ref } from "react";
import { fileQueries } from "../api/files";
import { useDebouncedValue } from "../hooks/useDebouncedValue";
import type { TabDisposition } from "../types/tabs";
import { FileTree, type FileTreeHandle } from "./FileTree";
import {
	defaultFindOptions,
	type FileSearch,
	type WorkspaceSearchRequest,
	type WorkspaceSearchMatch,
} from "../api/search";
import type { ServerMessage } from "../types/protocol";
import { useCodeSearch } from "../hooks/useCodeSearch";
import { FileFilters, FilterToggle, FindButtons } from "./FindOptions";
import { SearchPanel, type SearchPanelHandle } from "./SearchPanel";
import {
	searchSummary,
	workspaceSearchMatchID,
} from "../utils/workspaceSearch";
import { FileIcon } from "./ui/FileIcon";

interface Props {
	treeRef: Ref<FileTreeHandle>;
	currentPath?: string;
	onSearchResult: (
		path: string,
		line: number,
		column: number,
		search: FileSearch,
		disposition?: TabDisposition,
	) => void;
	subscribe: (handler: (message: ServerMessage) => void) => () => void;
	onFileSelect: (path: string, disposition?: TabDisposition) => void;
	onFileMove: (from: string, to: string) => void;
	platform?: string;
}

// A private session root only supports AHP reads. The project search, Git
// and mutation endpoints belong to the desktop's ordinary workspace.
export function SessionFilesPanel({
	directory,
	treeRef,
	currentPath,
	onFileSelect,
}: Pick<Props, "treeRef" | "currentPath" | "onFileSelect"> & {
	directory: string;
}) {
	const client = useQueryClient();
	return (
		<div className="flex h-full min-h-0 flex-col overflow-hidden">
			<div className="flex items-center gap-1.5 py-1 pr-1.5 pl-3 text-xs text-fg-dim">
				<LockKeyhole size={13} />
				Read only
				<button
					type="button"
					className="toolbar-button ml-auto"
					title="Refresh files"
					aria-label="Refresh files"
					onClick={() =>
						void client.invalidateQueries({ queryKey: queryKeys.files.all })
					}
				>
					<RefreshCw size={14} />
				</button>
			</div>
			<FileTree
				key={directory}
				ref={treeRef}
				sessionDirectory={directory}
				currentPath={currentPath}
				onFileSelect={onFileSelect}
			/>
		</div>
	);
}

export function WorkspaceFilesPanel({
	treeRef,
	currentPath,
	onSearchResult,
	subscribe,
	onFileSelect,
	onFileMove,
	platform,
}: Props) {
	const [filter, setFilter] = useState("");
	const searching = filter.startsWith("?");
	const [options, setOptions] = useState(defaultFindOptions);
	const [filters, setFilters] = useState({ include: "", exclude: "" });
	const [showFilters, setShowFilters] = useState(false);
	const panel = useRef<SearchPanelHandle>(null);
	const fileList = useRef<HTMLDivElement>(null);
	const [activeFile, setActiveFile] = useState(-1);
	const [dismissed, setDismissed] = useState<{
		request: WorkspaceSearchRequest;
		ids: Set<string>;
	}>();
	const find = {
		...options,
		query: searching ? filter.slice(1).trimStart() : "",
	};
	const results = useCodeSearch({ ...find, ...filters }, subscribe);
	const { request, files: allFiles } = results;
	const files = useMemo(() => {
		if (dismissed?.request !== request) return allFiles;
		const { ids } = dismissed;
		return allFiles
			.filter((file) => !ids.has(file.path))
			.map((file) => ({
				...file,
				matches: file.matches.filter(
					(hit) => !ids.has(workspaceSearchMatchID(file.path, hit)),
				),
			}))
			.filter((file) => file.matches.length > 0);
	}, [allFiles, dismissed, request]);
	const count = files.reduce((n, file) => n + file.matches.length, 0);
	function openHit(
		path: string,
		hit: WorkspaceSearchMatch,
		disposition?: TabDisposition,
	) {
		onSearchResult(
			path,
			hit.line,
			hit.column,
			{ ...find, endColumn: hit.end_column },
			disposition,
		);
	}
	const filename = searching ? "" : filter.trim();
	const query = useDebouncedValue(filename, 80);
	const matches = useQuery({
		...fileQueries.search(query),
		enabled: !!filename && query === filename,
	});
	const filtering = searching || !!filename;
	const settled = query === filename;
	const hits = filename && settled ? (matches.data ?? []) : [];
	return (
		<div className="flex h-full min-h-0 flex-col overflow-hidden">
			<div className="relative m-1.5 flex shrink-0 items-center rounded-lg bg-bg-surface pr-1 focus-within:ring-1 focus-within:ring-info">
				<Search
					size={14}
					aria-hidden="true"
					className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-fg-dim"
				/>
				<input
					value={filter}
					onChange={(event) => {
						setActiveFile(-1);
						setFilter(event.target.value);
					}}
					onKeyDown={(event) => {
						if (event.nativeEvent.isComposing) return;
						if (event.key === "ArrowDown" || event.key === "ArrowUp") {
							const step = event.key === "ArrowDown" ? 1 : -1;
							if (searching) panel.current?.move(step);
							else if (hits.length) {
								const index =
									activeFile < 0 && step === -1
										? hits.length - 1
										: Math.min(hits.length - 1, Math.max(0, activeFile + step));
								setActiveFile(index);
								fileList.current?.children[index]?.scrollIntoView({
									block: "nearest",
								});
							} else return;
							event.preventDefault();
						}
						if (event.key === "Enter" && searching) {
							event.preventDefault();
							panel.current?.open();
							return;
						}
						if (event.key === "Escape" && filter) {
							event.preventDefault();
							event.stopPropagation();
							setFilter("");
						}
						if (event.key === "Enter" && hits.length)
							onFileSelect((hits[activeFile] ?? hits[0]).path);
					}}
					placeholder="Filter, or ? to search"
					aria-label="Filter files"
					autoCapitalize="none"
					autoComplete="off"
					autoCorrect="off"
					spellCheck={false}
					className="h-7 min-w-0 flex-1 rounded-lg bg-transparent pl-8 text-[13px] text-fg outline-none placeholder:text-fg-dim"
				/>
				{searching && <FindButtons value={options} onChange={setOptions} />}
				{filter && (
					<button
						type="button"
						aria-label={searching ? "Close workspace search" : "Clear filter"}
						title="Clear filter"
						className="flex size-5 shrink-0 items-center justify-center rounded text-fg-dim hover:text-fg"
						onClick={() => setFilter("")}
					>
						<X size={13} />
					</button>
				)}
			</div>
			{searching && (
				<>
					<div className="shrink-0 px-2">
						<div className="flex h-7 items-center gap-1 text-xs text-fg-dim">
							<span role="status" className="flex-1 truncate">
								{!find.query
									? "Search in files"
									: results.error
										? ""
										: results.loading && !count
											? "Searching…"
											: searchSummary(count, files.length, results.truncated)}
							</span>
							{results.loading && (
								<Loader2 size={12} className="animate-spin" />
							)}
							<FilterToggle
								active={!!(filters.include || filters.exclude)}
								visible={showFilters}
								toggle={() => setShowFilters(!showFilters)}
							/>
						</div>
						{showFilters && (
							<FileFilters value={filters} onChange={setFilters} />
						)}
						{results.error && (
							<div role="alert" className="text-xs text-danger wrap-anywhere">
								{results.error}
							</div>
						)}
					</div>
					<SearchPanel
						key={JSON.stringify(request)}
						ref={panel}
						files={files}
						onDismiss={(id) =>
							setDismissed((old) => ({
								request,
								ids: new Set(old?.request === request ? old.ids : []).add(id),
							}))
						}
						onOpenFile={openHit}
					/>
				</>
			)}
			{filename && (
				<div
					role="group"
					aria-label="Matching files"
					ref={fileList}
					className="min-h-0 flex-1 overflow-y-auto px-1.5 pb-1.5"
				>
					{hits.map(({ path, name }, index) => (
						<button
							key={path}
							type="button"
							title={path}
							aria-current={
								(activeFile < 0
									? path === currentPath
									: activeFile === index) || undefined
							}
							className="flex h-7 w-full items-center gap-2 rounded-lg px-2 text-left text-[13px] text-fg hover:bg-bg-surface aria-[current]:bg-bg-hover"
							onClick={() => onFileSelect(path)}
							onDoubleClick={() => onFileSelect(path, "keep")}
						>
							<FileIcon path={path} />
							<span className="flex min-w-0 items-baseline gap-1.5">
								<span className="max-w-full shrink-0 truncate">{name}</span>
								<span className="min-w-0 truncate text-[12px] text-fg-dim">
									{path.slice(0, Math.max(0, path.length - name.length - 1))}
								</span>
							</span>
						</button>
					))}
					{hits.length === 0 && (
						<p role="status" className="px-2 py-1 text-[12.5px] text-fg-dim">
							{matches.isError
								? "Could not search files"
								: matches.isPending || !settled
									? "Searching…"
									: "No matching files"}
						</p>
					)}
					{hits.length >= 50 && (
						<p className="px-2 py-1 text-[12.5px] text-fg-dim">
							First 50 matches
						</p>
					)}
				</div>
			)}
			<div className={filtering ? "hidden" : "flex min-h-0 flex-1 flex-col"}>
				<FileTree
					ref={treeRef}
					currentPath={currentPath}
					onFileSelect={onFileSelect}
					onFileMove={onFileMove}
					platform={platform}
				/>
			</div>
		</div>
	);
}
