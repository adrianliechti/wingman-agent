import {
	addToHead,
	escapeAttribute,
	findAttribute,
	parseElements,
} from "./designSource.ts";
import { resolveDots } from "../utils/workspacePath.ts";

type ReadAsset = (path: string, as: "text" | "url") => Promise<string>;

// Resolve stylesheet dependencies beside the stylesheet. Keep remote URLs,
// data URLs, fragment links and paths outside the design out of file requests.
function localPath(reference: string, from = "") {
	let name: string;
	try {
		name = decodeURIComponent(reference.trim().split(/[?#]/, 1)[0]);
	} catch {
		return; // Malformed URL in the original page.
	}
	if (!name || /^(\/|[a-z][\w+.-]*:)|[\\\p{Cc}]/iu.test(name)) return;
	const directory = from.slice(0, from.lastIndexOf("/") + 1);
	const path = resolveDots(directory + name);
	if (!path || path.split("/").some((part) => part.startsWith("."))) return;
	return path;
}

async function replaceMatches(
	text: string,
	pattern: RegExp,
	replace: (match: RegExpMatchArray) => Promise<string>,
) {
	const matches = [...text.matchAll(pattern)];
	const values = await Promise.all(matches.map(replace));
	let index = 0;
	return text.replace(pattern, () => values[index++]);
}

/** Embed only the files this page uses. In particular a download must not
 * carry the other artboards' data, or notes kept in the same folder. */
export async function standalone(html: string, read: ReadAsset) {
	const data = new Map<string, string>();
	const script = async (code: string) => {
		// Skip examples in comments and strings before matching the literal
		// fetch calls used by the design skill. Never evaluate page code.
		const calls =
			/\/\/[^\r\n]*|\/\*[\s\S]*?\*\/|(["'\x60])(?:\\[\s\S]|(?!\1)[^\\])*\1|\bfetch\s*\(\s*(["'\x60])([^"'\x60\\\r\n]+)\2\s*(?=[,)])/g;
		for (const [, , , reference] of code.matchAll(calls)) {
			if (!reference || reference.includes("${")) continue;
			const path = localPath(reference);
			if (path && /\.(csv|tsv|json|txt|md)$/i.test(path))
				data.set(reference, await read(path, "text"));
		}
	};
	const asset = async (reference: string, from?: string) => {
		const path = localPath(reference, from);
		if (!path) return reference;
		return (await read(path, "url")) + (reference.match(/#.*$/)?.[0] ?? "");
	};
	const css = (text: string, parents: string[] = []): Promise<string> =>
		replaceMatches(
			text,
			/\/\*[\s\S]*?\*\/|(@import\s+)?(?:url\(\s*(?:"([^"]*)"|'([^']*)'|([^'")\s]+))\s*\)|"([^"]*)"|'([^']*)')/gi,
			async ([match, imported, double, single, bare, quoted, literal]) => {
				const reference = double ?? single ?? bare;
				const from = parents.at(-1);
				if (imported) {
					const path = localPath(reference ?? quoted ?? literal, from);
					if (!path) return match;
					const style = parents.includes(path)
						? ""
						: await css(await read(path, "text"), [...parents, path]);
					return (
						'@import url("data:text/css;charset=utf-8,' +
						encodeURIComponent(style) +
						'")'
					);
				}
				if (!reference) return match; // A comment or quoted string.
				const url = await asset(reference, from);
				return url === reference ? match : `url("${url}")`;
			},
		);

	const edits: { start: number; end: number; value: string }[] = [];
	await Promise.all(
		parseElements(html).map(async (element) => {
			const { tag, start, open, close, end } = element;
			const attr = (name: string) => findAttribute(html, element, name);
			if (tag === "link" && attr("rel")?.value.toLowerCase() === "stylesheet") {
				const path = localPath(attr("href")?.value ?? "");
				if (!path) return;
				const media = attr("media")?.value;
				const style = await css(await read(path, "text"), [path]);
				edits.push({
					start,
					end,
					value: `<style${media ? ' media="' + escapeAttribute(media) + '"' : ""}>\n${style.replaceAll("</", "<\\/")}\n</style>`,
				});
				return;
			}
			if (tag === "style") {
				edits.push({
					start: open,
					end: close,
					value: await css(html.slice(open, close)),
				});
				return;
			}
			const update = async (
				name: string,
				transform: (value: string) => Promise<string>,
			) => {
				const attribute = attr(name);
				if (!attribute) return;
				const value = await transform(attribute.value);
				if (value !== attribute.value)
					edits.push({
						...attribute,
						value: `${name}="${escapeAttribute(value)}"`,
					});
			};
			if (tag === "script") {
				const type = attr("type")?.value.trim();
				if (
					type &&
					!/^(module$|(?:text|application)\/(?:java|ecma)script(?:;|$))/i.test(
						type,
					)
				)
					return;
				if (!attr("src")) return script(html.slice(open, close));
				await update("src", async (reference) => {
					const path = localPath(reference);
					if (!path) return reference;
					const code = await read(path, "text");
					await script(code);
					// Keep defer/async execution in the browser's hands.
					return (
						"data:text/javascript;charset=utf-8," + encodeURIComponent(code)
					);
				});
				return;
			}
			await update("style", css);
			if (["img", "source", "input", "audio", "video", "track"].includes(tag))
				await update("src", asset);
			if (tag === "video") await update("poster", asset);
			if (tag === "image" || tag === "use") {
				await update("href", asset);
				await update("xlink:href", asset);
			}
			if (tag === "img" || tag === "source")
				await update("srcset", (value) =>
					replaceMatches(
						value,
						/(^|,)(\s*)(data:\S*[^,\s]|[^,\s]+)/gi,
						async ([, prefix, space, src]) =>
							prefix + space + (await asset(src)),
					),
				);
		}),
	);
	for (const { start, end, value } of edits.sort((a, b) => b.start - a.start))
		html = html.slice(0, start) + value + html.slice(end);
	if (!data.size) return html;
	const json = JSON.stringify([...data]).replaceAll("<", "\\u003c");
	return addToHead(
		html,
		`\n<script>{const files=new Map(${json}),load=window.fetch;window.fetch=(url,options)=>{const file=files.get(String(url));return file===undefined?load(url,options):Promise.resolve(new Response(file))}}</script>`,
	);
}
