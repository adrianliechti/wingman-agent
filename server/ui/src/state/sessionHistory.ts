import type { SessionTarget } from "../mainLayout.ts";

export type SessionVisit = {
	project: string;
	session: SessionTarget;
};

function sameSession(a: SessionVisit, b: SessionVisit) {
	return (
		a.project === b.project &&
		(a.session.id === b.session.id ||
			(!!a.session.sessionId && a.session.sessionId === b.session.sessionId))
	);
}

// A project switch remounts App, but the window keeps its history. Entries
// identify composers and chats only. Draft contents stay with ComposerDrafts.
export class SessionHistory {
	private past: SessionVisit[] = [];
	private future: SessionVisit[] = [];
	private current?: SessionVisit;
	private emptyDraft = false;
	private listeners = new Set<() => void>();
	private snapshot: { back?: SessionVisit; forward?: SessionVisit } = {};

	readonly subscribe = (notify: () => void) => {
		this.listeners.add(notify);
		return () => {
			this.listeners.delete(notify);
		};
	};
	readonly getSnapshot = () => this.snapshot;

	private publish() {
		// Removing an intervening chat or discarding a blank draft can
		// leave two visits to the same session next to one another.
		for (const stack of [this.past, this.future]) {
			while (
				this.current &&
				stack.length &&
				sameSession(this.current, stack.at(-1)!)
			)
				stack.pop();
		}
		const back = this.past.at(-1);
		const forward = this.future.at(-1);
		if (back === this.snapshot.back && forward === this.snapshot.forward)
			return;
		this.snapshot = { back, forward };
		for (const notify of this.listeners) notify();
	}

	visit(project: string, session: SessionTarget, hasDraft: boolean) {
		const visit = { project, session };
		if (this.current && !sameSession(this.current, visit)) {
			// Skip untouched composers, including the one at startup.
			if (!this.emptyDraft) this.past.push(this.current);
			this.future = [];
		}
		this.current = visit;
		this.emptyDraft = !session.sessionId && !hasDraft;
		this.publish();
	}

	// Called at the point a navigation succeeds, before the new composer
	// mounts. A cancelled or failed load leaves both stacks untouched.
	moveTo(target: SessionVisit, resolvedId = target.session.sessionId) {
		const back = target === this.past.at(-1);
		if (!this.current || (!back && target !== this.future.at(-1))) return;
		(back ? this.past : this.future).pop();
		(back ? this.future : this.past).push(this.current);
		// The host may have migrated the chat to a different URI.
		this.current =
			resolvedId && resolvedId !== target.session.sessionId
				? { ...target, session: { ...target.session, sessionId: resolvedId } }
				: target;
		this.publish();
	}

	draftFor(project: string) {
		if (this.current?.project === project && !this.current.session.sessionId)
			return this.current.session;
	}

	// An agent can allocate a chat after the user already left its draft.
	attach(project: string, draft: SessionTarget, id: string) {
		const attach = (visit: SessionVisit) => {
			const { session } = visit;
			if (
				visit.project === project &&
				session.id === draft.id &&
				session.backendId === draft.backendId &&
				!session.sessionId
			)
				return { project, session: { ...session, sessionId: id } };
			return visit;
		};
		this.past = this.past.map(attach);
		this.future = this.future.map(attach);
		this.publish();
	}

	forget(project: string, ids?: string[]) {
		const keep = (visit: SessionVisit) =>
			visit.project !== project ||
			(ids !== undefined && !ids.includes(visit.session.sessionId ?? ""));
		if (this.current && !keep(this.current)) this.current = undefined;
		this.past = this.past.filter(keep);
		this.future = this.future.filter(keep);
		this.publish();
	}
}

export const sessionHistory = new SessionHistory();
