import type { WorkspaceSearchMatch } from "../api/search";

// Keep the hit in view even when its leading context is wider than the panel.
export function SearchSnippet({ match }: { match: WorkspaceSearchMatch }) {
	return (
		<span className="flex min-w-0 whitespace-pre font-mono">
			<span className="max-w-1/3 overflow-hidden text-ellipsis" dir="rtl">
				<bdi>{match.before.trimStart()}</bdi>
			</span>
			<mark className="max-w-full shrink-0 overflow-hidden text-ellipsis rounded-sm bg-warning/30 text-fg">
				{match.text}
			</mark>
			<span className="flex-1 overflow-hidden text-ellipsis">
				{match.after.trimEnd()}
			</span>
		</span>
	);
}
