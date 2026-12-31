import { standalone } from "./designExport";
import { parentFolder, readAssets } from "./designFolder";
import { addToHead } from "./designSource";

// A desktop window can share an older host while other sessions are active.
// Its /preview returns the saved HTML and never asks for the annotated page.
// Render the same bundle as an HTML download in an opaque, offline sandbox.
export const offline = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline' data:; style-src 'unsafe-inline' data:; img-src data:; font-src data:; media-src data:; base-uri 'none'; form-action 'none'">`;

export async function embeddedPage(path: string, html: string) {
	const read = readAssets(parentFolder(path));
	const problems = new Set<string>();
	const page = await standalone(html, async (file, as) => {
		try {
			return await read(file, as);
		} catch {
			problems.add(file + " could not be loaded.");
			return as === "text" ? "" : "data:,";
		}
	});
	return { html: addToHead(page, offline), problems: [...problems] };
}
