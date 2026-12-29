/** An element's place in the HTML source. Its index is its `data-w` id. */
export interface SourceElement {
	tag: string;
	/** Offset of the start tag. */
	start: number;
	/** Offset after the start tag. */
	open: number;
	/** Offset of the end tag. */
	close: number;
	/** Offset after the end tag. */
	end: number;
	parent: number;
}

const voidTags = new Set(
	"area base br col embed hr img input link meta source track wbr".split(" "),
);
const rawTags = new Set(["script", "style", "textarea", "title"]);
const hiddenTags = new Set(
	"html head script style meta link title base template".split(" "),
);
// Start tags that end an open sibling whose end tag is optional.
const siblings: Record<string, string[]> = {
	li: ["li"],
	dt: ["dt", "dd"],
	dd: ["dt", "dd"],
	td: ["td", "th"],
	th: ["td", "th"],
	tr: ["td", "th", "tr"],
	option: ["option"],
};
const endsParagraph = new Set(
	"address article aside blockquote div dl fieldset figure footer form h1 h2 h3 h4 h5 h6 header hr main nav ol p pre section table ul".split(
		" ",
	),
);

function startTagEnd(html: string, from: number) {
	let quote = "";
	for (let i = from; i < html.length; i++) {
		const character = html[i];
		if (quote) {
			if (character === quote) quote = "";
		} else if (character === '"' || character === "'") quote = character;
		else if (character === ">") return i + 1;
	}
	return html.length;
}

export function parseElements(html: string): SourceElement[] {
	const elements: SourceElement[] = [];
	const stack: number[] = [];
	const pop = (close: number, end = close) => {
		const element = elements[stack.pop()!];
		element.close = close;
		element.end = end;
	};
	const top = () => elements[stack.at(-1) ?? -1]?.tag ?? "";
	let i = 0;
	while ((i = html.indexOf("<", i)) >= 0) {
		if (html.startsWith("<!--", i)) {
			const end = html.indexOf("-->", i + 4);
			i = end < 0 ? html.length : end + 3;
			continue;
		}
		const name = /^<(\/?)([a-z][^\s/>]*)/i.exec(html.slice(i, i + 80));
		if (!name) {
			i += 1;
			continue;
		}
		const tag = name[2].toLowerCase();
		const open = startTagEnd(html, i + name[0].length);
		if (name[1]) {
			const match = stack.findLastIndex((id) => elements[id].tag === tag);
			if (match >= 0) {
				while (stack.length > match + 1) pop(i);
				pop(i, open);
			}
			i = open;
			continue;
		}
		while (Object.hasOwn(siblings, tag) && siblings[tag].includes(top()))
			pop(i);
		if (endsParagraph.has(tag) && top() === "p") pop(i);
		elements.push({
			tag,
			start: i,
			open,
			close: open,
			end: open,
			parent: stack.at(-1) ?? -1,
		});
		i = open;
		if (voidTags.has(tag) || html[open - 2] === "/") continue;
		stack.push(elements.length - 1);
		if (rawTags.has(tag)) {
			const close = html.slice(open).search(new RegExp(`</${tag}[\\s/>]`, "i"));
			i = close < 0 ? html.length : open + close;
		}
	}
	while (stack.length) pop(html.length);
	return elements;
}

/** Adds the ids that link rendered elements to the source. */
export function annotate(html: string): string {
	let result = "";
	let from = 0;
	parseElements(html).forEach(({ tag, start }, id) => {
		if (hiddenTags.has(tag)) return;
		const at = start + 1 + tag.length;
		result += `${html.slice(from, at)} data-w="${id}"`;
		from = at;
	});
	return result + html.slice(from);
}

const splice = (text: string, start: number, end: number, insert: string) =>
	text.slice(0, start) + insert + text.slice(end);

const escapeText = (text: string) =>
	text.replaceAll("&", "&amp;").replaceAll("<", "&lt;");
export const escapeAttribute = (text: string) =>
	text.replaceAll("&", "&amp;").replaceAll('"', "&quot;");
const unescapeHTML = (text: string) =>
	text
		.replaceAll("&quot;", '"')
		.replaceAll("&apos;", "'")
		.replaceAll("&nbsp;", "\u00a0")
		.replaceAll("&middot;", "·")
		.replaceAll("&ndash;", "–")
		.replaceAll("&mdash;", "—")
		.replaceAll("&lt;", "<")
		.replaceAll("&gt;", ">")
		.replace(/&#(x[\da-f]+|\d+);/gi, (_, code: string) => {
			const n = /^x/i.test(code)
				? Number.parseInt(code.slice(1), 16)
				: Number(code);
			return n > 0 && n <= 0x10ffff && !(n >= 0xd800 && n <= 0xdfff)
				? String.fromCodePoint(n)
				: "\ufffd";
		})
		.replaceAll("&amp;", "&");

/** Finds an attribute in a start tag, skipping text inside other values. */
export function findAttribute(
	html: string,
	element: SourceElement,
	wanted: string,
) {
	const pattern = /([^\s"'<>/=]+)(?:\s*=\s*("[^"]*"|'[^']*'|[^\s"'>]+))?/g;
	pattern.lastIndex = element.start + 1 + element.tag.length;
	for (
		let match = pattern.exec(html);
		match && match.index < element.open;
		match = pattern.exec(html)
	) {
		if (match[1].toLowerCase() !== wanted) continue;
		const raw = match[2] ?? "";
		return {
			start: match.index,
			end: match.index + match[0].length,
			value: unescapeHTML(/^["']/.test(raw) ? raw.slice(1, -1) : raw),
		};
	}
}

function declarations(style: string): [string, string][] {
	// A semicolon inside quotes or url() does not end a declaration.
	const parts = style.match(/(?:"[^"]*"|'[^']*'|\([^)]*\)|[^;"'(])+/g) ?? [];
	return parts.flatMap((part): [string, string][] => {
		const colon = part.indexOf(":");
		return colon < 0
			? []
			: [[part.slice(0, colon).trim(), part.slice(colon + 1).trim()]];
	});
}

export interface Layer {
	id: number;
	tag: string;
	label: string;
	parent: number;
	depth: number;
	children: boolean;
}

/** The outline uses the same source ids as the artboard, so it can reach an
 * element even when a sibling obscures it. Treat an SVG as one graphic. */
export function layers(html: string): Layer[] {
	const elements = parseElements(html);
	const result = new Map<number, Layer>();
	const skip = new Set<number>();
	elements.forEach((element, id) => {
		const { tag, parent, open, close } = element;
		if (
			skip.has(parent) ||
			tag === "template" ||
			tag === "head" ||
			tag === "svg"
		)
			skip.add(id);
		if (
			skip.has(parent) ||
			hiddenTags.has(tag) ||
			tag === "body" ||
			tag === "br" ||
			tag === "wbr"
		)
			return;
		const attr = (key: string) =>
			findAttribute(html, element, key)?.value.trim();
		if (
			attr("hidden") !== undefined ||
			(tag === "input" && attr("type") === "hidden")
		) {
			skip.add(id);
			return;
		}
		const container = result.get(parent);
		if (container) container.children = true;
		const text = html
			.slice(open, Math.min(close, open + 120))
			.split("<", 1)[0]
			.trim();
		const label =
			attr("aria-label") ||
			attr("alt") ||
			unescapeHTML(text) ||
			attr("id") ||
			attr("class")?.split(/\s+/)[0] ||
			tag;
		result.set(id, {
			id,
			tag,
			label: label.replace(/\s+/g, " ").slice(0, 100),
			parent: container?.id ?? -1,
			depth: (container?.depth ?? -1) + 1,
			children: false,
		});
	});
	return [...result.values()];
}

export type StyleChange = Record<string, string | null>;

export function setStyle(
	html: string,
	element: SourceElement,
	change: StyleChange,
): string {
	const attribute = findAttribute(html, element, "style");
	const styles = new Map(declarations(attribute?.value ?? ""));
	for (const [name, value] of Object.entries(change)) {
		if (value === null) styles.delete(name);
		else styles.set(name, value);
	}
	const text = [...styles]
		.map(([name, value]) => `${name}: ${value}`)
		.join("; ");
	const next = text ? `style="${escapeAttribute(text)}"` : "";
	if (attribute) return splice(html, attribute.start, attribute.end, next);
	const at = element.start + 1 + element.tag.length;
	return next ? splice(html, at, at, ` ${next}`) : html;
}

/** Moves an element without taking it out of the page's layout. */
export function movedBy(
	style: Record<string, string>,
	dx: number,
	dy: number,
): StyleChange {
	const px = (value: string | undefined, delta: number) =>
		`${Math.round((Number.parseFloat(value ?? "") || 0) + delta)}px`;
	if (/^(absolute|fixed)$/.test(style.position))
		return { left: px(style.left, dx), top: px(style.top, dy) };
	const [x, y] = style.translate === "none" ? [] : style.translate.split(" ");
	return { translate: `${px(x, dx)} ${px(y, dy)}` };
}

/** Replaces what is inside an element and keeps the whitespace around it. */
export function setContent(
	html: string,
	element: SourceElement,
	markup: string,
) {
	const current = html.slice(element.open, element.close);
	const before = /^\s*/.exec(current)![0];
	const after = current.trim() ? /\s*$/.exec(current)![0] : "";
	// Browser serialization normalizes attributes, and scripts may have
	// changed them. A text edit should keep the source tags whenever the
	// inline structure is intact.
	if (current.includes("<") && markup.includes("<")) {
		const original = parseElements(current);
		const edited = parseElements(markup);
		if (
			edited.length === original.length &&
			edited.every(
				({ tag, parent }, i) =>
					tag === original[i].tag && parent === original[i].parent,
			)
		) {
			let result = "",
				from = 0;
			for (const [i, tag] of edited.entries()) {
				result +=
					markup.slice(from, tag.start) +
					current.slice(original[i].start, original[i].open);
				from = tag.open;
			}
			markup = result + markup.slice(from);
		}
	}
	return splice(
		html,
		element.open,
		element.close,
		before + markup.trim() + after,
	);
}

/** Element ids stay valid while this does. */
export const structure = (html: string) =>
	parseElements(html)
		.map(({ tag, parent }) => tag + parent)
		.join();

export function addToHead(html: string, markup: string) {
	const head = parseElements(html).find(({ tag }) => tag === "head");
	const at = head?.open ?? /^\s*<!doctype[^>]*>/i.exec(html)?.[0].length ?? 0;
	return splice(html, at, at, markup);
}

/** Adds markup as the last child of the body and returns its element id. */
export function insertElement(html: string, markup: string) {
	const body = parseElements(html).find(({ tag }) => tag === "body");
	const at = body?.close ?? html.length;
	const source = splice(html, at, at, `\t${markup}\n`);
	const id = parseElements(source).findIndex(({ start }) => start === at + 1);
	return { source, id };
}

export function removeElement(html: string, element: SourceElement) {
	const line = html.lastIndexOf("\n", element.start - 1);
	const start =
		line >= 0 && !html.slice(line, element.start).trim() ? line : element.start;
	return splice(html, start, element.end, "");
}

/** Keep the exact selection even when a whole page is on a single line.
 * Bound both dimensions of the excerpt sent to the chat. */
export function elementLines(
	html: string,
	{ start, end }: SourceElement,
	limit = 40,
) {
	const first = html.slice(0, start).split("\n").length;
	const lines = html
		.slice(start, Math.min(end, start + 4000))
		.split("\n", limit);
	return {
		start: first,
		end: first + lines.length - 1,
		text: lines.join("\n"),
	};
}

export interface ArtboardInfo {
	title: string;
	width: number;
	height: number;
	x?: number;
	y?: number;
}

/** An SVG title labels the drawing, and template contents aren't page metadata. */
function pageMetadata(html: string) {
	let meta: SourceElement | undefined, title: SourceElement | undefined;
	const elements = parseElements(html);
	for (const element of elements) {
		const parent = elements[element.parent]?.tag;
		if (parent && parent !== "head" && parent !== "html") continue;
		if (element.tag === "body") break;
		if (element.tag === "title") title ??= element;
		if (
			element.tag === "meta" &&
			findAttribute(html, element, "name")?.value.toLowerCase() === "artboard"
		)
			meta ??= element;
	}
	return { meta, title };
}

export const hasArtboard = (html: string) => !!pageMetadata(html).meta;

export function readArtboard(html: string, fallback: string): ArtboardInfo {
	const { meta, title } = pageMetadata(html);
	const content = meta && findAttribute(html, meta, "content")?.value;
	const values = new Map(
		(content ?? "").split(",").flatMap((part): [string, number][] => {
			const [name, value] = part.split("=");
			const number = Number(value);
			return value?.trim() && Number.isFinite(number)
				? [[name.trim(), number]]
				: [];
		}),
	);
	const size = (name: string, otherwise: number) => {
		const value = values.get(name) ?? 0;
		return value >= 40 && value <= 10_000 ? value : otherwise;
	};
	const name = title && html.slice(title.open, title.close).trim();
	return {
		title: name ? unescapeHTML(name) : fallback,
		width: size("width", 1440),
		height: size("height", 900),
		x: values.get("x"),
		y: values.get("y"),
	};
}

export function setArtboard(html: string, info: Omit<ArtboardInfo, "title">) {
	const content = (["width", "height", "x", "y"] as const)
		.flatMap((name) =>
			info[name] === undefined ? [] : [`${name}=${Math.round(info[name])}`],
		)
		.join(", ");
	const { meta } = pageMetadata(html);
	if (!meta)
		return addToHead(html, `\n<meta name="artboard" content="${content}">`);
	const attr = findAttribute(html, meta, "content");
	if (!attr) {
		const at = meta.start + 1 + meta.tag.length;
		return splice(html, at, at, ` content="${content}"`);
	}
	const extra = attr.value
		.split(",")
		.filter((part) => part.trim() && !/^\s*(width|height|x|y)\s*=/.test(part));
	const value = [content, ...extra.map((part) => part.trim())].join(", ");
	return splice(
		html,
		attr.start,
		attr.end,
		`content="${escapeAttribute(value)}"`,
	);
}

export function setTitle(html: string, title: string) {
	const { title: element } = pageMetadata(html);
	return element
		? setContent(html, element, escapeText(title))
		: addToHead(html, `\n\t<title>${escapeText(title)}</title>`);
}

/** A custom property the agent offers as a control. */
export type Tweak = { name: string; label: string; value: string } & (
	| { kind: "range"; min: number; max: number; step: number; unit: string }
	| { kind: "choice"; options: string[] }
	| { kind: "color" }
	| { kind: "text" }
);

const tweakPattern =
	/(--[\w-]+)(\s*:\s*)([^;{}]+?)\s*;[ \t]*\/\*\s*tweak:\s*([^*]+?)\s*\*\//g;

/** Reads `--radius: 12px; /* tweak: Corners, 0..32 *\/` declarations. */
export function readTweaks(css: string): Tweak[] {
	const tweaks = new Map<string, Tweak>();
	for (const [, name, , value, note] of css.matchAll(tweakPattern)) {
		if (tweaks.has(name)) continue;
		const comma = note.lastIndexOf(",");
		const spec = comma < 0 ? "" : note.slice(comma + 1).trim();
		const range = /^(-?[\d.]+)\s*\.\.\s*(-?[\d.]+)(?:\s+by\s+([\d.]+))?$/.exec(
			spec,
		);
		const number = /^-?[\d.]+(.*)$/.exec(value);
		const options = spec.split("|").map((option) => option.trim());
		const base = {
			name,
			value,
			label: range || options.length > 1 ? note.slice(0, comma).trim() : note,
		};
		if (range && number) {
			const [min, max] = [Number(range[1]), Number(range[2])];
			tweaks.set(name, {
				...base,
				kind: "range",
				min,
				max,
				step: Number(range[3]) || (max - min <= 4 ? 0.05 : 1),
				unit: number[1].trim(),
			});
		} else if (options.length > 1)
			tweaks.set(name, { ...base, kind: "choice", options });
		else if (/^(#|(rgb|hsl|hwb|lab|lch|oklab|oklch|color)a?\()/i.test(value))
			tweaks.set(name, { ...base, kind: "color" });
		else tweaks.set(name, { ...base, kind: "text" });
	}
	return [...tweaks.values()];
}

export function setTweak(css: string, name: string, value: string) {
	if (/[;{}]/.test(value)) return css;
	for (const match of css.matchAll(tweakPattern)) {
		if (match[1] !== name) continue;
		const start = match.index + match[1].length + match[2].length;
		return splice(css, start, start + match[3].length, value);
	}
	return css;
}

/** One printed page for each artboard. The pages run in their own origin. */
export function printable(
	pages: { html: string; width: number; height: number }[],
) {
	const sizes = pages.map(
		({ width, height }, index) =>
			`@page p${index} { size: ${width}px ${height}px; margin: 0 }`,
	);
	const sheets = pages.map(
		({ html, width, height }, index) =>
			`<iframe sandbox="allow-scripts" style="page: p${index}; width: ${width}px; height: ${height}px" srcdoc="${escapeAttribute(html)}"></iframe>`,
	);
	return `<!doctype html><style>${sizes.join(" ")} body { margin: 0 } iframe { display: block; border: 0; break-after: page } iframe:last-child { break-after: auto }</style>${sheets.join("")}`;
}
