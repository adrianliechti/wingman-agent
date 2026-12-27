// Only promote a whole line. Inline emphasis and list markers belong to Markdown.
function heading(line: string, streaming: boolean): string | undefined {
	const hash = /^#{1,6}\s+(.+)$/.exec(line)?.[1];
	const text = hash ?? line;
	const emphasis = /^(\*{1,3}|_{1,3})(\S(?:.*\S)?)\1$/.exec(text);
	if (
		emphasis &&
		!emphasis[2].includes(emphasis[1]) &&
		!emphasis[2].startsWith(emphasis[1][0])
	)
		return emphasis[2];
	if (hash) return hash;
	if (streaming) return /^\*{1,2}([^*\s][^*]*)\*?$/.exec(text)?.[1];
}

// A sequence of status headings is common during a single thought. Show the
// current one in the summary and keep the earlier steps behind the disclosure.
export function splitThought(
	text: string,
	streaming = false,
): {
	title: string;
	body: string;
	earlier?: string[];
} {
	const content = text.trim();
	const end = content.indexOf("\n");
	const first = (end < 0 ? content : content.slice(0, end)).trimEnd();
	const title = heading(first, streaming && end < 0);
	if (!title) return { title: "", body: content };
	if (end < 0) return { title, body: "" };
	const body = content.slice(end).trim();
	const titles = [title];
	const lines = body.split("\n");
	for (const [index, line] of lines.entries()) {
		if (!line.trim()) continue;
		const next = heading(line.trim(), streaming && index === lines.length - 1);
		if (!next) return { title, body };
		if (titles.at(-1) !== next) titles.push(next);
	}
	return titles.length === 1
		? { title, body: "" }
		: { title: titles.pop()!, body: "", earlier: titles };
}
