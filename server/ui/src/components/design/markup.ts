const outline = (markup: string) => {
	const { content } = Object.assign(document.createElement("template"), {
		innerHTML: markup,
	});
	const tags = Array.from(
		content.querySelectorAll("*"),
		({ localName }) => localName,
	);
	return JSON.stringify([
		content.textContent.replace(/\s+/g, " ").trim(),
		...tags,
	]);
};

/** False when a script wrote what is on screen, so that editing it is futile. */
export const sameMarkup = (source: string, rendered: string) =>
	outline(source) === outline(rendered);

export async function imageSize(file: File) {
	const url = URL.createObjectURL(file);
	try {
		const image = new Image();
		image.src = url;
		await image.decode();
		return { width: image.naturalWidth, height: image.naturalHeight };
	} finally {
		URL.revokeObjectURL(url);
	}
}
