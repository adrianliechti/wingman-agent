import {
	Check,
	Copy,
	GitFork,
	List,
	Minus,
	Pencil,
	Pin,
	PinOff,
	Quote,
} from "lucide-react";
import {
	createContext,
	useContext,
	useEffect,
	useRef,
	useState,
	type ReactNode,
} from "react";
import { useSettings } from "../../hooks/useSettings";
import type { ChatEntry } from "../../types/session";
import { savedFields } from "../../utils/storedSettings";
import type { Turn } from "../chat/turns";
import { useToast } from "../ui/Feedback";
import { FloatingMenu, MenuItem, menuClass } from "../ui/Floating";

type Actions = {
	onFork?: (turnId: string) => void;
	onReuse: (text: string) => void;
};
const MessageContext = createContext<
	| (Actions & {
			chapters: Record<string, unknown>;
			toggle: (id: string) => void;
	  })
	| null
>(null);

export function DesktopMessages({
	chat,
	onFork,
	onReuse,
	turns,
	onJump,
	children,
}: Actions & {
	chat: string;
	turns: Turn[];
	onJump: (index: number) => void;
	children: ReactNode;
}) {
	const { value, save } = useSettings("sessionChapters", savedFields);
	const chapters = savedFields(value[chat]);
	const toggle = (id: string) =>
		save({ [chat]: { [id]: chapters[id] ? null : true } });
	return (
		<MessageContext value={{ onFork, onReuse, chapters, toggle }}>
			{children}
			{Object.keys(chapters).length > 0 && (
				<Chapters turns={turns} pinned={chapters} onJump={onJump} />
			)}
		</MessageContext>
	);
}

function Chapters({
	turns,
	pinned,
	onJump,
}: {
	turns: Turn[];
	pinned: Record<string, unknown>;
	onJump: (index: number) => void;
}) {
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const [open, setOpen] = useState<"hover" | "menu">();
	const timer = useRef<number>(undefined);
	useEffect(() => () => clearTimeout(timer.current), []);
	const enter = () => clearTimeout(timer.current);
	const leave = () => {
		if (open === "hover")
			timer.current = window.setTimeout(() => setOpen(undefined), 180);
	};
	const items = turns.flatMap(({ user }, index) => {
		if (!user?.inputId || pinned[user.inputId] !== true) return [];
		const label =
			user.content.trim().split("\n", 1)[0] ||
			user.files?.[0] ||
			`Turn ${index + 1}`;
		return [{ index, label }];
	});
	if (!items.length) return null;
	return (
		<>
			<button
				type="button"
				ref={setButton}
				data-chapter-button
				aria-label="Session chapters"
				title="Session chapters"
				aria-expanded={!!open}
				aria-haspopup="menu"
				className="toolbar-button absolute top-1 left-0.5 z-10 size-7! bg-bg/90"
				onClick={() => {
					enter();
					setOpen(open === "menu" ? undefined : "menu");
				}}
				onPointerEnter={(event) => {
					enter();
					if (event.pointerType === "mouse" && !open) setOpen("hover");
				}}
				onPointerLeave={leave}
			>
				<List size={16} />
			</button>
			{open && (
				<FloatingMenu
					key={open}
					open
					reference={button}
					placement="bottom-start"
					focusOnOpen={open === "menu"}
					label="Session chapters"
					onOpenChange={(next) => !next && setOpen(undefined)}
					className={`${menuClass} w-60`}
					maxHeight={360}
				>
					<div onPointerEnter={enter} onPointerLeave={leave}>
						{[{ index: 0, label: "Session start" }, ...items].map(
							({ index, label }, i) => (
								<MenuItem
									key={i === 0 ? "start" : index}
									icon={<Minus size={14} />}
									label={label}
									onClick={() => {
										setOpen(undefined);
										onJump(index);
									}}
								/>
							),
						)}
					</div>
				</FloatingMenu>
			)}
		</>
	);
}

const icon =
	"grid size-6 place-items-center rounded-md text-fg-dim transition-colors hover:bg-bg-hover hover:text-fg aria-pressed:text-info";

function CopyMessage({ text, label }: { text: string; label: string }) {
	const [copied, setCopied] = useState(false);
	const toast = useToast();
	useEffect(() => {
		if (!copied) return;
		const timer = window.setTimeout(() => setCopied(false), 1500);
		return () => clearTimeout(timer);
	}, [copied]);
	return (
		<button
			type="button"
			title={copied ? "Copied" : label}
			aria-label={label}
			className={icon}
			onClick={async () => {
				try {
					await navigator.clipboard.writeText(text);
					setCopied(true);
				} catch {
					toast({ title: "Could not copy to the clipboard", tone: "error" });
				}
			}}
		>
			{copied ? <Check size={14} /> : <Copy size={14} />}
		</button>
	);
}

export function PromptActions({ entry }: { entry: ChatEntry }) {
	const actions = useContext(MessageContext);
	if (!actions || !entry.content) return null;
	const date = entry.startedAt && new Date(entry.startedAt);
	return (
		<div className="absolute top-full right-0 flex h-9 select-none items-center gap-0.5 opacity-0 group-hover/prompt:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100">
			{date && Number.isFinite(date.getTime()) && (
				<time
					dateTime={entry.startedAt}
					className="mr-1 text-[11px] text-fg-dim"
					title={date.toLocaleString()}
				>
					{date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
				</time>
			)}
			<button
				type="button"
				title="Reuse prompt in composer"
				className={icon}
				onClick={() => actions.onReuse(entry.content)}
			>
				<Pencil size={14} />
			</button>
			<CopyMessage text={entry.content} label="Copy prompt" />
		</div>
	);
}

export function ReplyActions({ turn }: { turn: Turn }) {
	const actions = useContext(MessageContext);
	if (!actions) return null;
	const reply = turn.rows.findLast(
		(row) => row.type === "assistant" && row.content.trim(),
	);
	if (!reply || reply.type !== "assistant") return null;
	const id = turn.user?.inputId;
	const pinned = id && actions.chapters[id] === true;
	return (
		<div
			role="group"
			aria-label="Reply actions"
			className="-mt-3 mb-6 -ml-1 flex items-center gap-0.5 select-none"
		>
			<CopyMessage text={reply.content} label="Copy reply" />
			{id && actions.onFork && (
				<button
					type="button"
					className={icon}
					title="Fork from here"
					onClick={() => actions.onFork?.(id)}
				>
					<GitFork size={14} />
				</button>
			)}
			{id && (
				<button
					type="button"
					className={icon}
					title={pinned ? "Unpin chapter" : "Pin as chapter"}
					aria-pressed={!!pinned}
					onClick={() => actions.toggle(id)}
				>
					{pinned ? <PinOff size={14} /> : <Pin size={14} />}
				</button>
			)}
			<button
				type="button"
				className={icon}
				title="Quote reply in composer"
				onClick={() =>
					actions.onReuse(
						reply.content
							.split("\n")
							.map((line) => "> " + line)
							.join("\n") + "\n\n",
					)
				}
			>
				<Quote size={14} />
			</button>
		</div>
	);
}
