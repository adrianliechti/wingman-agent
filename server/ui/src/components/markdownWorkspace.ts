import { createContext, useContext } from "react";
import { markdownFile, type MarkdownFile } from "../utils/markdownFiles";

export const MarkdownWorkspace = createContext<{
	root: string;
	sessionDirectory?: string;
	open: (file: MarkdownFile) => void;
} | null>(null);

// A chat resolves paths from the project root. A Markdown file starts in
// its own directory instead.
export const MarkdownDocumentPath = createContext("");

export function useMarkdownFile(url: string) {
	const workspace = useContext(MarkdownWorkspace);
	const documentPath = useContext(MarkdownDocumentPath);
	if (workspace?.sessionDirectory)
		url = url.replace(/^(file:\/\/)?\/data\/workspace\//, "/workspace/");
	return {
		sessionDirectory: workspace?.sessionDirectory,
		file: markdownFile(
			url,
			workspace?.root ?? "",
			documentPath,
			location.origin,
		),
		open: workspace?.open,
	};
}
