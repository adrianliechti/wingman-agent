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

export function lineLabel({ start, end }: LineTarget) {
	return start === end ? "Line " + start : "Lines " + start + "–" + end;
}

export function lineContext(target: LineTarget) {
	const { path, start, end, source, removed, text } = target;
	const location = path + ":" + start + (start === end ? "" : "-" + end);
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
