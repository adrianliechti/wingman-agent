// Models often send a stand-alone bold heading as the entire thought.
// Promote only a full title line. Inline emphasis belongs with its paragraph.
export function splitThought(text: string, streaming = false) {
	const content = text.trim();
	const end = content.indexOf("\n");
	const line = (end < 0 ? content : content.slice(0, end)).trimEnd();
	const bold = /^(\*\*|__)(.+)\1$/.exec(line);
	const title = (
		bold && !bold[2].includes(bold[1])
			? bold[2]
			: /^#{1,6}\s+(.+)$/.exec(line)?.[1]
	)?.trim();
	if (title) return { title, body: end < 0 ? "" : content.slice(end).trim() };
	// While the title streams, keep it on one row through the closing marker.
	if (streaming && end < 0) {
		const partial = /^\*\*([^*]+)\*?$/.exec(line);
		if (partial) return { title: partial[1], body: "" };
	}
	return { title: "", body: content };
}
