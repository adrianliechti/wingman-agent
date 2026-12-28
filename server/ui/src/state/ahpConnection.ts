import {
	chatReducer,
	changesetReducer,
	type ChangesetState,
	type ChangesetAction,
	sessionReducer,
	terminalReducer,
	rootReducer,
	type ActionEnvelope,
	type StateAction,
	type Snapshot,
	type ChatState,
	type SessionState,
	type TerminalState,
	type RootState,
	type ChatAction,
	type SessionAction,
	type TerminalAction,
	type RootAction,
	type CommandMap,
} from "@microsoft/agent-host-protocol";
import {
	AhpClient,
	type AhpTransport,
} from "@microsoft/agent-host-protocol/client";
import { WebSocketTransport } from "@microsoft/agent-host-protocol/ws";
import type { ServerMessage } from "../types/protocol.ts";
import { boundTerminalState } from "./terminalState.ts";
import { scopeInstance, type WorkspaceScope } from "./sessionStore.ts";

export type ChannelState =
	| ChatState
	| SessionState
	| TerminalState
	| RootState
	| ChangesetState;
export type ChannelUpdate = {
	state: ChannelState;
	action?: ActionEnvelope;
	snapshot: boolean;
	connection: number;
};
type Observer = {
	listeners: Set<(update: ChannelUpdate) => void>;
	errors: Set<(error: Error) => void>;
	state?: ChannelState;
	seq: number;
	pending: ActionEnvelope[];
	generation: number;
};
type PendingAction = {
	channel: string;
	action: StateAction;
	seq: number;
	resolve?: () => void;
	reject?: (error: Error) => void;
	timer?: ReturnType<typeof setTimeout>;
	/** An unconfirmed action stays retryable under its sequence until then. */
	expires?: number;
};
const RETRY_WINDOW = 5 * 60_000;

/** One connection owns all browser AHP channels. The official SDK owns RPC and
 * wire types; its official reducers own authoritative channel state. We process
 * notifications directly at the transport boundary so a dropped SDK event-queue
 * item can never silently corrupt a long-running terminal or conversation. */
export class AHPConnection {
	readonly clientId = crypto.randomUUID();
	private client?: AhpClient;
	private generation = 0;
	private stopped = true;
	private connecting?: Promise<void>;
	private timer?: ReturnType<typeof setTimeout>;
	private sequence = 0;
	private actions = new Map<string, PendingAction>();
	private observers = new Map<string, Observer>();
	// A lost connection fails pending reads; watches resume after reconnecting.
	private reads = new Set<(error: Error) => void>();
	private connectionListeners = new Set<() => void>();
	private eventListeners = new Set<(event: ServerMessage) => void>();
	private rootListeners = new Set<(method: string, params: unknown) => void>();
	private connected = false;
	private replaced = false;
	directory = "";
	root: RootState = { agents: [] };
	readonly scope: WorkspaceScope;
	private readonly dial: () => Promise<AhpTransport>;
	/** Whether the host still shows the window's project instance. */
	private readonly verify: () => Promise<boolean>;
	constructor(
		scope: WorkspaceScope,
		dial: () => Promise<AhpTransport> = () =>
			WebSocketTransport.connect(
				`${location.protocol === "https:" ? "wss:" : "ws:"}//${location.host}/ahp?instance=${encodeURIComponent(scopeInstance(scope))}`,
			),
		verify: () => Promise<boolean> = async () => {
			const response = await fetch("/api/workspace", {
				headers: { "X-Wingman-Instance": scopeInstance(scope) },
			});
			// A project that closed while the window was away opens with a new instance.
			if (response.status === 409) return false;
			if (!response.ok)
				throw new Error(`Could not verify workspace (HTTP ${response.status})`);
			return true;
		},
	) {
		this.scope = scope;
		this.directory = scope.directory ?? "";
		this.dial = dial;
		this.verify = verify;
	}
	readonly getConnected = () => this.connected;
	readonly getReplaced = () => this.replaced;
	readonly subscribeConnection = (fn: () => void) => {
		this.connectionListeners.add(fn);
		return () => {
			this.connectionListeners.delete(fn);
		};
	};
	readonly subscribe = (fn: (event: ServerMessage) => void) => {
		this.eventListeners.add(fn);
		return () => {
			this.eventListeners.delete(fn);
		};
	};
	/** The root's session notifications, which keep a session list current. */
	readonly onRootNotification = (
		fn: (method: string, params: unknown) => void,
	) => {
		this.rootListeners.add(fn);
		return () => {
			this.rootListeners.delete(fn);
		};
	};
	private emit(event: ServerMessage) {
		for (const fn of this.eventListeners) fn(event);
	}
	private status(connected: boolean) {
		this.connected = connected;
		for (const fn of this.connectionListeners) fn();
	}
	start() {
		if (!this.stopped) return;
		this.stopped = false;
		void this.ready().catch(() => {});
	}
	stop() {
		this.stopped = true;
		++this.generation;
		this.connecting = undefined;
		clearTimeout(this.timer);
		void this.client?.shutdown();
		this.client = undefined;
		this.failActions(
			new Error("Workspace disconnected. Retry after reconnecting."),
		);
		this.failReads(new Error("Workspace client stopped."));
		this.status(false);
	}
	private failActions(error: Error) {
		for (const entry of this.actions.values()) {
			clearTimeout(entry.timer);
			entry.reject?.(error);
			entry.resolve = undefined;
			entry.reject = undefined;
			entry.expires = Date.now() + RETRY_WINDOW;
		}
	}
	private failReads(error: Error) {
		for (const fail of [...this.reads]) fail(error);
	}
	async ready(): Promise<void> {
		if (this.replaced)
			throw new Error("Workspace changed. Reload to reconnect.");
		if (this.stopped) throw new Error("Workspace client stopped.");
		if (this.connected) return;
		if (!this.connecting) {
			const connecting = this.connect().finally(() => {
				if (this.connecting === connecting) this.connecting = undefined;
			});
			this.connecting = connecting;
		}
		return this.connecting;
	}
	private async connect() {
		const generation = ++this.generation;
		let client: AhpClient | undefined;
		try {
			const transport = await this.dial();
			if (this.stopped || generation !== this.generation) {
				await transport.close();
				return;
			}
			const wrapped: AhpTransport = {
				send: (message) => transport.send(message),
				close: () => transport.close(),
				recv: async () => {
					const frame = await transport.recv();
					if (!frame || generation !== this.generation) return frame;
					let message;
					try {
						message =
							frame.kind === "parsed"
								? frame.message
								: JSON.parse(
										frame.kind === "text"
											? frame.text
											: new TextDecoder().decode(frame.data),
									);
					} catch {
						return frame; // the SDK reports malformed frames itself
					}
					if (message.method === "action")
						this.action(message.params as ActionEnvelope);
					else if (message.method === "x-wingman/workspaceChanged") {
						// Each window hears of its own project's files.
						const workspace = message.params.workspace;
						if (!workspace || workspace === this.scope.workspaceId)
							this.emit(message.params.event);
					} else if (message.method?.startsWith("root/session"))
						for (const fn of this.rootListeners)
							fn(message.method, message.params);
					// Hand the SDK the parsed message so it is not parsed twice.
					return { kind: "parsed", message };
				},
			};
			client = new AhpClient(wrapped);
			this.client = client;
			const states = client.stateChanges();
			void (async () => {
				for await (const state of states) {
					if (state.status === "closed" && generation === this.generation) {
						this.client = undefined;
						this.status(false);
						this.failActions(
							new Error(
								"Connection lost. Delivery is unconfirmed; retry after reconnecting.",
							),
						);
						this.failReads(
							new Error("Connection lost. Retry after reconnecting."),
						);
						this.schedule();
					}
				}
			})();
			client.connect();
			const root = this.observe("ahp-root://");
			root.state = undefined;
			root.pending = [];
			root.generation = generation;
			const result = await client.initialize({
				clientId: this.clientId,
				protocolVersions: ["1.1.0", "1.0.0"],
				initialSubscriptions: ["ahp-root://"],
			});
			if (generation !== this.generation || this.stopped) return;
			const snapshot = result.snapshots?.find(
				(s) => s.resource === "ahp-root://",
			);
			if (!snapshot) throw new Error("Host did not provide its root snapshot");
			const meta = (snapshot.state as RootState)._meta;
			const metadata = meta?.["wingman.workspace"] as
				| WorkspaceScope
				| undefined;
			const host = meta?.["wingman.host"] as
				| { instanceId?: string }
				| undefined;
			// A host serves windows of several projects: a window checks that it
			// reconnected to the same host and that its project is still the one it showed.
			const replaced = this.scope.host
				? host?.instanceId !== this.scope.host ||
					// The root names the start folder's project, which may be this window's.
					(metadata?.workspaceId === this.scope.workspaceId
						? metadata.instanceId !== this.scope.instanceId
						: !(await this.verify()))
				: metadata?.instanceId !== this.scope.instanceId ||
					metadata.workspaceId !== this.scope.workspaceId;
			if (generation !== this.generation || this.stopped) return;
			if (replaced) {
				this.replaced = true;
				throw new Error("Workspace changed. Reload to reconnect.");
			}
			this.directory = this.scope.directory ?? result.defaultDirectory ?? "";
			this.snapshot(snapshot, root);
			this.status(true);
			for (const [uri, observer] of this.observers)
				if (
					uri !== "ahp-root://" &&
					observer.listeners.size &&
					observer.generation !== generation
				)
					void this.attach(uri, observer, generation);
		} catch (error) {
			await client?.shutdown();
			if (generation === this.generation) {
				this.status(false);
				this.schedule();
			}
			throw error;
		}
	}
	private schedule() {
		if (this.stopped || this.replaced) return;
		clearTimeout(this.timer);
		this.timer = setTimeout(() => void this.ready().catch(() => {}), 1000);
	}
	private observe(uri: string): Observer {
		let observer = this.observers.get(uri);
		if (!observer) {
			observer = {
				listeners: new Set(),
				errors: new Set(),
				seq: -1,
				pending: [],
				generation: 0,
			};
			this.observers.set(uri, observer);
		}
		return observer;
	}
	watch(
		uri: string,
		listener: (update: ChannelUpdate) => void,
		onError?: (error: Error) => void,
	): () => void {
		const observer = this.observe(uri);
		observer.listeners.add(listener);
		if (onError) observer.errors.add(onError);
		if (
			this.connected &&
			observer.state &&
			observer.generation === this.generation
		)
			listener({
				state: observer.state,
				snapshot: true,
				connection: this.generation,
			});
		else if (this.connected && observer.generation !== this.generation)
			void this.attach(uri, observer, this.generation);
		let released = false;
		return () => {
			if (released) return;
			released = true;
			observer.listeners.delete(listener);
			if (onError) observer.errors.delete(onError);
			if (
				!observer.listeners.size &&
				uri !== "ahp-root://" &&
				this.observers.get(uri) === observer
			) {
				this.observers.delete(uri);
				void this.client?.unsubscribe(uri);
			}
		};
	}
	/** Reads a watched channel's snapshot again, for state that changes without an action. */
	refresh(uri: string) {
		const observer = this.observers.get(uri);
		if (
			this.connected &&
			observer?.listeners.size &&
			observer.generation === this.generation
		)
			void this.attach(uri, observer, this.generation);
	}
	private async attach(uri: string, observer: Observer, generation: number) {
		observer.generation = generation;
		observer.state = undefined;
		observer.pending = [];
		try {
			const result = await this.client!.request("subscribe", { channel: uri });
			if (
				generation !== this.generation ||
				this.observers.get(uri) !== observer
			)
				return;
			if (!result.snapshot)
				throw new Error("Host did not provide a channel snapshot");
			this.snapshot(result.snapshot, observer);
		} catch (error) {
			if (generation === this.generation && this.connected) {
				observer.generation = 0;
				for (const fn of [...observer.errors]) fn(error as Error);
			}
		}
	}
	async read<T extends ChannelState>(uri: string): Promise<T> {
		await this.ready();
		return new Promise<T>((resolve, reject) => {
			let release = () => {};
			let done = false;
			const finish = (error?: Error, state?: ChannelState) => {
				if (done) return;
				done = true;
				this.reads.delete(fail);
				clearTimeout(timer);
				queueMicrotask(() => release());
				if (error) reject(error);
				else resolve(state as T);
			};
			const timer = setTimeout(
				() =>
					finish(
						new Error("Waiting for channel synchronization. Please retry."),
					),
				30000,
			);
			const fail = (error: Error) => finish(error);
			this.reads.add(fail);
			release = this.watch(
				uri,
				(update) => finish(undefined, update.state),
				fail,
			);
		});
	}
	private snapshot(snapshot: Snapshot, observer: Observer) {
		observer.state = snapshot.state as ChannelState;
		observer.seq = snapshot.fromSeq;
		this.changed(snapshot.resource, observer, true);
		const pending = observer.pending;
		observer.pending = [];
		for (const action of pending) this.reduce(action, observer);
	}
	private action(envelope: ActionEnvelope) {
		if (envelope.origin?.clientId === this.clientId) {
			for (const [id, pending] of this.actions)
				if (pending.seq === envelope.origin.clientSeq) {
					clearTimeout(pending.timer);
					if (envelope.rejectionReason)
						pending.reject?.(new Error(envelope.rejectionReason));
					else pending.resolve?.();
					this.actions.delete(id);
					break;
				}
		}
		if (envelope.rejectionReason) return;
		const observer = this.observers.get(envelope.channel);
		if (!observer || observer.generation !== this.generation) return;
		if (!observer.state) {
			if (observer.pending.length >= 4096) {
				void this.client?.shutdown();
				return;
			}
			observer.pending.push(envelope);
		} else this.reduce(envelope, observer);
	}
	private reduce(envelope: ActionEnvelope, observer: Observer) {
		if (envelope.serverSeq <= observer.seq || !observer.state) return;
		const { channel, action } = envelope;
		if (channel === "ahp-root://")
			observer.state = rootReducer(
				observer.state as RootState,
				action as RootAction,
			);
		else if (channel.startsWith("ahp-chat:"))
			observer.state = chatReducer(
				observer.state as ChatState,
				action as ChatAction,
			);
		else if (channel.startsWith("ahp-session:"))
			observer.state = sessionReducer(
				observer.state as SessionState,
				action as SessionAction,
			);
		else if (channel.startsWith("ahp-changeset:"))
			observer.state = changesetReducer(
				observer.state as ChangesetState,
				action as ChangesetAction,
			);
		else if (
			channel.startsWith("ahp-terminal:") ||
			this.root.terminals?.some((terminal) => terminal.resource === channel)
		)
			observer.state = boundTerminalState(
				terminalReducer(
					observer.state as TerminalState,
					action as TerminalAction,
				),
			);
		observer.seq = envelope.serverSeq;
		this.changed(channel, observer, false, envelope);
	}
	private changed(
		uri: string,
		observer: Observer,
		snapshot: boolean,
		action?: ActionEnvelope,
	) {
		if (uri === "ahp-root://") {
			this.root = observer.state as RootState;
			if (snapshot || action?.action.type === "root/terminalsChanged")
				this.emit({ type: "terminals_changed" });
		}
		if (
			!snapshot &&
			uri.startsWith("ahp-changeset:") &&
			[
				"changeset/fileSet",
				"changeset/fileRemoved",
				"changeset/contentChanged",
				"changeset/cleared",
				"changeset/statusChanged",
			].includes(action?.action.type ?? "")
		)
			this.emit({
				type:
					uri.endsWith("/staged") || uri.endsWith("/unstaged")
						? "git_index_changed"
						: "diffs_changed",
			});
		for (const fn of observer.listeners)
			fn({
				state: observer.state!,
				action,
				snapshot,
				connection: this.generation,
			});
	}
	private async open(): Promise<AhpClient> {
		await this.ready();
		// The connection can close between ready() settling and this continuation.
		if (!this.client)
			throw new Error(
				this.stopped
					? "Workspace client stopped."
					: "Connection lost. Retry after reconnecting.",
			);
		return this.client;
	}
	async request<M extends keyof CommandMap>(
		method: M,
		params: CommandMap[M]["params"],
	): Promise<CommandMap[M]["result"]> {
		return (await this.open()).request(method, params);
	}
	async dispatch(
		channel: string,
		action: StateAction,
		id: string = crypto.randomUUID(),
	): Promise<void> {
		const client = await this.open();
		let pending = this.actions.get(id);
		if (pending?.resolve) throw new Error("This action is already pending");
		if (!pending) {
			this.pruneActions();
			pending = { channel, action, seq: ++this.sequence };
			this.actions.set(id, pending);
		}
		const current = pending;
		current.expires = undefined;
		return new Promise<void>((resolve, reject) => {
			current.resolve = resolve;
			current.reject = reject;
			current.timer = setTimeout(() => {
				current.resolve = undefined;
				current.reject = undefined;
				current.expires = Date.now() + RETRY_WINDOW;
				reject(new Error("Action delivery unconfirmed. Please retry."));
			}, 30000);
			try {
				client.dispatch(current.channel, current.action, current.seq);
			} catch (error) {
				clearTimeout(current.timer);
				current.resolve = undefined;
				current.reject = undefined;
				current.expires = Date.now() + RETRY_WINDOW;
				reject(error);
			}
		});
	}
	/** Unconfirmed actions nobody retried are forgotten after the retry window,
	 * and the oldest are dropped first so new actions are never refused. */
	private pruneActions() {
		const now = Date.now();
		for (const [id, entry] of this.actions)
			if (entry.expires !== undefined && entry.expires <= now)
				this.actions.delete(id);
		for (const [id, entry] of this.actions) {
			if (this.actions.size < 256) break;
			if (!entry.resolve) this.actions.delete(id);
		}
	}
}
