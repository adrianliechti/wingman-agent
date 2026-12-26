import type { FileSearch } from "../api/search";

export interface Occurrence {
	line: number;
	start: number;
	end: number;
}
export interface FindResult {
	hits: Occurrence[];
	error?: string;
	truncated?: boolean;
}

// Match one line at a time. Columns, like the workspace search API, count
// UTF-16 code units. Bound the number of highlights on very repetitive files.
export function findInFile(content: string, find: FileSearch): FindResult {
	const hits: Occurrence[] = [];
	if (!find.query) return { hits };
	const source = find.regex
		? find.query
		: find.query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
	let pattern: RegExp;
	try {
		pattern = new RegExp(source, find.case_sensitive ? "gu" : "giu");
	} catch {
		return { hits, error: "Invalid regular expression" };
	}
	const word = /[\p{L}\p{Nd}_]/u;
	const wordAt = (text: string, column: number) => {
		const code = text.codePointAt(column);
		return code !== undefined && word.test(String.fromCodePoint(code));
	};
	const lines = content.split("\n");
	for (const [i, text] of lines.entries()) {
		for (const match of text.matchAll(pattern)) {
			const start = match.index;
			const end = start + match[0].length;
			if (find.whole_word) {
				// A Unicode letter may occupy two UTF-16 columns.
				const previous =
					start - (/[\uDC00-\uDFFF]/.test(text.charAt(start - 1)) ? 2 : 1);
				if (wordAt(text, previous) || wordAt(text, end)) continue;
			}
			if (hits.length === 20000) return { hits, truncated: true };
			hits.push({ line: i + 1, start, end });
		}
	}
	return { hits };
}
