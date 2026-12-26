import type {
	MessageAttachment,
	MessageAttachmentKind,
	SimpleMessageAttachment,
} from "@microsoft/agent-host-protocol";
import type { ReviewLine } from "./reviewLines.ts";

function markdownFenceFor(text: string): string {
	const fenceFor = (marker: "`" | "~") => {
		let longest = 0;
		let current = 0;
		for (const character of text) {
			if (character === marker) {
				current++;
				longest = Math.max(longest, current);
			} else {
				current = 0;
			}
		}
		return marker.repeat(Math.max(3, longest + 1));
	};
	const backticks = fenceFor("`");
	const tildes = fenceFor("~");
	return backticks.length <= tildes.length ? backticks : tildes;
}

export interface LineTarget {
	path: string;
	source?: string;
	start: number;
	end: number;
	removed: boolean;
	text: string;
}

// Line numbers in a diff belong to two different documents. A range can
// cross insertions or deletions, but must stay on the selected side.
export function lineTarget(
	path: string,
	source: string | undefined,
	row: (index: number) => ReviewLine,
	anchor: number,
	first = anchor,
	last = anchor,
): LineTarget | null {
	const current = row(anchor);
	if (current.kind === "gap" || current.kind === "note") return null;
	const removed = current.kind === "remove";
	const side = removed ? "old" : "next";
	const parts: string[] = [];
	let start = 0,
		end = 0;
	for (let i = first; i <= last; i++) {
		const line = row(i);
		if (line.kind === "gap") return null;
		const n = line[side];
		if (n === undefined) continue;
		if (!start) start = n;
		end = n;
		parts.push(line.text);
	}
	if (!start) return null;
	return { path, source, start, end, removed, text: parts.join("\n") };
}

// Folded context and live disk updates can shift or remove the displayed
// row. Preserve the selected snapshot and tell the user if it changed.
export function locateTarget(
	target: LineTarget,
	anchor: number,
	index: number,
	row: (index: number) => ReviewLine,
	count: number,
	rows?: ReviewLine[],
) {
	const side = target.removed ? "old" : "next";
	const locate = (n: number) =>
		rows
			? rows.findIndex((item) => item.kind !== "gap" && item[side] === n)
			: n <= count
				? n - 1
				: -1;
	const current = locate(anchor);
	const first = target.start === anchor ? current : locate(target.start);
	const last = target.end === anchor ? current : locate(target.end);
	const changed =
		current < 0 ||
		first < 0 ||
		last < 0 ||
		target.text !==
			lineTarget(target.path, target.source, row, current, first, last)?.text;
	return { index: current < 0 ? Math.min(index, count - 1) : current, changed };
}

export function lineLabel({ start, end }: Pick<LineTarget, "start" | "end">) {
	return start === end ? "Line " + start : "Lines " + start + "–" + end;
}

export function lineLocation({
	path,
	start,
	end,
}: Pick<LineTarget, "path" | "start" | "end">) {
	return path + ":" + start + (start === end ? "" : "-" + end);
}

export function lineContext(target: LineTarget) {
	const { source, removed, text } = target;
	const location = lineLocation(target);
	const info = [
		source,
		removed ? "removed lines, original version" : "",
	].filter(Boolean);
	const fence = markdownFenceFor(text);
	return (
		location +
		(info.length ? " (" + info.join(", ") + ")" : "") +
		"\n" +
		fence +
		"\n" +
		text +
		"\n" +
		fence
	);
}

export function lineMessage(
	target: LineTarget,
	message: string,
	suggestion: boolean,
) {
	const request = suggestion
		? "Apply this suggested change:\n" + message
		: message.trim();
	return request + "\n\n" + lineContext(target);
}

type LineKind = "Comment" | "Suggestion" | "Context";
export type LineCard = Omit<LineTarget, "text"> & {
	kind: LineKind;
	body: string;
	anchor: number;
	from: number;
	length: number;
};

// An AHP simple attachment survives a draft, a queued message and chat history.
// Keep the potentially large snapshot in one place, separate from composer text.
export function lineAttachment(
	target: LineTarget,
	anchor: number,
	kind: LineKind,
	message = "",
): SimpleMessageAttachment {
	const { text, ...position } = target;
	const modelRepresentation =
		kind === "Context"
			? lineContext(target)
			: lineMessage(target, message, kind === "Suggestion");
	const card: LineCard = {
		...position,
		anchor,
		kind,
		body:
			kind === "Context"
				? text.trim().slice(0, 120)
				: kind === "Comment"
					? message.trim()
					: message,
		// The final newline separates the selected text from its closing fence.
		from: modelRepresentation.lastIndexOf("\n") - text.length,
		length: text.length,
	};
	return {
		type: "simple" as MessageAttachmentKind.Simple,
		displayKind: "selection",
		label: lineLocation(target),
		modelRepresentation,
		_meta: { "wingman.line": card },
	};
}

// Other providers can send their own simple attachments with opaque metadata.
function lineMetadata(attachment: MessageAttachment) {
	if (
		attachment.type !== "simple" ||
		typeof attachment.modelRepresentation !== "string"
	)
		return;
	const card = attachment._meta?.["wingman.line"] as LineCard | undefined;
	if (
		!card ||
		!["Comment", "Suggestion", "Context"].includes(card.kind) ||
		typeof card.body !== "string" ||
		typeof card.path !== "string" ||
		(card.source !== undefined && typeof card.source !== "string") ||
		typeof card.removed !== "boolean" ||
		![card.start, card.end, card.anchor, card.from, card.length].every(
			Number.isSafeInteger,
		) ||
		card.start < 1 ||
		card.anchor < card.start ||
		card.anchor > card.end ||
		card.from < 0 ||
		card.length < 0 ||
		card.from + card.length > attachment.modelRepresentation.length
	)
		return;
	return card;
}

export function lineCard(attachment: MessageAttachment) {
	const card = lineMetadata(attachment);
	if (
		!card ||
		attachment.type !== "simple" ||
		attachment.modelRepresentation === undefined
	)
		return;
	return {
		...card,
		text: attachment.modelRepresentation.slice(
			card.from,
			card.from + card.length,
		),
	};
}

// A turn needs input even if every instruction is in a comment. A bare
// context selection still waits for the user's question.
export function linePrompt(attachments: MessageAttachment[] = []) {
	let first: LineCard | undefined;
	for (const attachment of attachments) {
		const card = lineMetadata(attachment);
		if (!card || card.kind === "Context") continue;
		if (first) return "See my attached code comments.";
		first = card;
	}
	return first
		? "See my " + first.kind.toLowerCase() + " on " + lineLocation(first) + "."
		: "";
}
