import { Check, Copy, GitFork, Pencil, Quote } from "lucide-react";
import {
	createContext,
	useContext,
	useEffect,
	useState,
	type ReactNode,
} from "react";
import type { ChatEntry } from "../../types/session";
import type { Turn } from "../chat/turns";
import { useToast } from "../ui/Feedback";

type Actions = {
	onFork?: (turnId: string) => void;
	onReuse: (text: string) => void;
};
const MessageContext = createContext<Actions | null>(null);

export function DesktopMessages({
	children,
	onFork,
	onReuse,
}: Actions & { children: ReactNode }) {
	return (
		<MessageContext value={{ onFork, onReuse }}>{children}</MessageContext>
	);
}

const icon =
	"grid size-6 place-items-center rounded-md text-fg-dim transition-colors hover:bg-bg-hover hover:text-fg";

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
