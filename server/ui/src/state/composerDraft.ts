import type { MessageAttachment } from "@microsoft/agent-host-protocol";
import type { PendingImage } from "../components/chat/images.ts";
import type { NewWorktree } from "../api/worktrees.ts";

export type ComposerContent = {
	text: string;
	files: string[];
	images: PendingImage[];
	attachments?: MessageAttachment[];
	/** A new checkout is allocated on first send or voice conversation. */
	worktree?: NewWorktree;
	editingQueueId: string | null;
	previousDraft?: {
		text: string;
		files: string[];
		images: PendingImage[];
		attachments?: MessageAttachment[];
	};
};

export const hasComposerContent = (content: ComposerContent) =>
	!!(
		content.text ||
		content.worktree ||
		content.files.length ||
		content.images.length ||
		content.attachments?.length ||
		content.previousDraft?.text ||
		content.previousDraft?.files.length ||
		content.previousDraft?.images.length ||
		content.previousDraft?.attachments?.length
	);

type ComposerSnapshot = ComposerContent & {
	submitting: boolean;
	error: string | null;
};
const emptyContent = (): ComposerContent => ({
	text: "",
	files: [],
	images: [],
	editingQueueId: null,
});

/** A problem the user can fix in the current draft before delivery. */
export class DraftValidationError extends Error {}

// A tab owns its draft even while its chat panel is unmounted. Delivery state
// lives with the draft so navigation cannot resend it or lose a late receipt.
export class ComposerDraft {
	private value: ComposerSnapshot = {
		...emptyContent(),
		submitting: false,
		error: null,
	};
	private revision = 0;
	constructor(content?: ComposerContent) {
		if (content)
			this.value = {
				...structuredClone(content),
				submitting: false,
				error: null,
			};
	}
	private listeners = new Set<() => void>();
	readonly getSnapshot = () => this.value;
	readonly subscribe = (listener: () => void) => {
		this.listeners.add(listener);
		return () => {
			this.listeners.delete(listener);
		};
	};
	private publish(patch: Partial<ComposerSnapshot>) {
		this.value = { ...this.value, ...patch };
		if (!this.value.previousDraft) delete this.value.previousDraft;
		if (!this.value.attachments?.length) delete this.value.attachments;
		if (!this.value.worktree) delete this.value.worktree;
		for (const listener of this.listeners) listener();
	}
	readonly update = (patch: Partial<ComposerContent>) => {
		this.revision++;
		this.publish({ ...patch, error: null });
	};
	// Voice and commands from Search can start a worktree without submitting
	// this draft. Consuming that choice is a receipt, not an edit to the text.
	worktreeStarted(target: NewWorktree) {
		if (this.value.worktree === target) this.publish({ worktree: undefined });
	}
	beginQueueEdit(content: ComposerContent) {
		const { text, files, images, attachments, previousDraft } = this.value;
		this.update({
			...content,
			attachments: content.attachments,
			previousDraft: previousDraft ?? {
				text,
				files,
				images,
				...(attachments ? { attachments } : {}),
			},
		});
	}
	cancelQueueEdit() {
		this.update({
			attachments: undefined,
			...this.value.previousDraft,
			editingQueueId: null,
			previousDraft: undefined,
		});
	}
	dismissError() {
		this.publish({ error: null });
	}
	async submit(
		send: (content: ComposerContent) => boolean | Promise<boolean>,
	): Promise<boolean> {
		if (this.value.submitting) return false;
		const content = this.value;
		const revision = this.revision;
		this.publish({ submitting: true, error: null });
		let sent = false;
		let failure = "Message was not accepted. Your draft has been kept.";
		try {
			sent = await send(content);
		} catch (error) {
			if (error instanceof DraftValidationError) failure = error.message;
		}
		this.publish({
			...(sent && this.revision === revision
				? {
						...emptyContent(),
						attachments: undefined,
						worktree: undefined,
						...content.previousDraft,
						previousDraft: undefined,
					}
				: {}),
			submitting: false,
			error: sent ? null : failure,
		});
		return sent;
	}
}
