import type { SessionView } from "./sessionStore.ts";

export function summarizeSession(view: SessionView) {
	return {
		id: view.id,
		status: view.status,
		phase: view.phase,
		error: view.error,
		synchronized: view.synchronized,
		fileDirectory: view.fileDirectory,
		usage: view.usage,
		hasConversation:
			view.entries.length > 0 ||
			view.pendingInputs.length > 0 ||
			view.prompts.length > 0,
		firstUser:
			view.entries.find((e) => e.type === "user" && e.content.trim())
				?.content ?? "",
		needsInput: view.prompts.length > 0,
		// A completion marker changes once per completed output, never per token.
		completed: view.phase === "idle" ? (view.entries.at(-1)?.id ?? "") : "",
	};
}
export type SessionSummary = ReturnType<typeof summarizeSession>;
