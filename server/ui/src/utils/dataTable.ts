export const maxRows = 1_000;
export const maxColumns = 100;
const maxCell = 4096;
export const pageSize = 256;
export const blockSize = 64;

export interface TableData {
	columns: string[];
	rows: (string | null | undefined)[][];
	types?: string[];
	start?: number;
	rowCount?: number;
	columnCount?: number;
	truncated?: boolean;
	paged?: boolean;
	warning?: string;
}

export const separators = [
	[",", "Comma"],
	[";", "Semicolon"],
	["\t", "Tab"],
	["|", "Pipe"],
] as const;

// Read only the preview window. Count excess columns without retaining them,
// and never treat a newline or separator inside a quoted field as a boundary.
function records(
	text: string,
	separator: string,
	limit: number,
	partial: boolean,
) {
	const rows: string[][] = [];
	const widths: number[] = [];
	let row: string[] = [];
	let column = 0,
		start = 0,
		quoted = false,
		truncated = false;
	function field(end: number) {
		if (++column <= maxColumns) {
			let value = text.slice(start, end);
			if (value.startsWith('"')) {
				value = value
					.slice(1, value.endsWith('"') ? -1 : undefined)
					.replaceAll('""', '"');
			}
			if (value.length > maxCell) {
				value = value.slice(0, maxCell) + "…";
				truncated = true;
			}
			row.push(value);
		}
	}
	for (let i = 0; i <= text.length; i++) {
		const ch = text[i];
		if (i === text.length) {
			if (partial) break; // The range may end in the middle of a record.
			if (quoted)
				throw new Error("Unclosed quoted field in record " + (rows.length + 1));
		} else if (quoted) {
			if (ch === '"') {
				if (text[i + 1] === '"') i++;
				else quoted = false;
			}
			continue;
		} else if (ch === '"' && i === start) {
			quoted = true;
			continue;
		} else if (ch === separator) {
			field(i);
			start = i + 1;
			continue;
		} else if (ch !== "\n" && ch !== "\r") continue;
		if (i > start || column) {
			field(i);
			widths.push(column);
			rows.push(row);
			if (rows.length === limit) break;
			row = [];
			column = 0;
		}
		if (ch === "\r" && text[i + 1] === "\n") i++;
		start = i + 1;
	}
	return { rows, widths, truncated };
}

export function delimitedSource(text: string, format: "csv" | "tsv" | "psv") {
	text = text.replace(/^\uFEFF/, "");
	const directive = /^sep=([,;\t|])(?:\r\n?|\n)/i.exec(text);
	if (directive)
		return { text: text.slice(directive[0].length), separator: directive[1] };
	const fallback = format === "tsv" ? "\t" : format === "psv" ? "|" : ",";
	const sample = text.slice(0, 65536);
	let separator: string = fallback;
	let best = 0;
	// A consistent record width, including the header, is stronger evidence
	// than a large number of commas in prose or decimal numbers.
	for (const candidate of [fallback, ...separators.map(([key]) => key)]) {
		let widths: number[];
		try {
			widths = records(
				sample,
				candidate,
				32,
				text.length > sample.length,
			).widths;
		} catch {
			continue;
		}
		const counts = new Map<number, number>();
		for (const width of widths) {
			if (width > 1) counts.set(width, (counts.get(width) ?? 0) + 1);
		}
		for (const [width, count] of counts) {
			const score =
				(count * count) / widths.length + (widths[0] === width ? 1 : 0);
			if (score > best) {
				best = score;
				separator = candidate;
			}
		}
	}
	return { text, separator };
}

export function delimitedTable(
	text: string,
	separator: string,
	header: boolean,
	partial = false,
): TableData {
	const { rows, widths, truncated } = records(
		text,
		separator,
		maxRows + 2,
		partial,
	);
	const names = header ? rows.shift() : undefined;
	const columnCount = Math.max(0, ...widths);
	return {
		columns: Array.from(
			{ length: Math.min(maxColumns, columnCount) },
			(_, i) => names?.[i] || `Column ${i + 1}`,
		),
		rows: rows.slice(0, maxRows),
		columnCount,
		truncated: truncated || columnCount > maxColumns,
		paged: partial || rows.length > maxRows,
	};
}

export function jsonLines(text: string, partial = false) {
	const value: unknown[] = [];
	let line = 0;
	for (const match of text.matchAll(/[^\r\n]+|\r\n?|\n/g)) {
		const record = match[0];
		if (record[0] === "\r" || record === "\n") {
			line++;
			continue;
		}
		if (partial && match.index + record.length === text.length) break;
		if (!record.trim()) continue;
		if (value.length >= maxRows) return { value, truncated: true };
		try {
			value.push(JSON.parse(record));
		} catch (error) {
			throw new Error(
				`Invalid JSON on line ${line + 1}. ${(error as Error).message}`,
			);
		}
	}
	return { value, truncated: partial };
}

// Ignore JSONC comments and trailing commas, leaving quoted strings intact.
export function parseJSONC(text: string): unknown {
	const clean = text.replace(
		/"(?:[^"\\]|\\.)*"|\/\/[^\r\n]*|\/\*[\s\S]*?\*\//g,
		(token) => (token.startsWith("/") ? " " : token),
	);
	return JSON.parse(
		clean.replace(/"(?:[^"\\]|\\.)*"|,(?=\s*[}\]])/g, (token) =>
			token === "," ? "" : token,
		),
	);
}

function isRecord(value: unknown): value is Record<string, unknown> {
	return value !== null && typeof value === "object" && !Array.isArray(value);
}

export interface RecordLayout {
	kind: "value" | "array" | "object";
	columns: string[];
	truncated?: boolean;
}

export function recordLayout(value: unknown[]): RecordLayout {
	if (value.length === 0) return { kind: "value", columns: [] };
	if (value.every(isRecord)) {
		const keys = new Set<string>();
		for (const item of value) {
			for (const key of Object.keys(item)) {
				if (keys.size >= maxColumns && !keys.has(key))
					return { kind: "object", columns: [...keys], truncated: true };
				keys.add(key);
			}
		}
		if (keys.size) return { kind: "object", columns: [...keys] };
	}
	if (value.every(Array.isArray)) {
		const width = value.reduce((n, row) => Math.max(n, row.length), 0);
		if (width)
			return {
				kind: "array",
				columns: Array.from(
					{ length: Math.min(width, maxColumns) },
					(_, i) => `Column ${i + 1}`,
				),
				truncated: width > maxColumns,
			};
	}
	return { kind: "value", columns: ["Value"] };
}

export function recordTable(
	value: unknown[],
	layout = recordLayout(value),
): TableData {
	const { columns, kind } = layout;
	let truncated = layout.truncated;
	function cell(item: unknown) {
		if (item === null || item === undefined) return item;
		const str = typeof item === "string" ? item : JSON.stringify(item);
		if (str.length <= maxCell) return str;
		truncated = true;
		return str.slice(0, maxCell) + "…";
	}
	const rows = value.map((item) => {
		if (kind === "object" && isRecord(item))
			return columns.map((key) =>
				cell(Object.hasOwn(item, key) ? item[key] : undefined),
			);
		if (kind === "array" && Array.isArray(item))
			return item.slice(0, maxColumns).map(cell);
		return [cell(item)];
	});
	return { columns, rows, truncated };
}
