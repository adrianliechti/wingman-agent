import type { MessageAttachment } from "@microsoft/agent-host-protocol";
import { LineRequestContext, type Draft } from "../state/lineRequestContext";
import { LineForm } from "./LineForm";
import { Plus, X } from "lucide-react";
import { useContext, useState, useRef, type MouseEvent } from "react";
import {
	lineAttachment,
	lineCard,
	lineLabel,
	locateTarget,
	lineTarget,
	type LineTarget,
} from "../state/lineRequest";
import type { ReviewLine } from "../state/reviewLines";
import { FloatingMenu } from "./ui/Floating";
import { useToast } from "./ui/Feedback";

function rowOf(node: Node | null) {
	const element = node instanceof Element ? node : node?.parentElement;
	return element?.closest<HTMLElement>("[data-code-row]");
}

// Only use a range from this file. Adjacent comparisons can show the
// same path with a different set of line numbers.
function selectedRows(element: HTMLElement, index: number) {
	const selection = window.getSelection();
	if (!selection || selection.isCollapsed) return;
	const range = selection.getRangeAt(0);
	const start = rowOf(range.startContainer);
	const end = rowOf(range.endContainer);
	const root = element.closest("[data-code-rows]");
	if (!start || !end || !root?.contains(start) || !root.contains(end)) return;
	const first = Number(start.dataset.codeRow);
	const last = Number(end.dataset.codeRow);
	if (index < first || index > last) return;
	return { first, last, text: selection.toString() };
}

export function useLineRequest(
	path: string,
	source: string | undefined,
	row: (index: number) => ReviewLine,
	count: number,
	rows?: ReviewLine[],
) {
	const chat = useContext(LineRequestContext);
	const toast = useToast();
	const focusNextRef = useRef(false);
	const id = JSON.stringify([chat?.scope, source, path]);
	const active = chat?.drafts.get(id);
	function setDraft(draft: Draft | null) {
		chat?.setDrafts((current) => {
			const next = new Map(current);
			if (draft) next.set(id, draft);
			else next.delete(id);
			return next;
		});
	}
	const [menu, setMenu] = useState<{
		x: number;
		y: number;
		index: number;
		target: LineTarget;
		copy: string;
	} | null>(null);
	const position =
		active &&
		locateTarget(active.target, active.anchor, active.index, row, count, rows);
	function targetFor(element: HTMLElement, index: number) {
		const range = selectedRows(element, index);
		const target = lineTarget(
			path,
			source,
			row,
			index,
			range?.first,
			range?.last,
		);
		if (!target && range)
			toast({ title: "Expand the hidden lines before selecting this range." });
		return target;
	}
	function open(index: number, target: LineTarget, suggestion = false) {
		if (!chat) return;
		setMenu(null);
		if (active?.text.trim()) {
			toast({ title: "Finish or cancel the open comment first." });
			return;
		}
		const line = row(index);
		if (line.kind === "gap") return;
		focusNextRef.current = true;
		setDraft({
			target,
			index,
			suggestion,
			text: "",
			anchor: (target.removed ? line.old : line.next) ?? target.start,
		});
	}
	function contextMenu(event: MouseEvent<HTMLElement>, index: number) {
		if (!chat) return;
		const target = targetFor(event.currentTarget, index);
		if (!target) return;
		event.preventDefault();
		setMenu({
			x: event.clientX,
			y: event.clientY,
			index,
			target,
			copy: selectedRows(event.currentTarget, index)?.text ?? target.text,
		});
	}
	function attach(attachment: MessageAttachment) {
		if (!chat) return;
		const current = chat.composer.getSnapshot();
		if (current.submitting) {
			toast({ title: "Wait for the current message to finish sending." });
			return;
		}
		chat.composer.update({
			attachments: [...(current.attachments ?? []), attachment],
		});
		chat.showSession();
		return true;
	}
	function submit() {
		if (!active?.text.trim()) return;
		if (
			attach(
				lineAttachment(
					active.target,
					active.anchor,
					active.suggestion ? "Suggestion" : "Comment",
					active.text,
				),
			)
		)
			setDraft(null);
	}
	// Track the original side of a diff. A new version of the same line may
	// contain unrelated text, in which case the snapshot stays on the card.
	const added = new Map<number, React.ReactNode[]>();
	for (const attachment of chat?.attachments ?? []) {
		const card = lineCard(attachment);
		if (!card || card.path !== path || card.source !== source) continue;
		const located = locateTarget(card, card.anchor, 0, row, count, rows);
		if (located.changed) continue;
		const items = added.get(located.index) ?? [];
		items.push(
			<div
				key={items.length}
				data-line-added
				className="my-2 mr-3 ml-8 rounded-lg border border-border bg-bg px-3 py-2 font-sans text-[13px] text-fg"
			>
				<div className="flex items-center justify-between gap-2 text-xs text-fg-dim">
					{lineLabel(card)} · Added to prompt
					<button
						type="button"
						aria-label={
							"Remove " +
							card.kind.toLowerCase() +
							" on " +
							lineLabel(card).toLowerCase()
						}
						className="rounded p-1 hover:bg-bg-hover hover:text-fg"
						onClick={() => {
							if (chat)
								chat.composer.update({
									attachments: chat.composer
										.getSnapshot()
										.attachments?.filter((a) => a !== attachment),
								});
						}}
					>
						<X size={13} />
					</button>
				</div>
				<div className="max-h-32 overflow-auto whitespace-pre-wrap wrap-anywhere">
					{card.body || card.kind}
				</div>
			</div>,
		);
		added.set(located.index, items);
	}
	return {
		contextMenu,
		gutter(index: number, number: number) {
			if (!chat) return null;
			return (
				<button
					type="button"
					aria-label={"Add comment on line " + number}
					title="Add comment"
					className="line-add flex h-5 w-5 shrink-0 items-center justify-center self-start rounded-full bg-blue-500 text-white opacity-0 transition-opacity group-hover/line:opacity-100 focus-visible:opacity-100"
					onMouseDown={(event) => event.preventDefault()}
					onClick={(event) => {
						const target = targetFor(event.currentTarget, index);
						if (target) open(index, target);
					}}
				>
					<Plus size={14} strokeWidth={2.4} />
				</button>
			);
		},
		form(index: number) {
			if (!active || position?.index !== index) return added.get(index);
			return (
				<>
					{added.get(index)}
					<LineForm
						key={index}
						draft={active}
						focusNextRef={focusNextRef}
						changed={position.changed}
						onChange={(text) => setDraft({ ...active, text })}
						onCancel={() => setDraft(null)}
						onSend={submit}
					/>
				</>
			);
		},
		menu: menu && chat && (
			<FloatingMenu
				open
				reference={menu}
				label="Line actions"
				returnFocus={false}
				onOpenChange={(visible) => {
					if (!visible) setMenu(null);
				}}
				className="z-[150] min-w-44 rounded-lg border border-border bg-bg-elevated p-1 font-sans text-[13px] text-fg shadow-xl"
			>
				{["Attach as context", "Add comment", "Suggest change", "Copy"].map(
					(label) => (
						<button
							key={label}
							role="menuitem"
							type="button"
							className="block w-full rounded px-3 py-1.5 text-left hover:bg-bg-hover focus:bg-bg-hover"
							onClick={() => {
								setMenu(null);
								switch (label) {
									case "Attach as context":
										{
											const line = row(menu.index);
											if (line.kind !== "gap")
												attach(
													lineAttachment(
														menu.target,
														(menu.target.removed ? line.old : line.next) ??
															menu.target.start,
														"Context",
													),
												);
										}
										break;
									case "Copy":
										void navigator.clipboard.writeText(menu.copy).catch(() =>
											toast({
												title: "Could not copy selection",
												tone: "error",
											}),
										);
										break;
									default:
										open(menu.index, menu.target, label === "Suggest change");
								}
							}}
						>
							{label}
						</button>
					),
				)}
			</FloatingMenu>
		),
	};
}
