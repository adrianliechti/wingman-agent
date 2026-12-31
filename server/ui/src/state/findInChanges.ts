import { findInFile, type Occurrence } from "../utils/findInFile.ts";
import {
	hideWhitespaceChanges,
	reviewLines,
	type ReviewLine,
} from "./reviewLines.ts";

// Positive numbers refer to additions, negative numbers to deletions,
// and zero to the file name. These survive expanding unchanged lines.
export interface ReviewMatch {
	key: string;
	line: number;
	start: number;
	end: number;
}

function changedLine(row: ReviewLine) {
	if (row.kind === "add") return row.next;
	if (row.kind === "remove" && row.old) return -row.old;
}

export function searchReview(
	key: string,
	path: string,
	patch: string,
	query: string,
	hideWhitespace: boolean,
) {
	if (!query) return { matches: [], truncated: false };
	const rows = reviewLines(patch);
	const edits = [];
	for (const row of hideWhitespace ? hideWhitespaceChanges(rows) : rows) {
		if (row.kind === "add" || row.kind === "remove") edits.push(row);
	}
	const content = edits.map((row) => row.text).join("\n");
	const { hits, truncated } = findInFile(content, {
		query,
		regex: false,
		whole_word: false,
		case_sensitive: false,
	});
	const matches: ReviewMatch[] = [];
	const index = path.toLowerCase().indexOf(query.toLowerCase());
	if (index !== -1)
		matches.push({ key, line: 0, start: index, end: index + query.length });
	for (const hit of hits) {
		const line = changedLine(edits[hit.line - 1]);
		if (line) matches.push({ ...hit, line, key });
	}
	return { matches, truncated };
}

export function reviewHighlights(
	rows: ReviewLine[],
	hits: ReviewMatch[],
	active?: ReviewMatch,
) {
	const lines = new Map<number, number>();
	rows.forEach((row, index) => {
		const line = changedLine(row);
		if (line) lines.set(line, index + 1);
	});
	const matches = new Map<number, Occurrence[]>();
	let current: Occurrence | undefined;
	for (const hit of hits) {
		const line = lines.get(hit.line);
		if (!line) continue;
		const occurrence = { line, start: hit.start, end: hit.end };
		if (hit === active) current = occurrence;
		const entries = matches.get(line);
		if (entries) entries.push(occurrence);
		else matches.set(line, [occurrence]);
	}
	return { matches, current };
}
