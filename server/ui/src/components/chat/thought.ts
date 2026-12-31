// Only promote a whole line. Inline emphasis and list markers belong to Markdown.
function heading(line: string): string | undefined {
	const hash = /^#{1,6}\s+(.+)$/.exec(line)?.[1];
	const text = hash ?? line;
	const emphasis = /^(\*{1,3}|_{1,3})(\S(?:.*\S)?)\1$/.exec(text);
	if (
		emphasis &&
		!emphasis[2].includes(emphasis[1]) &&
		!emphasis[2].startsWith(emphasis[1][0])
	)
		return emphasis[2];
	return hash;
}

// The latest heading says what the agent is thinking about now.
export function thoughtTitle(text: string): string | undefined {
	let title: string | undefined;
	let fence = "";
	for (const source of text.split("\n")) {
		const line = source.trim();
		const mark = /^(?:`{3,}|~{3,})/.exec(line)?.[0];
		if (fence) {
			// A shorter fence or one with an info string is part of the sample.
			if (mark === line && mark.startsWith(fence)) fence = "";
		} else if (mark) fence = mark;
		else title = heading(line) ?? title;
	}
	return title;
}
