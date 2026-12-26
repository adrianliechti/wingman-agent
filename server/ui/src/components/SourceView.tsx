import { useFileSettings } from "../hooks/useFileSettings";
import { useFileMatches } from "../hooks/useFileMatches";
import { FindButtons } from "./FindOptions";
import { defaultFindOptions, type FileSearch } from "../api/search";
import { createPortal } from "react-dom";
import { ChevronDown, ChevronUp, ExternalLink, Search, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useWorkspaceInfo } from "../hooks/useWorkspaceInfo";
import { CodeRows } from "./CodeRows";

export interface SourceLocation {
	line?: number;
	column?: number;
	navigationKey?: number;
	find?: FileSearch;
}

export function SourceView({
	path,
	text,
	toolbar,
	line,
	column,
	navigationKey,
	find: initialFind,
}: SourceLocation & {
	path: string;
	text: string;
	toolbar: HTMLDivElement | null;
}) {
	const scroll = useRef<HTMLDivElement>(null);
	const input = useRef<HTMLInputElement>(null);
	const [search, setSearch] = useState<FileSearch>(
		initialFind ?? { ...defaultFindOptions, query: "" },
	);
	const [finding, setFinding] = useState(!!initialFind);
	const [index, setIndex] = useState<number>();
	const { wordWrap: wrap, scrollPastEnd } = useFileSettings();
	const workspace = useWorkspaceInfo();
	const content = useMemo(() => text.replace(/\r\n?/g, "\n"), [text]);
	const lines = useMemo(() => content.split("\n"), [content]);
	const matches = useFileMatches(
		content,
		finding ? search : null,
		search === initialFind ? line : undefined,
		column,
	);
	const count = matches.hits.length;
	const selected =
		index === undefined
			? Math.max(
					0,
					matches.hits.findIndex(
						(hit) => hit.line === line && hit.start + 1 === column,
					),
				)
			: index % Math.max(1, count);
	const current = matches.hits[selected];
	const focus = current?.line ?? line;
	const move = (delta: number) =>
		setIndex((selected + delta + count) % Math.max(1, count));
	function closeFind() {
		setFinding(false);
		scroll.current?.focus();
	}
	function find() {
		setFinding(true);
		requestAnimationFrame(() => {
			input.current?.focus();
			input.current?.select();
		});
	}
	useEffect(() => {
		function key(e: KeyboardEvent) {
			if (
				!e.shiftKey &&
				(e.metaKey || e.ctrlKey) &&
				e.key.toLowerCase() === "f" &&
				scroll.current?.getClientRects().length
			) {
				if (
					e.target instanceof Element &&
					e.target.closest("textarea,input,[contenteditable=true]") &&
					e.target !== input.current
				)
					return;
				e.preventDefault();
				find();
			}
		}
		window.addEventListener("keydown", key);
		return () => window.removeEventListener("keydown", key);
	}, []);
	const local =
		window.shell ||
		["localhost", "127.0.0.1", "[::1]"].includes(location.hostname);
	const absolute =
		workspace?.path.replaceAll("\\", "/").replace(/\/$/, "") + "/" + path;
	const uri =
		"vscode://file/" +
		absolute.replace(/^\//, "").split("/").map(encodeURIComponent).join("/") +
		(focus ? ":" + focus : "") +
		(current
			? ":" + (current.start + 1)
			: column && focus === line
				? ":" + column
				: "");
	return (
		<div className="flex h-full min-h-0 flex-col" data-source-view={path}>
			{toolbar &&
				createPortal(
					<>
						<button
							type="button"
							title="Find in file"
							aria-label="Find in file"
							className="toolbar-button"
							onClick={find}
						>
							<Search size={14} />
						</button>
						{local && workspace?.path && (
							<a
								className="toolbar-button"
								title="Open in VS Code"
								aria-label="Open in VS Code"
								href={uri}
							>
								<ExternalLink size={14} />
							</a>
						)}
					</>,
					toolbar,
				)}
			{finding && (
				<div
					className="@container shrink-0 border-b border-border bg-bg-surface px-2 py-1 text-[13px] text-fg-dim"
					data-file-find
				>
					<div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
						<div className="flex h-7 min-w-0 flex-1 basis-56 items-center rounded-lg bg-bg-input pr-1 focus-within:ring-1 focus-within:ring-info">
							<input
								ref={input}
								type="text"
								aria-label="Find in file"
								placeholder="Find in file"
								spellCheck={false}
								autoComplete="off"
								autoCapitalize="none"
								autoCorrect="off"
								className="h-7 min-w-0 flex-1 bg-transparent px-2 text-fg outline-none"
								value={search.query}
								onChange={(e) => {
									setIndex(0);
									setSearch({ ...search, query: e.target.value });
								}}
								onKeyDown={(e) => {
									if (e.nativeEvent.isComposing) return;
									if (e.key === "Escape") {
										e.stopPropagation();
										closeFind();
									}
									if (e.key === "Enter") {
										e.preventDefault();
										move(e.shiftKey ? -1 : 1);
									}
								}}
							/>
							<FindButtons
								value={search}
								onChange={(options) => {
									setIndex(0);
									setSearch({ ...options, query: search.query });
								}}
							/>
						</div>
						<div className="flex min-w-0 flex-1 basis-40 items-center @md:flex-none">
							<span role="status" className="mr-auto truncate text-xs">
								{matches.error ??
									(matches.workspaceOnly
										? "Workspace match"
										: matches.pending
											? "Searching…"
											: search.query &&
												(count ? selected + 1 : 0) +
													" of " +
													count +
													(matches.truncated ? "+" : ""))}
							</span>
							<button
								type="button"
								className="toolbar-button"
								disabled={!count}
								aria-label="Previous match"
								onClick={() => move(-1)}
							>
								<ChevronUp size={16} />
							</button>
							<button
								type="button"
								className="toolbar-button"
								disabled={!count}
								aria-label="Next match"
								onClick={() => move(1)}
							>
								<ChevronDown size={16} />
							</button>
							<button
								type="button"
								className="toolbar-button"
								aria-label="Close find"
								onClick={closeFind}
							>
								<X size={16} />
							</button>
						</div>
					</div>
				</div>
			)}
			<div
				className="min-h-0 flex-1 overflow-auto py-2"
				tabIndex={0}
				aria-label={"Source of " + path}
				role="region"
				ref={scroll}
			>
				<CodeRows
					{...{ path, scroll, lines, content, wrap, focus, navigationKey }}
					matches={matches.lines}
					current={current}
				/>
				{scrollPastEnd && (
					<div
						data-scroll-past-end
						aria-hidden="true"
						className="h-[calc(100%-1.5rem)]"
					/>
				)}
			</div>
		</div>
	);
}
