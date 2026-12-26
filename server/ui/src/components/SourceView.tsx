import { createPortal } from "react-dom";
import {
	ChevronDown,
	ChevronUp,
	ExternalLink,
	Search,
	WrapText,
	X,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useWorkspaceInfo } from "../hooks/useWorkspaceInfo";
import { CodeRows } from "./CodeRows";

export interface SourceLocation {
	line?: number;
	column?: number;
	navigationKey?: number;
}

export function SourceView({
	path,
	text,
	toolbar,
	line,
	column,
	navigationKey,
}: SourceLocation & {
	path: string;
	text: string;
	toolbar: HTMLDivElement | null;
}) {
	const scroll = useRef<HTMLDivElement>(null);
	const input = useRef<HTMLInputElement>(null);
	const [query, setQuery] = useState("");
	const [finding, setFinding] = useState(false);
	const [index, setIndex] = useState(0);
	const [wrap, setWrap] = useState(true);
	const workspace = useWorkspaceInfo();
	const content = useMemo(() => text.replace(/\r\n?/g, "\n"), [text]);
	const lines = useMemo(() => content.split("\n"), [content]);
	const matches = useMemo(() => {
		const result: number[] = [];
		if (!finding || !query) return result;
		const needle = query.toLowerCase();
		lines.forEach((value, i) => {
			if (value.toLowerCase().includes(needle)) result.push(i + 1);
		});
		return result;
	}, [finding, query, lines]);
	const selected = index % Math.max(1, matches.length);
	const focus = matches[selected] ?? line;
	const move = (delta: number) =>
		setIndex((selected + delta + matches.length) % Math.max(1, matches.length));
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
		(column && focus === line ? ":" + column : "");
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
						<button
							type="button"
							title="Wrap lines"
							aria-label="Wrap lines"
							aria-pressed={wrap}
							className="toolbar-button aria-pressed:bg-bg-hover"
							onClick={() => setWrap(!wrap)}
						>
							<WrapText size={14} />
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
				<div className="flex min-h-9 shrink-0 items-center gap-1 border-b border-border-subtle px-2 text-xs text-fg-dim">
					<div className="flex min-w-0 flex-1 items-center gap-1">
						<input
							ref={input}
							type="text"
							aria-label="Find in file"
							placeholder="Find in file"
							className="h-7 min-w-0 flex-1 rounded bg-bg-input px-2 text-fg"
							value={query}
							onChange={(e) => {
								setIndex(0);
								setQuery(e.target.value);
							}}
							onKeyDown={(e) => {
								if (e.key === "Escape") {
									setFinding(false);
									scroll.current?.focus();
								}
								if (e.key === "Enter") move(e.shiftKey ? -1 : 1);
							}}
						/>
						{query && (
							<span role="status" className="whitespace-nowrap">
								{matches.length ? selected + 1 : 0} / {matches.length}
							</span>
						)}
						<button
							type="button"
							className="toolbar-button"
							disabled={!matches.length}
							aria-label="Previous matching line"
							onClick={() => move(-1)}
						>
							<ChevronUp size={14} />
						</button>
						<button
							type="button"
							className="toolbar-button"
							disabled={!matches.length}
							aria-label="Next matching line"
							onClick={() => move(1)}
						>
							<ChevronDown size={14} />
						</button>
						<button
							type="button"
							className="toolbar-button"
							aria-label="Close find"
							onClick={() => setFinding(false)}
						>
							<X size={14} />
						</button>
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
					search={finding ? query : ""}
				/>
			</div>
		</div>
	);
}
