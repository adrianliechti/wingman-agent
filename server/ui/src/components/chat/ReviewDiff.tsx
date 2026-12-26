import { lazy, Suspense } from "react";

const Editor = lazy(async () => {
	await import("../../monacoRuntime");
	return { default: (await import("./TurnReviewDiff")).TurnReviewDiff };
});

export function ReviewDiff({
	file,
}: {
	file: { before: string; after: string };
}) {
	return (
		<Suspense fallback={<p className="p-2 text-fg-dim">Loading diff…</p>}>
			<Editor file={file} />
		</Suspense>
	);
}
