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

// Keep indices in the original patch so comments still refer to the
// appropriate old or new line when a replacement occupies one visual row.
export type ReviewPair = { left?: number; right?: number } | { full: number };
export function pairReviewLines(rows: ReviewLine[]): ReviewPair[] {
	const result: ReviewPair[] = [];
	for (let i = 0; i < rows.length;) {
		const row = rows[i];
		if (row.kind === "context") result.push({ left: i, right: i++ });
		else if (row.kind === "gap" || row.kind === "note")
			result.push({ full: i++ });
		else {
			const old = i;
			while (rows[i]?.kind === "remove") i++;
			const next = i;
			while (rows[i]?.kind === "add") i++;
			const n = Math.max(next - old, i - next);
			for (let j = 0; j < n; j++)
				result.push({
					left: old + j < next ? old + j : undefined,
					right: next + j < i ? next + j : undefined,
				});
		}
	}
	return result;
}

// Equal lines separate runs of edits. Preserve unified order within each
// run (all deletions then all additions), including unequal replacements.
export function hideWhitespaceChanges(rows: ReviewLine[]): ReviewLine[] {
	const nonblank = rows.filter(
		(row) =>
			(row.kind !== "add" && row.kind !== "remove") || /\S/u.test(row.text),
	);
	const result: ReviewLine[] = [];
	const additions: ReviewLine[] = [];
	let changed = false;
	function flush() {
		for (const row of additions) result.push(row);
		additions.length = 0;
	}
	for (const pair of pairReviewLines(nonblank)) {
		if ("full" in pair || pair.left === pair.right) {
			flush();
			result.push(nonblank["full" in pair ? pair.full : pair.left!]);
			continue;
		}
		const left = pair.left === undefined ? undefined : nonblank[pair.left];
		const right = pair.right === undefined ? undefined : nonblank[pair.right];
		if (
			left?.kind === "remove" &&
			right?.kind === "add" &&
			left.text.replace(/\s+/gu, "") === right.text.replace(/\s+/gu, "")
		) {
			flush();
			result.push({
				kind: "context",
				old: left.old,
				next: right.next,
				text: right.text,
			});
			continue;
		}
		changed = true;
		if (left) result.push(left);
		if (right) additions.push(right);
	}
	flush();
	return changed ? result : [];
}
