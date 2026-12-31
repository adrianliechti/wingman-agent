import {
	Archive,
	ArchiveRestore,
	Copy,
	Eye,
	EyeOff,
	GitFork,
	MessageSquare,
	MoreHorizontal,
	Pencil,
	Pin,
	PinOff,
	Trash2,
} from "lucide-react";
import { useState } from "react";
import { keepUnread, useFleet, useSessionPins } from "../hooks/useFleet";
import { useSessionAction } from "../hooks/useSessions";
import type { FleetChat, FleetSession } from "../state/fleet";
import { workspaceClient } from "../state/workspaceClient";
import {
	Dialog,
	dialogButtonClass,
	dialogPrimaryButtonClass,
	useToast,
} from "./ui/Feedback";
import {
	FloatingMenu,
	MenuItem,
	MenuSeparator,
	menuClass,
} from "./ui/Floating";

export type RenameTarget = Pick<FleetSession, "session" | "title">;
type Actions = {
	onOpen?: (id: string) => void;
	onRename?: (target: RenameTarget) => void;
	onDelete?: (id: string, title: string) => void;
	onFork?: (id: string) => void;
};

export function SessionActions({
	session,
	chat,
	reference,
	onClose,
	touch,
	onOpen,
	onRename,
	onDelete,
	onFork,
}: Actions & {
	session: FleetSession;
	chat: FleetChat;
	reference: Element | { x: number; y: number };
	onClose: () => void;
	touch?: boolean;
}) {
	const fork = chat.id !== session.id;
	const act = useSessionAction();
	const pins = useSessionPins();
	const pinned = pins.value.has(session.session);
	const toast = useToast();
	const canFork =
		workspaceClient().canFork(session.provider) &&
		chat.state !== "working" &&
		chat.state !== "needs-input";
	const copyId = async () => {
		try {
			await navigator.clipboard.writeText(fork ? chat.id : session.session);
			toast({
				title: fork ? "Copied fork ID" : "Copied session ID",
				tone: "success",
			});
		} catch {
			toast({ title: "Could not copy to the clipboard", tone: "error" });
		}
	};
	return (
		<FloatingMenu
			open
			onOpenChange={(open) => !open && onClose()}
			reference={reference}
			placement="bottom-start"
			label={`Actions for ${chat.title}`}
			className={`${menuClass} overflow-y-auto ${touch ? "z-[160]!" : ""}`}
		>
			{onOpen && (
				<MenuItem
					icon={<MessageSquare size={15} />}
					label={fork ? "Open fork" : "Open session"}
					onClick={() => {
						onClose();
						onOpen(chat.id);
					}}
				/>
			)}
			{onRename && !fork && (
				<>
					{(!session.archived || pinned) && (
						<MenuItem
							icon={pinned ? <PinOff size={15} /> : <Pin size={15} />}
							label={pinned ? "Unpin session" : "Pin session"}
							disabled={pins.isPending}
							onClick={() => {
								pins.save({ [session.session]: pinned ? null : true });
								onClose();
							}}
						/>
					)}
					<MenuItem
						icon={<Pencil size={15} />}
						label="Rename session"
						onClick={() => {
							onClose();
							onRename(session);
						}}
					/>
				</>
			)}
			<MenuItem
				icon={chat.unread ? <Eye size={15} /> : <EyeOff size={15} />}
				label={chat.unread ? "Mark as read" : "Mark as unread"}
				onClick={() => {
					onClose();
					if (!chat.unread) keepUnread(chat.id);
					void act((client) =>
						client.markRead(fork ? chat.id : session.session, chat.unread),
					);
				}}
			/>
			{onFork && canFork && (
				<MenuItem
					icon={<GitFork size={15} />}
					label="Fork chat"
					onClick={() => {
						onClose();
						onFork(chat.id);
					}}
				/>
			)}
			{onRename && (
				<MenuItem
					icon={<Copy size={15} />}
					label={fork ? "Copy fork ID" : "Copy session ID"}
					onClick={() => {
						void copyId();
						onClose();
					}}
				/>
			)}
			{(!fork || onDelete) && <MenuSeparator />}
			{!fork && (
				<MenuItem
					icon={
						session.archived ? (
							<ArchiveRestore size={15} />
						) : (
							<Archive size={15} />
						)
					}
					label={session.archived ? "Unarchive" : "Archive"}
					onClick={() => {
						onClose();
						void act((client) =>
							client.archive(session.session, !session.archived),
						);
					}}
				/>
			)}
			{onDelete && (
				<MenuItem
					icon={<Trash2 size={15} />}
					label={fork ? "Delete fork" : "Delete session"}
					danger
					onClick={() => {
						onClose();
						onDelete(chat.id, chat.title);
					}}
				/>
			)}
		</FloatingMenu>
	);
}

export function SessionTitleActions({
	id,
	...actions
}: { id: string } & Actions) {
	const { sessions } = useFleet();
	const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
	const session = sessions.find(
		(s) => s.id === id || s.forks.some((fork) => fork.id === id),
	);
	const chat =
		session?.id === id
			? session
			: session?.forks.find((fork) => fork.id === id);
	if (!session || !chat) return null;
	return (
		<>
			<button
				type="button"
				aria-label="Session actions"
				title="Session actions"
				aria-haspopup="menu"
				aria-expanded={!!anchor}
				className="toolbar-button shrink-0"
				onClick={(event) => setAnchor(anchor ? null : event.currentTarget)}
			>
				<MoreHorizontal size={17} />
			</button>
			{anchor && (
				<SessionActions
					session={session}
					chat={chat}
					reference={anchor}
					onClose={() => setAnchor(null)}
					{...actions}
				/>
			)}
		</>
	);
}

export function RenameSession({
	target,
	onClose,
}: {
	target: RenameTarget;
	onClose: () => void;
}) {
	const [title, setTitle] = useState(target.title);
	const [saving, setSaving] = useState(false);
	const act = useSessionAction();
	const name = title.trim();
	const disabled = saving || !name || name === target.title;
	return (
		<Dialog
			open
			title="Rename session"
			initialFocus="first"
			onClose={() => !saving && onClose()}
		>
			<form
				className="w-full"
				onSubmit={async (event) => {
					event.preventDefault();
					if (disabled) return;
					setSaving(true);
					if (
						await act(
							(client) => client.renameSession(target.session, name),
							"Could not rename session",
						)
					)
						onClose();
					else setSaving(false);
				}}
			>
				<input
					type="text"
					className="w-full rounded-lg border border-border-strong bg-bg-input px-3 py-2 text-sm"
					aria-label="Session name"
					value={title}
					onFocus={(event) => event.target.select()}
					onChange={(event) => setTitle(event.target.value)}
					disabled={saving}
				/>
				<div className="mt-4 flex justify-end gap-2">
					<button
						type="button"
						className={dialogButtonClass}
						disabled={saving}
						onClick={onClose}
					>
						Cancel
					</button>
					<button
						type="submit"
						className={dialogPrimaryButtonClass}
						disabled={disabled}
					>
						{saving ? "Renaming…" : "Rename"}
					</button>
				</div>
			</form>
		</Dialog>
	);
}
