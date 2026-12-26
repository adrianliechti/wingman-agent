import { useQuery } from "@tanstack/react-query";
import { File, MessageSquare, Paperclip } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { fileQueries } from "../api/files";
import { useDebouncedValue } from "../hooks/useDebouncedValue";
import { useFleet } from "../hooks/useFleet";
import { type ChatHit, contextChats, relativeTime } from "../state/fleet";
import { FloatingSurface } from "./ui/Floating";

interface Props {
	anchor: Element | null;
	/** The chat the context is for, which is not offered itself. */
	chat?: string;
	onSelect: (path: string) => void;
	onSelectChat: (chat: ChatHit) => void;
	onClose: () => void;
	onUpload: () => void;
}

const MAX_CHATS = 5;

export function FilePicker({
	anchor,
	chat,
	onSelect,
	onSelectChat,
	onClose,
	onUpload,
}: Props) {
	const [query, setQuery] = useState("");
	const [active, setActive] = useState(0);
	const inputRef = useRef<HTMLInputElement>(null);
	const debouncedQuery = useDebouncedValue(query, 80);
	const search = useQuery(fileQueries.search(debouncedQuery));
	const files = debouncedQuery === query ? (search.data ?? []) : [];
	const { sessions } = useFleet();
	const chats = contextChats(sessions, chat, query, MAX_CHATS);
	const hits = [
		...files.map((file) => ({
			key: file.path,
			name: file.name,
			detail: file.path
				.slice(0, file.path.length - file.name.length)
				.replace(/\/$/, ""),
			select: () => onSelect(file.path),
		})),
		...chats.map((hit) => ({
			key: hit.id,
			name: hit.title,
			detail: relativeTime(hit.modifiedAt),
			select: () => onSelectChat(hit),
		})),
	];

	useEffect(() => {
		inputRef.current?.focus();
	}, []);

	const onKey = (e: React.KeyboardEvent) => {
		if (e.nativeEvent.isComposing) return;
		if (e.key === "Escape") {
			e.preventDefault();
			onClose();
		} else if (e.key === "ArrowDown") {
			e.preventDefault();
			setActive((a) => Math.max(0, Math.min(a + 1, hits.length - 1)));
		} else if (e.key === "ArrowUp") {
			e.preventDefault();
			setActive((a) => Math.max(a - 1, 0));
		} else if (e.key === "Enter") {
			e.preventDefault();
			hits[active]?.select();
		}
	};

	return (
		<FloatingSurface
			open
			onOpenChange={(open) => !open && onClose()}
			reference={anchor}
			placement="top-start"
			role="dialog"
			label="Find a file or chat"
			focusOnOpen
			className="z-[100] w-[360px] bg-bg-elevated/95 backdrop-blur-sm border border-border rounded-md shadow-xl overflow-hidden"
		>
			<div className="flex items-center gap-2 border-b border-border-subtle py-1.5 pr-1.5 pl-3">
				<input
					ref={inputRef}
					autoCapitalize="none"
					autoComplete="off"
					autoCorrect="off"
					spellCheck={false}
					type="text"
					value={query}
					onChange={(e) => {
						setQuery(e.target.value);
						setActive(0);
					}}
					onKeyDown={onKey}
					placeholder="Search files and chats…"
					className="min-w-0 flex-1 bg-transparent text-fg text-[12px] outline-none placeholder:text-fg-dim"
				/>
				<button
					type="button"
					onClick={onUpload}
					className="flex h-6 w-6 shrink-0 cursor-pointer items-center justify-center rounded text-fg-dim transition-colors hover:bg-bg-hover hover:text-fg"
					title="Attach image from your computer"
					aria-label="Attach image from your computer"
				>
					<Paperclip size={13} />
				</button>
			</div>
			<div className="max-h-[280px] overflow-y-auto py-1">
				{hits.length === 0 ? (
					<div className="px-3 py-4 text-[11px] text-fg-dim text-center">
						No files or chats
					</div>
				) : (
					hits.map((h, i) => {
						const isActive = i === active;
						const isChat = i >= files.length;
						const Icon = isChat ? MessageSquare : File;
						return (
							<button
								type="button"
								key={h.key}
								onClick={h.select}
								onMouseEnter={() => setActive(i)}
								className={`w-full flex items-center gap-2 px-3 py-1.5 text-left cursor-pointer transition-colors ${
									isChat && i === files.length && i > 0
										? "border-t border-border-subtle "
										: ""
								}${
									isActive
										? "bg-bg-active text-fg"
										: "text-fg-muted hover:bg-bg-hover"
								}`}
							>
								<Icon size={12} className="text-fg-dim shrink-0" />
								<span
									className={`truncate text-[12px] ${isChat ? "" : "font-mono"}`}
								>
									{h.name}
								</span>
								{h.detail && (
									<span
										className={`ml-auto text-fg-dim font-mono text-[10.5px] ${isChat ? "shrink-0" : "truncate"}`}
									>
										{h.detail}
									</span>
								)}
							</button>
						);
					})
				)}
			</div>
		</FloatingSurface>
	);
}
