import { useEffect, useRef } from "react";
import type { PendingPrompt } from "../../types/session";
import type { PromptReply } from "../../types/protocol";
import { QuestionCard } from "./QuestionCard";

export function PromptBar({
	prompt,
	onReply,
	available = true,
	voiceBackend,
}: {
	prompt: PendingPrompt;
	onReply: (reply: PromptReply) => void;
	available?: boolean;
	voiceBackend?: string;
}) {
	const root = useRef<HTMLFieldSetElement>(null);
	useEffect(() => {
		const previous = document.activeElement as HTMLElement | null;
		const element = root.current;
		const focus = (event: KeyboardEvent) => {
			if (
				!event.defaultPrevented &&
				!event.isComposing &&
				event.altKey &&
				!event.ctrlKey &&
				!event.metaKey &&
				(event.code === "KeyA" || event.key.toLowerCase() === "a") &&
				!document.querySelector('[aria-modal="true"]')
			) {
				event.preventDefault();
				element?.focus();
			}
		};
		window.addEventListener("keydown", focus);
		return () => {
			window.removeEventListener("keydown", focus);
			if (element?.contains(document.activeElement) && previous?.isConnected)
				previous.focus();
		};
	}, []);

	if (prompt.kind === "ask") {
		return (
			<QuestionCard
				ref={root}
				prompt={prompt}
				available={available}
				voiceBackend={voiceBackend}
				onReply={onReply}
			/>
		);
	}
	const approvals = (prompt.options ?? []).filter((o) => o.kind === "approve");
	const denials = (prompt.options ?? []).filter((o) => o.kind === "deny");

	return (
		<fieldset
			ref={root}
			disabled={!available}
			data-prompt
			role="group"
			aria-label="Approval required · Alt+A to focus"
			tabIndex={-1}
			onKeyDown={(event) => {
				if (
					!available ||
					event.altKey ||
					event.ctrlKey ||
					event.metaKey ||
					(event.target as Element).closest(
						"input, textarea, [contenteditable]",
					)
				)
					return;
				const key = event.key.toLowerCase();
				if (key !== "y" && key !== "n") return;
				event.preventDefault();
				event.stopPropagation();
				const option = (key === "y" ? approvals : denials)[0];
				onReply({
					action: key === "y" ? "accept" : "decline",
					...(option ? { option: option.id } : {}),
				});
			}}
			className="relative mb-2 min-w-0 rounded-lg border border-warning bg-bg-surface/60 flex flex-col focus-visible:outline-2 focus-visible:outline-warning"
		>
			<div className="min-h-0 max-h-[50vh] overflow-y-auto overscroll-contain wrap-anywhere">
				{prompt.message ? (
					<div className="px-3 pt-2 pb-1 flex items-start gap-2">
						<span className="text-warning font-mono text-[12px] leading-[1.7] shrink-0">
							?
						</span>
						<span className="text-fg font-mono text-[12px] leading-[1.7] whitespace-pre-wrap break-words">
							{prompt.message}
						</span>
					</div>
				) : null}
			</div>
			<div className="flex items-center justify-end gap-1 px-1.5 pb-1.5 pt-1">
				{(denials.length ? denials : [undefined]).map((option) => (
					<button
						key={option?.id ?? "deny"}
						type="button"
						className="px-3 h-7 flex items-center justify-center rounded text-[11px] text-fg-muted hover:text-fg hover:bg-bg-hover cursor-pointer transition-colors"
						onClick={() =>
							onReply({
								action: "decline",
								...(option ? { option: option.id } : {}),
							})
						}
					>
						{option?.label ?? "Deny"}
					</button>
				))}
				{(approvals.length ? approvals : [undefined]).map((option, index) => (
					<button
						key={option?.id ?? "approve"}
						type="button"
						className={`px-3 h-7 flex items-center justify-center rounded text-[11px] cursor-pointer transition-opacity ${
							index === 0
								? "text-bg bg-success hover:opacity-90"
								: "text-fg-muted hover:text-fg hover:bg-bg-hover"
						}`}
						title={
							index === 0
								? `${option?.label ?? "Approve"} (Y when approval has focus)`
								: undefined
						}
						onClick={() =>
							onReply({
								action: "accept",
								...(option ? { option: option.id } : {}),
							})
						}
					>
						{option?.label ?? "Approve"}
					</button>
				))}
			</div>
		</fieldset>
	);
}
