import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Search, X } from "lucide-react";
import { useState, type Ref } from "react";
import { fileQueries } from "../api/files";
import { useDebouncedValue } from "../hooks/useDebouncedValue";
import type { ServerMessage } from "../types/protocol";
import type { TabDisposition } from "../types/tabs";
import { FileTree, type FileTreeHandle } from "./FileTree";
import { SearchPanel } from "./SearchPanel";
import { FileIcon } from "./ui/FileIcon";

interface Props {
	treeRef: Ref<FileTreeHandle>;
	currentPath?: string;
	searching: boolean;
	searchFocusKey: number;
	onCloseSearch: () => void;
	onFileSelect: (path: string, disposition?: TabDisposition) => void;
	onFileMove: (from: string, to: string) => void;
	onOpenSearchResult: (
		path: string,
		line: number,
		column: number,
		disposition?: TabDisposition,
	) => void;
	platform?: string;
	subscribe?: (handler: (message: ServerMessage) => void) => () => void;
}

export function WorkspaceFilesPanel({
	treeRef,
	currentPath,
	searching,
	searchFocusKey,
	onCloseSearch,
	onFileSelect,
	onFileMove,
	onOpenSearchResult,
	platform,
	subscribe,
}: Props) {
	const [filter, setFilter] = useState("");
	const query = useDebouncedValue(filter.trim(), 80);
	const matches = useQuery({
		...fileQueries.search(query),
		enabled: query !== "",
		placeholderData: keepPreviousData,
	});
	const filtering = filter.trim() !== "";
	const settled = query === filter.trim() && !matches.isPlaceholderData;
	const hits = filtering ? (matches.data ?? []) : [];
	return (
		<div className="flex h-full min-h-0 flex-col overflow-hidden">
			<div className={searching ? "hidden" : "flex min-h-0 flex-1 flex-col"}>
				<div className="relative m-1.5 shrink-0">
					<Search
						size={14}
						aria-hidden="true"
						className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-fg-dim"
					/>
					<input
						value={filter}
						onChange={(event) => setFilter(event.target.value)}
						onKeyDown={(event) => {
							if (event.nativeEvent.isComposing) return;
							if (event.key === "Escape" && filter) {
								event.preventDefault();
								event.stopPropagation();
								setFilter("");
							}
							if (event.key === "Enter" && settled && hits[0])
								onFileSelect(hits[0].path);
						}}
						placeholder="Filter files…"
						aria-label="Filter files"
						autoCapitalize="none"
						autoComplete="off"
						autoCorrect="off"
						spellCheck={false}
						className="h-7 w-full rounded-lg bg-bg-surface pr-7 pl-8 text-[13px] text-fg outline-none placeholder:text-fg-dim focus:bg-bg-hover"
					/>
					{filter && (
						<button
							type="button"
							aria-label="Clear filter"
							title="Clear filter"
							className="absolute top-1/2 right-1 flex size-5 -translate-y-1/2 items-center justify-center rounded text-fg-dim hover:text-fg"
							onClick={() => setFilter("")}
						>
							<X size={13} />
						</button>
					)}
				</div>
				{filtering && (
					<div
						role="group"
						aria-label="Matching files"
						className="min-h-0 flex-1 overflow-y-auto px-1.5 pb-1.5"
					>
						{hits.map(({ path, name }) => (
							<button
								key={path}
								type="button"
								title={path}
								aria-current={path === currentPath || undefined}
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
			<div className={searching ? "min-h-0 flex-1" : "hidden"}>
				<SearchPanel
					active={searching}
					focusKey={searchFocusKey}
					onClose={onCloseSearch}
					onOpenFile={onOpenSearchResult}
					subscribe={subscribe}
				/>
			</div>
		</div>
	);
}
