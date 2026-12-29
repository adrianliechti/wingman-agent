import { createContext, useContext } from "react";
import { workspaceURL } from "../api/http";
import { chatPath } from "../state/workspaceClient";
import { markdownFile, type MarkdownFile } from "../utils/markdownFiles";

export const MarkdownWorkspace = createContext<{
	root: string;
	chat?: string;
	sessionDirectory?: string;
	open: (file: MarkdownFile) => void;
} | null>(null);

// A chat resolves paths from the project root. A Markdown file starts in
// its own directory instead.
export const MarkdownDocumentPath = createContext("");
export const MarkdownReply = createContext("");

export function useMarkdownFile(url: string) {
	const workspace = useContext(MarkdownWorkspace);
	const documentPath = useContext(MarkdownDocumentPath);
	const entry = useContext(MarkdownReply);
	if (workspace?.sessionDirectory)
		url = url.replace(/^(file:\/\/)?\/data\/workspace\//, "/workspace/");
	const file = markdownFile(
		url,
		workspace?.root ?? "",
		documentPath,
		location.origin,
	);
	// Only assistant replies have this fallback. Send the original destination
	// so the host can check it against the entry before opening a temp image.
	let chatImage: string | undefined;
	if (
		file === null &&
		workspace?.chat &&
		entry &&
		!documentPath &&
		/^(?:file:\/|\/(?!\/)|[a-z]:[\\/]).*\.(?:png|jpe?g|gif|webp)(?:[?#].*)?$/i.test(
			url,
		)
	) {
		const params = new URLSearchParams({ entry, src: url });
		chatImage = workspaceURL(chatPath(workspace.chat) + "/image?" + params);
	}
	return {
		sessionDirectory: workspace?.sessionDirectory,
		file,
		chatImage,
		open: workspace?.open,
	};
}
