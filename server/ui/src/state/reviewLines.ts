// A hunk carries both line numbers even when the omitted context has
// different offsets on each side. Store a single marker for each gap.
export type ReviewLine =
	| {
			kind: "add" | "remove" | "context" | "note";
			old?: number;
			next?: number;
			text: string;
	  }
	| { kind: "gap"; old: number; next: number; count: number };

export function reviewLines(patch: string, original = ""): ReviewLine[] {
	const rows: ReviewLine[] = [];
	let old = 1,
		next = 1;
	let inHunk = false;
	const gap = (count: number) => {
		if (count > 0) rows.push({ kind: "gap", old, next, count });
	};
	for (const line of patch.split("\n")) {
		if (line.startsWith("@@")) {
			const header = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(line);
			if (!header) continue;
			// A zero-length range names the line before the insertion point.
			const start = Number(header[1]) + (header[2] === "0" ? 1 : 0);
			gap(start - old);
			old = start;
			next = Number(header[3]) + (header[4] === "0" ? 1 : 0);
			inHunk = true;
		} else if (inHunk && line) {
			const text = line.slice(1).replace(/\r$/, "");
			switch (line[0]) {
				case "+":
					rows.push({ kind: "add", next: next++, text });
					break;
				case "-":
					rows.push({ kind: "remove", old: old++, text });
					break;
				case " ":
					rows.push({ kind: "context", old: old++, next: next++, text });
					break;
				case "\\":
					rows.push({ kind: "note", text: text.trim() });
					break;
			}
		}
	}
	if (inHunk && original) {
		let count = original.endsWith("\n") ? 0 : 1;
		for (
			let i = original.indexOf("\n");
			i >= 0;
			i = original.indexOf("\n", i + 1)
		)
			count++;
		gap(count - old + 1);
	}
	return rows;
}
