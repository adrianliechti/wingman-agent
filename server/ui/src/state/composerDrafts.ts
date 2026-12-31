import {
	ComposerDraft,
	type ComposerContent,
	hasComposerContent,
} from "./composerDraft.ts";
import { sessionDraftId, type SessionTarget } from "../mainLayout.ts";
import { migrateSessionKey } from "./sessionStore.ts";

export type SavedDraft = {
	tab: SessionTarget;
	content: ComposerContent;
	open: boolean;
	updated: number;
};
export interface DraftStorage {
	read(): Promise<SavedDraft[]>;
	write(value: SavedDraft): Promise<void>;
	recover?(): SavedDraft[];
	protect?(pending: SavedDraft[]): void;
	clearRecovery?(): void;
}
const contentOf = (draft: ComposerDraft): ComposerContent => {
	const {
		text,
		files,
		images,
		attachments,
		worktree,
		editingQueueId,
		previousDraft,
	} = draft.getSnapshot();
	return {
		text,
		files,
		images,
		editingQueueId,
		...(attachments?.length ? { attachments } : {}),
		...(worktree ? { worktree } : {}),
		...(previousDraft ? { previousDraft } : {}),
	};
};
const nextRevision = (record?: SavedDraft) =>
	Math.max(Date.now(), (record?.updated ?? 0) + 1);

function isDraftContent(value: unknown): boolean {
	const content = value as Partial<ComposerContent> | null;
	return (
		typeof content?.text === "string" &&
		(content.worktree === undefined ||
			(typeof content.worktree?.name === "string" &&
				typeof content.worktree.base === "string")) &&
		(content.attachments === undefined ||
			(Array.isArray(content.attachments) &&
				content.attachments.every(
					(item) =>
						typeof item?.type === "string" && typeof item.label === "string",
				))) &&
		Array.isArray(content.files) &&
		content.files.every((path) => typeof path === "string") &&
		Array.isArray(content.images) &&
		content.images.every(
			(image) =>
				typeof image?.id === "string" &&
				typeof image.dataUrl === "string" &&
				(image.name === undefined || typeof image.name === "string"),
		)
	);
}

function isSavedDraft(value: unknown): value is SavedDraft {
	const record = value as Partial<SavedDraft> | null;
	return (
		record?.tab?.type === "chat" &&
		typeof record.tab.id === "string" &&
		!!record.tab.id &&
		typeof record.tab.label === "string" &&
		typeof record.open === "boolean" &&
		typeof record.updated === "number" &&
		Number.isSafeInteger(record.updated) &&
		isDraftContent(record.content) &&
		(record.content?.editingQueueId == null ||
			typeof record.content.editingQueueId === "string") &&
		(record.content?.previousDraft === undefined ||
			isDraftContent(record.content.previousDraft))
	);
}

/** Tabs saved before chat URIs keyed sessions as `["backend","id"]`. */
export function migrateTab(tab: SessionTarget): SessionTarget {
	const sessionId = migrateSessionKey(tab.sessionId ?? "");
	if (sessionId === (tab.sessionId ?? "")) return tab;
	return {
		...tab,
		id:
			tab.id === sessionDraftId(tab.sessionId!)
				? sessionDraftId(sessionId)
				: tab.id,
		sessionId,
	};
}

// Draft ownership outlives the visible session. IndexedDB retains
// attachments as well as text, without a synchronous multi-megabyte write on
// every keystroke. One ordered writer prevents late saves resurrecting sends.
export class ComposerDrafts {
	private records = new Map<string, SavedDraft>();
	private drafts = new Map<string, ComposerDraft>();
	private writes = new Map<string, SavedDraft>();
	private writer: Promise<void> | null = null;
	private listeners = new Set<() => void>();
	private inactive?: { tab: SessionTarget; preview: string; updated: number }[];
	private notifyInactive() {
		this.inactive = undefined;
		for (const listener of this.listeners) listener();
	}
	private error: string | null = null;
	private storage: DraftStorage;
	constructor(storage: DraftStorage) {
		this.storage = storage;
	}
	async load() {
		// Read the two stores independently: the navigation journal is most
		// useful when IndexedDB itself is unavailable. One bad row is isolated.
		for (const recover of [false, true]) {
			try {
				const records = recover
					? (this.storage.recover?.() ?? [])
					: await this.storage.read();
				for (const value of records) {
					if (!isSavedDraft(value)) continue;
					const record = { ...value, tab: migrateTab(value.tab) };
					const saved = this.records.get(record.tab.id);
					if (saved && saved.updated >= record.updated) continue;
					this.records.set(record.tab.id, record);
					if (recover) this.writes.set(record.tab.id, record);
				}
			} catch {
				this.setError(
					"Draft recovery is unavailable. Keep this window open until your message is sent.",
				);
			}
		}
		if (this.writes.size) void this.flush();
	}
	readonly getError = () => this.error;
	readonly subscribe = (listener: () => void) => {
		this.listeners.add(listener);
		return () => {
			this.listeners.delete(listener);
		};
	};
	private setError(error: string | null) {
		if (this.error === error) return;
		this.error = error;
		for (const listener of this.listeners) listener();
	}
	get(tab: SessionTarget): ComposerDraft {
		const existing = this.drafts.get(tab.id);
		if (existing) return existing;
		let record = this.records.get(tab.id);
		let tombstone: SavedDraft | undefined;
		if (!record && tab.sessionId) {
			const previous = [...this.records.values()]
				.filter(
					(r) =>
						r.tab.sessionId === tab.sessionId &&
						!r.open &&
						hasComposerContent(r.content),
				)
				.sort((a, b) => b.updated - a.updated)[0];
			if (previous) {
				record = {
					...previous,
					tab,
					open: true,
					updated: nextRevision(previous),
				};
				// Keep a tombstone for the old identity so a reload cannot recover
				// both copies after this composer is sent.
				const empty = {
					...previous,
					content: contentOf(new ComposerDraft()),
					open: false,
					updated: nextRevision(previous),
				};
				this.records.set(previous.tab.id, empty);
				tombstone = empty;
			}
		}
		const draft = new ComposerDraft(record?.content);
		this.drafts.set(tab.id, draft);
		this.inactive = undefined;
		this.records.set(tab.id, {
			tab,
			open: true,
			content: contentOf(draft),
			updated: record?.open ? record.updated : nextRevision(record),
		});
		// Save the recovered identity before retiring the old one. A reload
		// between writes may recover two copies, but must never lose both.
		if (record && (tombstone || !record.open))
			this.enqueue(this.records.get(tab.id)!);
		if (tombstone) this.enqueue(tombstone);
		let previous = contentOf(draft);
		draft.subscribe(() => {
			const content = contentOf(draft);

			if (
				content.text === previous.text &&
				content.files === previous.files &&
				content.images === previous.images &&
				content.attachments === previous.attachments &&
				content.worktree === previous.worktree &&
				content.previousDraft === previous.previousDraft &&
				content.editingQueueId === previous.editingQueueId
			)
				return;
			previous = content;
			const next = {
				...this.records.get(tab.id)!,
				content,
				updated: nextRevision(this.records.get(tab.id)),
			};
			this.records.set(tab.id, next);
			this.enqueue(next);
			if (!next.open) this.notifyInactive();
		});
		return draft;
	}

	// Only one session owns the visible composer. Inactive drafts can be
	// resumed from the session list even before a server session exists.
	select(target?: SessionTarget) {
		if (target) this.get(target);
		for (const [id, record] of this.records) {
			const open = target?.id === id;
			if (record.open === open && (!open || record.tab === target)) continue;
			const next = {
				...record,
				tab: open ? target : record.tab,
				open,
				updated: nextRevision(record),
			};
			this.records.set(id, next);
			if (hasComposerContent(record.content)) this.enqueue(next);
		}
		this.notifyInactive();
	}
	// A session can finish starting after its owner has navigated elsewhere.
	// Bind the result to that composer only, without changing the selection.
	attach(target: SessionTarget, sessionId: string) {
		const record = this.records.get(target.id);
		if (
			!record ||
			record.tab.backendId !== target.backendId ||
			record.tab.sessionId
		)
			return;
		const next = {
			...record,
			tab: { ...record.tab, sessionId },
			updated: nextRevision(record),
		};
		this.records.set(target.id, next);
		if (hasComposerContent(record.content)) this.enqueue(next);
		if (!record.open) this.notifyInactive();
	}
	forSession(sessionId: string, backendId: string): SessionTarget {
		const previous = [...this.records.values()]
			.filter(
				(record) =>
					record.tab.sessionId === sessionId &&
					hasComposerContent(record.content),
			)
			.sort((a, b) => b.updated - a.updated)[0];
		return (
			previous?.tab ?? {
				id: sessionDraftId(sessionId),
				type: "chat",
				label: "Session",
				sessionId,
				backendId,
			}
		);
	}
	openDrafts() {
		return [...this.records.values()]
			.filter((r) => r.open && hasComposerContent(r.content))
			.sort((a, b) => b.updated - a.updated)
			.map((r) => r.tab);
	}
	readonly inactiveDrafts = () => {
		return (this.inactive ??= [...this.records.values()]
			.filter((r) => !r.open && hasComposerContent(r.content))
			.sort((a, b) => b.updated - a.updated)
			.map((r) => ({
				tab: r.tab,
				preview:
					r.content.text.slice(0, 60) ||
					(r.content.worktree
						? r.content.worktree.name
							? `Worktree · ${r.content.worktree.name}`
							: "New worktree"
						: "Attachments"),
				updated: r.updated,
			})));
	};
	private enqueue(record: SavedDraft) {
		this.writes.set(record.tab.id, record);
		void this.flush();
	}
	// IndexedDB transactions can finish after navigation, but writes waiting
	// in JavaScript cannot. Journal the latest pending values synchronously at
	// the navigation boundary, including attachments and queue-edit backups.
	protectPending(): boolean {
		if (!this.writes.size) return true;
		if (!this.storage.protect) return false;
		try {
			this.storage.protect([...this.writes.values()]);
			return true;
		} catch {
			return false;
		}
	}
	readonly needsProtection = () => !!this.writer || this.writes.size > 0;
	async flush(): Promise<boolean> {
		if (this.writer) {
			await this.writer;
			return !this.writes.size;
		}
		if (!this.writes.size) return true;
		this.writer = (async () => {
			while (this.writes.size) {
				const [id, value] = this.writes.entries().next().value!;
				try {
					await this.storage.write(value);
					if (this.writes.get(id) === value) this.writes.delete(id);
				} catch {
					this.setError(
						"Your draft could not be saved on this device. Keep this window open, or retry saving before closing it.",
					);
					return;
				}
			}
			try {
				this.storage.clearRecovery?.();
			} catch {
				/* A retained journal is harmless; newer revisions win on recovery. */
			}
			this.setError(null);
		})();
		await this.writer;
		this.writer = null;
		// An enqueue can arrive after the draining promise resolves but before
		// this continuation releases it. Drain that write too, unless saving failed.
		if (this.writes.size && !this.error) return this.flush();
		return !this.writes.size;
	}
}

let database: Promise<IDBDatabase> | undefined;
function draftDatabase() {
	return (database ??= new Promise<IDBDatabase>((resolve, reject) => {
		const request = indexedDB.open("wingman-drafts", 1);
		request.onupgradeneeded = () =>
			request.result.createObjectStore("drafts", { keyPath: "key" });
		request.onsuccess = () => {
			request.result.onversionchange = () => {
				request.result.close();
				database = undefined;
			};
			resolve(request.result);
		};
		request.onerror = () => reject(request.error);
		request.onblocked = () => reject(new Error("Draft storage is busy"));
	}).catch((error) => {
		database = undefined;
		throw error;
	}));
}

export async function loadComposerDrafts(workspace: string) {
	const recoveryPrefix = `wingman-pending-drafts:${workspace}:`;
	const recoveryKey = recoveryPrefix + crypto.randomUUID();
	const recoveredJournals = new Map<string, string>();
	const registry = new ComposerDrafts({
		recover() {
			const records: SavedDraft[] = [];
			for (let index = 0; index < localStorage.length; index++) {
				const key = localStorage.key(index);
				if (!key?.startsWith(recoveryPrefix)) continue;
				const raw = localStorage.getItem(key);
				if (raw === null) continue;
				try {
					const value: unknown = JSON.parse(raw);
					if (Array.isArray(value)) records.push(...value.filter(isSavedDraft));
					recoveredJournals.set(key, raw);
				} catch {
					// A damaged journal must not hide drafts in other journals.
				}
			}
			return records;
		},
		protect(pending) {
			localStorage.setItem(recoveryKey, JSON.stringify(pending));
		},
		clearRecovery() {
			localStorage.removeItem(recoveryKey);
			for (const [key, recovered] of recoveredJournals) {
				// Another window may have added new pending work to this journal.
				if (localStorage.getItem(key) === recovered)
					localStorage.removeItem(key);
			}
			recoveredJournals.clear();
		},
		async read() {
			const db = await draftDatabase();
			// Keys are [workspace, draft id] encoded as JSON. Don't deserialize
			// attachments belonging to every other chat folder on each switch.
			const prefix = JSON.stringify([workspace]).slice(0, -1) + ",";
			return new Promise((resolve, reject) => {
				const request = db
					.transaction("drafts")
					.objectStore("drafts")
					.getAll(IDBKeyRange.bound(prefix, prefix + "\uffff"));
				request.onsuccess = () => resolve(request.result.map((r) => r.value));
				request.onerror = () => reject(request.error);
			});
		},
		async write(value) {
			const db = await draftDatabase();
			return new Promise<void>((resolve, reject) => {
				const tx = db.transaction("drafts", "readwrite");
				tx.objectStore("drafts").put({
					key: JSON.stringify([workspace, value.tab.id]),
					workspace,
					value,
				});
				tx.oncomplete = () => resolve();
				tx.onabort = tx.onerror = () => reject(tx.error);
			});
		},
	});
	await registry.load();
	return registry;
}

export function protectComposerDrafts(registry: ComposerDrafts) {
	const hide = () => {
		if (registry.needsProtection()) registry.protectPending();
	};
	const unload = (event: BeforeUnloadEvent) => {
		if (registry.needsProtection() && !registry.protectPending()) {
			event.preventDefault();
			event.returnValue = "";
		}
	};
	window.addEventListener("pagehide", hide);
	window.addEventListener("beforeunload", unload);
	return () => {
		window.removeEventListener("pagehide", hide);
		window.removeEventListener("beforeunload", unload);
	};
}
