import { DesktopSessionContext } from "../desktop/session";
import { lineCard, lineLocation } from "../../state/lineRequest";
import { thoughtTitle } from "./thought";
import { useDisclosure } from "./disclosures";
import { VirtualOutput } from "./VirtualOutput";
import {
	Brain,
	ChevronRight,
	FilePen,
	FileSymlink,
	FileText,
	Globe,
	LoaderCircle,
	MessageSquare,
	Monitor,
	Paperclip,
	Palette,
	Search,
	SquareTerminal,
	Trash2,
	Wrench,
} from "lucide-react";
import type { MessageAttachment } from "@microsoft/agent-host-protocol";
import {
	memo,
	type ReactNode,
	useContext,
	useEffect,
	useRef,
	useState,
} from "react";
import { visibleAttachments } from "../../api/chatCommands";
import type { ChatEntry } from "../../types/session";
import type { ToolLocation } from "../../types/protocol";
import { MarkdownContent } from "../MarkdownContent";
import { MarkdownReply } from "../markdownWorkspace";
import { ImageViewer } from "../ui/ImageViewer";
import { looksLikeDiffPath, shouldRenderDiff } from "./diffOutput";
import { summarizeTools, type ToolBucket, toolBucket } from "./stepSummary";
import { PromptActions } from "../desktop/MessageActions";
import type { ActivityGroup } from "./turns";

export const EntryView = memo(function EntryView({
	entry,
	isStreaming,
}: {
	entry: ChatEntry;
	isStreaming: boolean;
}) {
	if (entry.type === "notice") {
		return (
			<div
				data-entry-id={entry.id}
				role="note"
				className="mb-4 pl-3.5 chat-code leading-relaxed whitespace-pre-wrap break-words text-fg-dim select-text"
			>
				{entry.content}
			</div>
		);
	}

	if (entry.type === "user") {
		const shown = visibleAttachments(entry.attachments);
		const chips = (entry.files?.length ?? 0) + shown.length > 0;
		return (
			<div
				data-entry-id={entry.id}
				className="group/prompt relative mb-9 flex justify-end select-text"
			>
				<div className="chat-user-message chat-prose min-w-0 rounded-[14px] px-4 py-3 break-words text-fg">
					{entry.content && (
						<div className="whitespace-pre-wrap">{entry.content}</div>
					)}
					{chips && (
						<div
							className={`flex flex-wrap gap-1 ${entry.content ? "mt-2" : ""}`}
						>
							{entry.files?.map((path) => (
								<span
									key={path}
									className="max-w-[240px] truncate rounded bg-bg-active px-1.5 py-0.5 font-mono text-[11px] text-fg-muted"
									title={path}
								>
									{path.split("/").pop() || path}
								</span>
							))}
							{shown.map((attachment, i) => (
								<AttachmentChip
									key={`attachment-${i}`}
									attachment={attachment}
								/>
							))}
						</div>
					)}
					<EntryImages entry={entry} spaced={!!entry.content || chips} />
				</div>
				<PromptActions entry={entry} />
			</div>
		);
	}

	return (
		<div
			data-entry-id={entry.id}
			className="chat-prose mb-5 min-w-0 select-text break-words"
		>
			<MarkdownReply value={entry.id}>
				<MarkdownContent text={entry.content} streaming={isStreaming} />
			</MarkdownReply>
			<EntryImages entry={entry} spaced={!!entry.content} />
		</div>
	);
});

export function AttachmentChip({
	attachment,
	children,
}: {
	attachment: MessageAttachment;
	children?: ReactNode;
}) {
	const desktop = useContext(DesktopSessionContext);
	const path = attachment.label;
	if (
		desktop?.onDesign &&
		"displayKind" in attachment &&
		attachment.displayKind === "design" &&
		path &&
		!/(^\/|\\|(^|\/)\.\.?(\/|$))/.test(path)
	) {
		return (
			<div className="flex max-w-full items-center gap-1 rounded-lg border border-border-strong bg-bg-surface p-1 text-xs text-fg">
				<button
					type="button"
					className="flex min-w-0 items-center gap-2 rounded-md px-1.5 py-1 hover:bg-bg-hover"
					aria-label={"Open design " + path}
					title={"Open design " + path}
					onClick={() => desktop.onDesign?.(path)}
				>
					<Palette size={15} className="shrink-0 text-orange" />
					<span className="max-w-52 truncate">{path}</span>
				</button>
				{children}
			</div>
		);
	}
	const card = lineCard(attachment);
	if (card) {
		const filename = card.path.split("/").pop() || card.path;
		const location = lineLocation({ ...card, path: filename });
		return (
			<div
				data-line-card={card.kind}
				className="relative flex min-w-0 max-w-full items-start rounded-xl bg-bg-active/60 text-[13px] text-fg"
			>
				<details className="group min-w-0 max-w-full open:w-full">
					<summary
						className="cursor-pointer list-none px-3 py-2"
						title={lineLocation(card) + " · Show selection"}
					>
						<span className="line-clamp-2 max-w-72 whitespace-pre-wrap wrap-anywhere group-open:line-clamp-none">
							{card.body || "Selected code"}
						</span>
						<span className="mt-1 block max-w-72 truncate text-xs text-fg-dim">
							{card.kind} · {location}
							{card.removed ? " · removed" : ""}
						</span>
					</summary>
					<div className="border-t border-border-strong px-3 py-2">
						<span
							className="block truncate text-xs text-fg-muted"
							title={lineLocation(card)}
						>
							{lineLocation(card)}
							{card.source && " · " + card.source}
						</span>
						<pre className="mt-1 max-h-40 max-w-full overflow-auto text-xs select-text">
							{card.text}
						</pre>
					</div>
				</details>
				{children && (
					<div className="mt-1 mr-1 shrink-0 [&>button]:flex [&>button]:size-5 [&>button]:items-center [&>button]:justify-center [&>button]:rounded-full [&>button]:hover:bg-bg-active">
						{children}
					</div>
				)}
			</div>
		);
	}
	const Icon = attachment.type === "chat" ? MessageSquare : Paperclip;
	return (
		<span
			className="flex max-w-[240px] items-center gap-1 rounded bg-bg-active px-1.5 py-0.5 font-mono text-[11px] text-fg-muted"
			title={
				attachment.type === "chat"
					? `Chat: ${attachment.label}`
					: attachment.label
			}
		>
			<Icon size={10} className="shrink-0" />
			<span className="truncate">{attachment.label}</span>
			{children}
		</span>
	);
}

function EntryImages({ entry, spaced }: { entry: ChatEntry; spaced: boolean }) {
	const [viewing, setViewing] = useState<string | null>(null);
	if (!entry.images?.length) return null;
	return (
		<div className={`flex flex-wrap gap-1.5 ${spaced ? "mt-2" : ""}`}>
			{entry.images.map((src, i) => (
				<button
					key={`${entry.id}-img-${i}`}
					type="button"
					onClick={() => setViewing(src)}
					aria-label="View image"
					className="block cursor-zoom-in overflow-hidden rounded bg-bg-active focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
				>
					<img
						src={src}
						alt="attachment"
						className="block max-h-40 max-w-[240px] object-contain"
					/>
				</button>
			))}
			{viewing && (
				<ImageViewer
					src={viewing}
					alt="attachment"
					onClose={() => setViewing(null)}
				/>
			)}
		</div>
	);
}

function SummaryChevron({ expanded }: { expanded: boolean }) {
	return (
		<ChevronRight
			size={12}
			className={`shrink-0 transition-transform ${expanded ? "rotate-90" : ""}`}
			aria-hidden="true"
		/>
	);
}

function formatReasoningDuration(ms: number): string {
	if (ms < 1000) return "<1s";
	const seconds = Math.round(ms / 1000);
	return seconds < 60
		? `${seconds}s`
		: `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}

// One line for everything the agent did between two messages. It stays closed
// and keeps its height while thoughts and tools stream in, so neither progress
// nor the end of the turn moves the text around it.
export const ActivityView = memo(function ActivityView({
	group,
	isActive,
	thinking,
	onOpenFile,
}: {
	group: ActivityGroup;
	isActive: boolean;
	thinking: boolean;
	onOpenFile?: (path: string, line?: number) => void;
}) {
	const [expanded, setExpanded] = useDisclosure(group.id);
	const { entries } = group;
	const tools = entries.filter((entry) => entry.type === "tool");
	const thoughts = entries.filter((entry) => entry.type === "reasoning");
	const { label, running, failed } = tools.length
		? summarizeTools(tools, isActive)
		: { label: "", running: 0, failed: 0 };
	const latest = entries.at(-1)!;
	const live = thinking && !running && latest.type === "reasoning";
	const ms = thoughts.reduce((n, t) => n + (t.reasoningDuration ?? 0), 0);
	const time = !live && ms ? formatReasoningDuration(ms) : "";
	const title = live
		? thoughtTitle(latest.content)
		: tools.length
			? undefined
			: thoughts
					.map((entry) => thoughtTitle(entry.content))
					.filter(Boolean)
					.at(-1);
	const text =
		title ||
		(live ? "Thinking" : label || (time ? `Thought for ${time}` : "Thought"));
	const Icon = live || !tools.length ? Brain : Wrench;
	return (
		<div className="@container mb-4" data-tool-group>
			<button
				type="button"
				data-entry-id={group.id}
				onClick={() => setExpanded(!expanded)}
				aria-expanded={expanded}
				className="flex max-w-full cursor-pointer items-center gap-2 py-[3px] chat-detail text-left text-fg-dim transition-colors hover:text-fg-muted"
			>
				{running > 0 ? (
					<LoaderCircle
						size={12}
						className="shrink-0 animate-spin"
						aria-label="Tool running"
					/>
				) : (
					<Icon size={12} className="shrink-0" aria-hidden="true" />
				)}
				<span
					className={live ? "truncate text-shimmer" : "truncate"}
					title={text}
				>
					{text}
				</span>
				{time && (title || label) && (
					<span className="shrink-0 tabular-nums">
						· {label && <span className="@max-sm:sr-only">thought for </span>}
						{time}
					</span>
				)}
				{failed > 0 && (
					<span className="shrink-0 text-danger">
						{tools.length === 1 ? "Failed" : `${failed} failed`}
					</span>
				)}
				<SummaryChevron expanded={expanded} />
			</button>
			{expanded && (
				<div className="mt-1 divide-y divide-border-subtle rounded-xl border border-border-subtle px-3 py-1">
					{entries.map((entry) =>
						entry.type === "tool" ? (
							<ToolRow
								key={entry.id}
								entry={entry}
								running={isActive && entry.toolResult === undefined}
								onOpenFile={onOpenFile}
							/>
						) : (
							<div
								key={entry.id}
								data-entry-id={entry.id}
								className="chat-thinking py-1.5 chat-detail leading-relaxed break-words text-fg-dim select-text"
							>
								<MarkdownContent
									text={entry.content}
									streaming={live && entry === latest}
								/>
							</div>
						),
					)}
				</div>
			)}
		</div>
	);
});

function parseArgs(json?: string): Record<string, unknown> | null {
	if (!json) return null;
	try {
		const v: unknown = JSON.parse(json);
		if (v && typeof v === "object" && !Array.isArray(v)) {
			return v as Record<string, unknown>;
		}
	} catch {}
	return null;
}

const ToolRow = memo(function ToolRow({
	entry,
	running,
	onOpenFile,
}: {
	entry: ChatEntry;
	running: boolean;
	onOpenFile?: (path: string, line?: number) => void;
}) {
	const [expanded, setExpanded] = useDisclosure(`detail:${entry.id}`);
	const [showAll, setShowAll] = useDisclosure(`output:${entry.id}`);
	const [hovered, setHovered] = useState(false);
	const displayHint = entry.toolHint ? truncate(entry.toolHint, 80) : "";
	const result = (entry.toolResult || "").replace(/\n+$/, "");
	const isDiff = shouldRenderDiff(entry.toolKind, entry.toolName, result);
	const args = isDiff ? null : parseArgs(entry.toolArgs);
	const isCommandTool =
		entry.toolName === "exec" ||
		entry.toolName === "shell" ||
		entry.toolName === "exec_command" ||
		entry.toolName === "Run command" ||
		(entry.toolKind === "execute" && typeof args?.command === "string");
	const toolLabel =
		entry.toolName === "exec" ||
		entry.toolName === "shell" ||
		entry.toolName === "exec_command"
			? "Run command"
			: entry.toolName;
	const headerHint = displayHint
		? `${isCommandTool ? "$ " : ""}${displayHint}`
		: "";
	const locations = entry.toolLocations ?? [];
	const limit = isDiff ? 4000 : 2000;
	const overflows = result.length > limit;
	const shown = showAll ? result : truncate(result, limit);

	const command =
		isCommandTool && typeof args?.command === "string" ? args.command : "";
	const workdir =
		isCommandTool && typeof args?.workdir === "string" ? args.workdir : "";
	const argEntries =
		!command && args
			? Object.entries(args).map(([key, value]) => ({
					key,
					value: truncate(
						typeof value === "string" ? value : JSON.stringify(value),
						600,
					),
				}))
			: [];
	const hasInputDetails = !!command || argEntries.length > 0;
	const hasDetails = hasInputDetails || !!result;
	const canExpand = hasDetails && !entry.toolPartial;

	return (
		<div
			data-entry-id={entry.id}
			onMouseEnter={() => setHovered(true)}
			onMouseLeave={() => setHovered(false)}
		>
			<div className="flex min-w-0 flex-nowrap items-center gap-1 overflow-hidden py-[3px]">
				<button
					type="button"
					aria-expanded={canExpand ? expanded : undefined}
					aria-disabled={!canExpand}
					tabIndex={canExpand ? 0 : -1}
					className={`group flex min-w-0 items-center gap-2 overflow-hidden text-left chat-detail text-fg-muted transition-colors ${
						canExpand ? "cursor-pointer hover:text-fg" : "cursor-default"
					}`}
					onClick={() => canExpand && setExpanded(!expanded)}
				>
					{running ? (
						<span className="flex w-3 shrink-0 items-center justify-center text-fg-dim">
							<LoaderCircle
								size={12}
								className="animate-spin"
								aria-label={
									entry.toolPartial ? "Preparing tool" : "Tool running"
								}
							/>
						</span>
					) : (
						<DisclosureIcon
							icon={<ToolIcon entry={entry} />}
							expanded={expanded}
							disabled={!canExpand}
						/>
					)}
					<span className="shrink-0">{toolLabel}</span>
					{entry.toolFailed && (
						<span className="shrink-0 text-danger">Failed</span>
					)}
					{headerHint && (
						<span
							className="min-w-0 flex-1 truncate chat-code text-fg-dim"
							title={entry.toolHint}
						>
							{headerHint}
						</span>
					)}
				</button>
				{onOpenFile && locations.length > 0 && (
					<div className="flex min-w-0 max-w-[45%] shrink-0 items-center gap-1 overflow-hidden">
						{locations.map((location, index) => (
							<button
								key={`${location.path}:${location.line ?? ""}:${index}`}
								type="button"
								className="min-w-0 max-w-[260px] cursor-pointer truncate rounded px-1 py-px chat-code text-fg-dim transition-colors hover:bg-bg-hover hover:text-fg"
								title={location.path}
								onClick={() => onOpenFile(location.path, location.line)}
							>
								{toolLocationLabel(location)}
							</button>
						))}
					</div>
				)}
			</div>
			{expanded && canExpand && (
				<div
					className={`mt-1 mb-1.5 ml-5 rounded-md bg-bg-surface px-3 py-2 chat-code leading-relaxed whitespace-pre-wrap break-all text-fg-dim ${
						showAll ? "max-h-[50vh] overflow-y-auto overscroll-contain" : ""
					}`}
				>
					{command ? (
						<div className="text-fg">
							<span className="text-fg-dim">$ </span>
							{command}
							{workdir && <span className="text-fg-dim"> [in {workdir}]</span>}
						</div>
					) : (
						argEntries.map(({ key, value }) => (
							<div key={key}>
								<span className="text-fg-muted">{key}:</span> {value}
							</div>
						))
					)}
					{hasInputDetails && result && (
						<div className="my-1.5 h-px bg-border-subtle" />
					)}
					{result &&
						(showAll && result.length > 12000 ? (
							<VirtualOutput
								text={result}
								lineClass={isDiff ? diffLineClass : undefined}
							/>
						) : isDiff ? (
							<DiffText text={shown} />
						) : (
							shown
						))}
				</div>
			)}
			{expanded && result && (
				<div className="mb-1 flex h-4 items-center gap-3 pl-5">
					{overflows && (
						<button
							type="button"
							className="text-xs text-fg-dim hover:text-fg transition-colors cursor-pointer"
							aria-expanded={showAll}
							onClick={() => setShowAll(!showAll)}
						>
							{showAll
								? "Show less"
								: `Show all (${formatChars(result.length)})`}
						</button>
					)}
					{hovered && (
						<CopyTextButton text={entry.toolResult ?? ""} label="Copy" />
					)}
				</div>
			)}
		</div>
	);
});

function DiffText({ text }: { text: string }) {
	return (
		<div className="-mx-3">
			{text.split("\n").map((line, i) => (
				<div
					key={`${i}-${line.slice(0, 24)}`}
					className={`px-3 ${diffLineClass(line)}`}
				>
					{line || " "}
				</div>
			))}
		</div>
	);
}

function diffLineClass(line: string): string {
	if (
		line.startsWith("diff ") ||
		line.startsWith("index ") ||
		line.startsWith("---") ||
		line.startsWith("+++")
	) {
		return "text-fg-muted";
	}
	if (line.startsWith("@@")) {
		return "text-purple bg-[rgba(197,134,192,0.08)]";
	}
	if (line.startsWith("*** ")) {
		return "text-purple bg-[rgba(197,134,192,0.08)]";
	}
	if (line.startsWith("+")) {
		return "text-success bg-[rgba(78,201,176,0.08)]";
	}
	if (line.startsWith("-")) {
		return "text-danger bg-[rgba(244,135,113,0.08)]";
	}
	if (looksLikeDiffPath(line)) {
		return "border-y border-border-subtle bg-bg-active/50 text-fg font-medium";
	}
	if (line.startsWith("\\ No newline")) {
		return "text-fg-dim italic";
	}
	return "";
}

// Rows show their kind icon at rest and the disclosure chevron on hover or while open.
function DisclosureIcon({
	icon,
	expanded,
	disabled = false,
}: {
	icon: React.ReactNode;
	expanded: boolean;
	disabled?: boolean;
}) {
	return (
		<span className="flex w-3 shrink-0 items-center justify-center text-fg-dim">
			<span
				className={
					expanded
						? "hidden"
						: disabled
							? "flex"
							: "flex group-hover:hidden group-focus-visible:hidden"
				}
			>
				{icon}
			</span>
			{!disabled && (
				<ChevronRight
					size={12}
					aria-hidden="true"
					className={
						expanded
							? "rotate-90"
							: "hidden group-hover:block group-focus-visible:block"
					}
				/>
			)}
		</span>
	);
}

const toolIcons: Record<ToolBucket, typeof FileText> = {
	edit: FilePen,
	delete: Trash2,
	move: FileSymlink,
	execute: SquareTerminal,
	read: FileText,
	search: Search,
	fetch: Globe,
	browser: Globe,
	computer: Monitor,
};

function ToolIcon({ entry }: { entry: ChatEntry }) {
	const bucket = toolBucket(entry);
	const Icon = bucket ? toolIcons[bucket] : Wrench;
	return <Icon size={12} aria-hidden="true" />;
}

function toolLocationLabel(location: ToolLocation): string {
	const name = location.path.replaceAll("\\", "/").split("/").pop();
	const label = name || location.path;
	return location.line ? `${label}:${location.line}` : label;
}

function truncate(text: string, max: number): string {
	return text.length <= max ? text : `${text.substring(0, max)}...`;
}

function formatChars(n: number): string {
	if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M chars`;
	if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K chars`;
	return `${n} chars`;
}

function CopyTextButton({
	text,
	label = "Copy",
	className = "",
}: {
	text: string;
	label?: string;
	className?: string;
}) {
	const [copied, setCopied] = useState(false);
	const timer = useRef<number | null>(null);

	useEffect(
		() => () => {
			if (timer.current) window.clearTimeout(timer.current);
		},
		[],
	);

	const handleClick = (e: React.MouseEvent<HTMLButtonElement>) => {
		e.stopPropagation();
		navigator.clipboard
			.writeText(text)
			.then(() => {
				setCopied(true);
				if (timer.current) window.clearTimeout(timer.current);
				timer.current = window.setTimeout(() => setCopied(false), 1200);
			})
			.catch(() => {});
	};

	return (
		<button
			type="button"
			onClick={handleClick}
			className={`text-[10px] text-fg-dim hover:text-fg transition-colors cursor-pointer ${className}`}
		>
			{copied ? "Copied" : label}
		</button>
	);
}
