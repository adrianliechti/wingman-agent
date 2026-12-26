import { useMutation, useQuery } from "@tanstack/react-query";
import {
	CornerDownLeft,
	GitFork,
	Loader2,
	MessageSquare,
	Sparkles,
	X,
} from "lucide-react";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { fileQueries } from "../api/files";
import { defaultFindOptions, type FileSearch } from "../api/search";
import type { ServerMessage } from "../types/protocol";
import { useWorkspace, type SettingsPatch } from "../state/workspaceContext";
import type { SessionSettings } from "../state/sessionStore";
import { searchChats } from "../state/fleet";
import { useFleet, useListAgents } from "../hooks/useFleet";
import { useAgents } from "../hooks/useAgents";
import { useDebouncedValue } from "../hooks/useDebouncedValue";
import { useChatCommands } from "../hooks/useChatCommands";
import { useCodeSearch } from "../hooks/useCodeSearch";
import type { ChatCommand } from "../api/chatCommands";
import { formatAgentName } from "../utils/agents";
import {
	searchSummary,
	workspaceSearchMatchID,
} from "../utils/workspaceSearch";
import { ModelProviderIcon } from "./ModelProviderIcon";
import { FileFilters, FilterToggle, FindButtons } from "./FindOptions";
import { SearchSnippet } from "./SearchSnippet";
import { FileIcon } from "./ui/FileIcon";
import { Dialog, useToast } from "./ui/Feedback";

const types = ["All", "Sessions", "Files", "Code", "Actions"] as const;
export type SearchType = (typeof types)[number];

export interface SearchAction {
	alias?: string;
	id: string;
	label: string;
	hint?: string;
	icon?: ReactNode;
	run: () => void;
}

export type SearchSkill = ChatCommand;
interface Item {
	key: string;
	group: string;
	label: ReactNode;
	hint?: string;
	icon?: ReactNode;
	run: () => void;
}

interface Props {
	type: SearchType;
	onTypeChange: (value: SearchType) => void;
	sessionId?: string;
	settings: SessionSettings;
	setSettings: (patch: SettingsPatch) => Promise<void>;
	onClose: () => void;
	actions: SearchAction[];
	onRunSkill: (skill: SearchSkill) => void;
	onSelectSession: (id: string) => void;
	openFiles: string[];
	onOpenFile: (
		path: string,
		line?: number,
		column?: number,
		search?: FileSearch,
	) => void;
	subscribe: (handler: (message: ServerMessage) => void) => () => void;
}

export function SearchDialog({
	type,
	onTypeChange,
	sessionId,
	settings,
	setSettings,
	onClose,
	actions,
	onRunSkill,
	onSelectSession,
	openFiles,
	onOpenFile,
	subscribe,
}: Props) {
	const toast = useToast();
	const listId = useId();
	const [query, setQuery] = useState("");
	const [activeKey, setActiveKey] = useState<string | null>(null);
	const listRef = useRef<HTMLDivElement>(null);
	const input = useRef<HTMLInputElement>(null);
	const all = type === "All";
	const showActions = all || type === "Actions";
	const skills = useChatCommands(sessionId, showActions);
	const fleet = useFleet();
	const agents = useAgents();
	const { backend } = useWorkspace();
	useListAgents(
		backend,
		agents,
		type === "Sessions" || (all && query) ? undefined : backend,
	);
	const q = query.trim().toLowerCase();
	const fileQuery =
		type === "Files" || (all && q.length >= 2) ? query.trim() : "";
	const debounced = useDebouncedValue(fileQuery, 80);
	const fileResults = useQuery({
		...fileQueries.search(debounced),
		enabled: !!fileQuery && fileQuery === debounced,
	});
	const [options, setOptions] = useState(defaultFindOptions);
	const [filters, setFilters] = useState({ include: "", exclude: "" });
	const [filtersVisible, setFiltersVisible] = useState(false);
	const code = type === "Code";
	const codeQuery = code || (all && q.length >= 2) ? query : "";
	const find = { query: codeQuery, ...(code ? options : defaultFindOptions) };
	const results = useCodeSearch(
		{
			...find,
			...(code ? filters : { include: "", exclude: "" }),
			limit: all ? 5 : 250,
		},
		subscribe,
	);
	const loading =
		results.loading ||
		(fileQuery && (fileQuery !== debounced || fileResults.isPending)) ||
		(type === "Sessions" &&
			!fleet.error &&
			(!fleet.loaded || fleet.starting.length > 0));

	const switchModel = useMutation({
		mutationFn: (model: string) => setSettings({ model }),
		onError: (error) =>
			toast({
				title: "Could not change model",
				description: String(error),
				tone: "error",
			}),
	});

	function buildItems() {
		const out: Item[] = [];
		const match = (...parts: (string | undefined)[]) =>
			!q || parts.some((part) => part?.toLowerCase().includes(q));
		if (all || type === "Sessions") {
			const groups = searchChats(fleet.sessions, q, (id) =>
				formatAgentName(id, agents.find((a) => a.id === id)?.name),
			);
			for (const [group, hits] of [
				["Needs attention", groups.attention],
				[q ? "Sessions" : "Recents", groups.recent],
			] as const) {
				for (const { chat, session } of hits.slice(
					0,
					all ? (q ? 8 : 5) : 200,
				)) {
					const Icon = chat === session ? MessageSquare : GitFork;
					const project =
						session.project?.displayName || formatAgentName(session.provider);
					out.push({
						key: "session:" + chat.id,
						group,
						label: (
							<>
								{chat.title}
								<span className="text-fg-dim">
									{" "}
									· {project}
									{session.archived && " · Archived"}
								</span>
							</>
						),
						icon: (
							<span className="relative">
								<Icon size={16} />
								{chat.state === "needs-input" && (
									<span className="absolute -top-1 -right-1 size-2 rounded-full border border-bg-elevated bg-warning" />
								)}
							</span>
						),
						run: () => onSelectSession(chat.id),
					});
				}
			}
		}
		const paths =
			fileQuery && fileQuery === debounced
				? fileResults.data?.slice(0, all ? 6 : 50).map((f) => f.path)
				: type === "Files" && !q
					? openFiles
					: [];
		for (const path of paths ?? []) {
			const split = path.lastIndexOf("/");
			out.push({
				key: "file:" + path,
				group: q ? "Files" : "Open files",
				label: path.slice(split + 1),
				hint: split > 0 ? path.slice(0, split) : undefined,
				icon: <FileIcon path={path} size={16} />,
				run: () => onOpenFile(path),
			});
		}
		if (showActions) {
			for (const a of actions) {
				if (match(a.label, a.alias))
					out.push({ ...a, key: "action:" + a.id, group: "Actions" });
			}
		}
		for (const file of results.files) {
			for (const hit of file.matches) {
				out.push({
					key: "hit:" + workspaceSearchMatchID(file.path, hit),
					group: "Code",
					label: (
						<span className="text-[12.5px]">
							<SearchSnippet match={hit} />
						</span>
					),
					hint: file.path + ":" + hit.line,
					icon: <FileIcon path={file.path} size={16} />,
					run: () =>
						onOpenFile(file.path, hit.line, hit.column, {
							...find,
							endColumn: hit.end_column,
						}),
				});
			}
		}
		if (showActions) {
			const models = settings.models.filter(
				(m) => m.id !== settings.model && match("Switch to " + m.name, m.id),
			);
			for (const m of models.slice(0, all && !q ? 5 : undefined)) {
				out.push({
					key: "model:" + m.id,
					group: "Models",
					label: "Switch to " + m.name,
					icon: <ModelProviderIcon namespace={m.namespace} size={16} />,
					run: () => switchModel.mutate(m.id),
				});
			}
			for (const s of skills) {
				if (!match("/" + s.name, s.description)) continue;
				out.push({
					key: "skill:" + s.name,
					group: s.kind === "skill" ? "Skills" : "Commands",
					label: "/" + s.name,
					hint: s.description || s.input_hint,
					icon: <Sparkles size={16} />,
					run: () => onRunSkill(s),
				});
			}
		}
		return out;
	}
	const items = buildItems();

	const active = Math.max(
		0,
		items.findIndex((item) => item.key === activeKey),
	);
	const selected = items[active];
	useEffect(() => {
		listRef.current
			?.querySelector('[aria-selected="true"]')
			?.scrollIntoView({ block: "nearest" });
	}, [active, selected?.key]);
	function clearSelection() {
		setActiveKey(null);
		listRef.current?.scrollTo(0, 0);
	}
	function changeType(next: SearchType) {
		clearSelection();
		onTypeChange(next);
		input.current?.focus();
	}
	function choose(item: Item) {
		if (item.key === "action:find-in-files") {
			setQuery("");
			changeType("Code");
			return;
		}
		onClose();
		item.run();
	}
	function onKeyDown(e: React.KeyboardEvent) {
		if (e.nativeEvent.isComposing) return;
		if (e.key === "ArrowDown" || e.key === "ArrowUp") {
			const index = active + (e.key === "ArrowDown" ? 1 : -1);
			setActiveKey(
				items[Math.max(0, Math.min(index, items.length - 1))]?.key ?? null,
			);
		} else if (e.key === "Enter" && e.target === input.current) {
			if (selected) choose(selected);
		} else if (
			(e.key === "ArrowLeft" || e.key === "ArrowRight") &&
			(!query || e.altKey || e.target !== input.current)
		) {
			changeType(
				types[
					(types.indexOf(type) +
						(e.key === "ArrowRight" ? 1 : -1) +
						types.length) %
						types.length
				],
			);
		} else return;
		e.preventDefault();
	}
	const error =
		results.error ||
		(fileQuery && fileQuery === debounced && fileResults.isError
			? "Could not search files"
			: type === "Sessions"
				? fleet.error
				: "");
	const empty =
		!query && code
			? "Search text in workspace files"
			: !q && type === "Files"
				? "Search by filename or path"
				: "No matches";

	return (
		<Dialog
			open
			title="Search"
			initialFocus="first"
			onClose={onClose}
			panelClassName="flex h-[min(576px,calc(100dvh-2rem))] max-w-[672px] flex-col overflow-hidden rounded-[20px] bg-bg-elevated text-[14px] text-fg"
		>
			<div className="shrink-0 border-b border-border-strong px-3 pt-2 pb-3 sm:px-6 sm:pt-3 sm:pb-3.5">
				<div className="flex h-8 items-center gap-2">
					<input
						ref={input}
						type="text"
						autoCapitalize="none"
						autoComplete="off"
						autoCorrect="off"
						spellCheck={false}
						placeholder="Search"
						role="combobox"
						aria-label="Search"
						aria-expanded="true"
						aria-controls={listId}
						aria-activedescendant={selected ? listId + "-" + active : undefined}
						aria-autocomplete="list"
						value={query}
						onChange={(event) => {
							setQuery(event.target.value);
							clearSelection();
						}}
						onKeyDown={onKeyDown}
						className="h-full min-w-0 flex-1 bg-transparent text-base outline-none placeholder:text-fg-dim sm:text-[15px]"
					/>
					{loading && (
						<Loader2
							className="animate-spin text-fg-dim"
							size={15}
							aria-label="Searching"
						/>
					)}
					<button
						type="button"
						className="toolbar-button"
						aria-label="Close search"
						title="Close search"
						onClick={onClose}
					>
						<X size={19} />
					</button>
				</div>
				<div
					className="mt-1.5 flex items-center gap-0.5 overflow-x-auto sm:gap-1"
					role="tablist"
					aria-label="Search type"
					onKeyDown={onKeyDown}
				>
					{types.map((name) => (
						<button
							key={name}
							type="button"
							role="tab"
							aria-selected={type === name}
							aria-controls={listId + "-panel"}
							tabIndex={type === name ? 0 : -1}
							onClick={() => changeType(name)}
							className="h-7 shrink-0 rounded-lg px-2 text-[13px] hover:bg-bg-hover aria-selected:bg-bg-active sm:px-2.5 sm:text-sm"
						>
							{name}
						</button>
					))}
				</div>
				{code && (
					<div className="mt-2">
						<div className="flex items-center gap-1">
							<FindButtons value={options} onChange={setOptions} />
							<FilterToggle
								active={!!(filters.include || filters.exclude)}
								visible={filtersVisible}
								toggle={() => setFiltersVisible(!filtersVisible)}
							/>
							<span role="status" className="ml-auto text-xs text-fg-dim">
								{results.files.length > 0 &&
									searchSummary(
										items.length,
										results.files.length,
										results.truncated,
									)}
							</span>
						</div>
						{filtersVisible && (
							<FileFilters value={filters} onChange={setFilters} />
						)}
					</div>
				)}
			</div>
			<div
				role="tabpanel"
				id={listId + "-panel"}
				aria-label={type}
				className="min-h-0 flex-1 overflow-y-auto px-2.5 pb-3"
				ref={listRef}
			>
				<div id={listId} role="listbox" aria-label="Search results">
					{items.map((item, i) => (
						<div key={item.key}>
							{items[i - 1]?.group !== item.group && (
								<div className="px-3.5 pt-4 pb-1.5 text-xs text-fg-dim">
									{item.group}
								</div>
							)}
							<div
								id={listId + "-" + i}
								role="option"
								aria-selected={i === active}
								onClick={() => choose(item)}
								onMouseMove={() => setActiveKey(item.key)}
								className="flex h-9 w-full cursor-pointer items-center gap-2.5 rounded-[10px] pr-2 pl-3.5 aria-selected:bg-bg-active"
							>
								<span className="flex size-4 shrink-0 items-center justify-center text-fg-muted [&>svg]:size-4">
									{item.icon}
								</span>
								<span className="min-w-0 truncate">{item.label}</span>
								{item.hint && (
									<span
										className="ml-auto max-w-[45%] truncate text-xs text-fg-dim"
										dir="rtl"
									>
										<bdi>{item.hint}</bdi>
									</span>
								)}
								{i === active && (
									<span
										aria-hidden="true"
										className={`hidden size-6 shrink-0 items-center justify-center rounded-md bg-fg text-bg sm:flex ${item.hint ? "" : "ml-auto"}`}
									>
										<CornerDownLeft size={15} />
									</span>
								)}
							</div>
						</div>
					))}
				</div>
				{error && (
					<p role="alert" className="px-3 py-4 text-sm text-danger">
						{error}
					</p>
				)}
				{!error && items.length === 0 && (
					<p role="status" className="py-10 text-center text-sm text-fg-dim">
						{loading ? "Searching…" : empty}
					</p>
				)}
			</div>
			<div className="hidden shrink-0 items-center gap-5 border-t border-border-strong px-6 py-3 text-xs text-fg-dim sm:flex [&>span]:flex [&>span]:items-center [&>span]:gap-1.5 [&_kbd]:rounded [&_kbd]:border [&_kbd]:border-border-strong [&_kbd]:px-1 [&_kbd]:py-0.5 [&_kbd]:font-sans">
				<span>
					Close <kbd>Esc</kbd>
				</span>
				<span>
					Change type {query && <kbd>Alt</kbd>} <kbd>←</kbd> <kbd>→</kbd>
				</span>
				<span>
					Navigate <kbd>↑</kbd> <kbd>↓</kbd>
				</span>
				<span className="ml-auto">
					Select <kbd>Enter</kbd>
				</span>
			</div>
		</Dialog>
	);
}
