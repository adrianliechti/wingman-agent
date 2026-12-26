import { DiffEditor, type DiffEditorProps } from "@monaco-editor/react";
import { useColorScheme } from "../hooks/useColorScheme";
import { defineWingmanThemes, wingmanThemeName } from "../monacoThemes";

interface Props {
	path: string;
	original: string;
	modified: string;
	language?: string;
	options: DiffEditorProps["options"];
}

export function ReadOnlyDiff({
	path,
	original,
	modified,
	language,
	options,
}: Props) {
	const scheme = useColorScheme();
	// Monaco's initial layout clears the labels on its two inner editors.
	// Apply them after mount as well as on subsequent options updates.
	const readOnly = {
		readOnly: true,
		originalAriaLabel: "Original " + path,
		modifiedAriaLabel: "Modified " + path,
	};
	return (
		<DiffEditor
			height="100%"
			original={original}
			modified={modified}
			language={language}
			beforeMount={defineWingmanThemes}
			onMount={(editor) => editor.updateOptions(readOnly)}
			theme={wingmanThemeName(scheme)}
			options={{
				...readOnly,
				minimap: { enabled: false },
				scrollBeyondLastLine: false,
				...options,
			}}
		/>
	);
}
