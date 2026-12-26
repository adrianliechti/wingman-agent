import { SingleDiff } from "../ChangeDiff";
export function ReviewDiff({
	file,
}: {
	file: { path: string; before: string; after: string };
}) {
	return (
		<SingleDiff
			file={{
				path: file.path,
				original: file.before,
				modified: file.after,
				patch: "",
				status: "modified",
			}}
			source="worktree comparison"
		/>
	);
}
