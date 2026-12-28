import { createContext, useContext } from "react";
import { markdownFile, type MarkdownFile } from "../utils/markdownFiles";

export const MarkdownWorkspace = createContext<{
	root: string;
	open: (file: MarkdownFile) => void;
} | null>(null);

// A chat resolves paths from the project root. A Markdown file starts in
// its own directory instead.
export const MarkdownDocumentPath = createContext("");

export function useMarkdownFile(url: string) {
	const workspace = useContext(MarkdownWorkspace);
	const documentPath = useContext(MarkdownDocumentPath);
	return {
		file: markdownFile(
			url,
			workspace?.root ?? "",
			documentPath,
			location.origin,
		),
		open: workspace?.open,
	};
}
