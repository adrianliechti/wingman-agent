import { lazy, Suspense } from "react";

const Editor = lazy(async () => {
	await import("../../monacoRuntime");
	return { default: (await import("../ReadOnlyDiff")).ReadOnlyDiff };
});

export function ReviewDiff({
	file,
}: {
	file: { path: string; before: string; after: string };
}) {
	return (
		<Suspense fallback={<p className="p-2 text-fg-dim">Loading diff…</p>}>
			<Editor
				path={file.path}
				original={file.before}
				modified={file.after}
				options={{
					renderSideBySide: false,
					fontSize: 13,
					lineHeight: 20,
					lineNumbersMinChars: 3,
					diffWordWrap: "on",
					hideUnchangedRegions: { enabled: true },
				}}
			/>
		</Suspense>
	);
}
