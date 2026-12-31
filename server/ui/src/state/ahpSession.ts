import { ChatInputAnswerState, ChatInputAnswerValueKind } from "./ahpValues.ts";
import type {
	ChatState,
	SessionState,
	RootState,
	ResponsePart,
	Turn,
	ActiveTurn,
	Message,
	MessageAttachment,
	ChatInputAnswer,
	ChatInputQuestion,
	ChatInputRequest,
	ConfigPropertySchema,
	SessionConfigPropertySchema,
	ToolCallState,
	ToolResultContent,
} from "@microsoft/agent-host-protocol";
import type {
	ChatEntry,
	PendingPrompt,
	PendingTurnInput,
} from "../types/session.ts";
import type { Phase, PromptField, ToolLocation } from "../types/protocol.ts";
import type { ModelInfo } from "../api/models.ts";
import type { ModeOption } from "../api/sessions.ts";
import {
	emptySession,
	type LoginMethod,
	type SessionFields,
	type SessionSettings,
	type SessionView,
} from "./sessionStore.ts";

/** The words of a text the host sends plain or as Markdown. */
export function display(
	value: string | { markdown: string } | undefined,
): string {
	return typeof value === "string" ? value : (value?.markdown ?? "");
}
function strings(property?: ConfigPropertySchema): string[] {
	return (property?.enum ?? []).map(String);
}
function options(property?: ConfigPropertySchema) {
	return strings(property).map((id, index) => ({
		id,
		name: property?.enumLabels?.[index] || id,
		description: property?.enumDescriptions?.[index],
	}));
}

/** Maps a file URI with an optional `#L<line>` fragment into the workspace. */
export function toolLocation(
	uri: string,
	directory: string,
): ToolLocation | undefined {
	let url: URL;
	try {
		url = new URL(uri);
	} catch {
		return;
	}
	const line = /^#L(\d+)/.exec(url.hash)?.[1];
	url.hash = "";
	let path =
		url.protocol === "file:" ? decodeURIComponent(url.pathname) : url.href;
	if (directory.startsWith("file:")) {
		const root = decodeURIComponent(new URL(directory).pathname).replace(
			/\/$/,
			"",
		);
		if (path.startsWith(`${root}/`)) path = path.slice(root.length + 1);
	}
	return { path, ...(line ? { line: Number(line) } : {}) };
}

function toolKind(tool: ToolCallState): string | undefined {
	const kind = tool._meta?.toolKind;
	if (typeof kind !== "string") return;
	return kind === "terminal" ? "execute" : kind;
}

export function chatSettings(
	session: SessionState,
	chat: ChatState,
	root: RootState,
): SessionSettings {
	const properties =
		chat.config?.schema?.properties ?? session.config?.schema.properties ?? {};
	// Session values mirror the default chat; a chat's own values win.
	const values = { ...session.config?.values, ...chat.config?.values };
	return configSettings(session.provider, properties, values, root);
}

/** Settings from a config schema and values, described by the root catalogue. */
export function configSettings(
	provider: string,
	properties: Record<string, SessionConfigPropertySchema>,
	values: Record<string, unknown>,
	root: RootState,
): SessionSettings {
	const value = (name: string) => values[name] ?? properties[name]?.default;
	const agent = root.agents.find((a) => a.provider === provider);
	const catalogue = agent?.models ?? [];
	// The schema lists the selectable models; the root catalogue describes them.
	const describe = (id: string, label?: string): ModelInfo => {
		const model = catalogue.find((m) => m.id === id);
		return {
			id,
			name: label || model?.name || id,
			namespace: model?.vendor,
			efforts: strings(model?.configSchema?.properties.effort),
		};
	};
	const models = properties.model?.enum?.length
		? strings(properties.model).map((id, index) =>
				describe(id, properties.model.enumLabels?.[index]),
			)
		: catalogue.map((model) => describe(model.id, model.name));
	const model = String(value("model") ?? "");
	const selected = models.find((m) => m.id === model);
	const modes: ModeOption[] = options(properties.mode);
	return {
		models,
		model,
		effort: String(value("effort") ?? ""),
		efforts: selected?.efforts?.length
			? selected.efforts
			: strings(properties.effort),
		modes,
		mode: String(value("mode") ?? ""),
		...(properties.unattended
			? { unattended: value("unattended") === true }
			: {}),
		canFork: agent?.capabilities?.multipleChats?.fork === true,
	};
}

export function chatPhase(chat: ChatState): Phase {
	if (!chat.activeTurn) return "idle";
	const last = chat.activeTurn.responseParts.at(-1);
	if (last?.kind === "markdown") return "streaming";
	if (last?.kind === "toolCall") return "tool_running";
	return "thinking";
}

/** The context meter follows the latest request; totals sum every turn. */
export function chatUsage(
	chat: ChatState,
	root: RootState,
	provider: string,
	model: string,
): SessionFields["usage"] {
	const usage = { ...emptySession("").usage };
	let latest: Turn["usage"];
	for (const turn of chat.activeTurn
		? [...chat.turns, chat.activeTurn]
		: chat.turns) {
		if (!turn.usage) continue;
		latest = turn.usage;
		usage.inputTokens += turn.usage.inputTokens ?? 0;
		usage.outputTokens += turn.usage.outputTokens ?? 0;
		usage.cachedTokens += turn.usage.cacheReadTokens ?? 0;
	}
	usage.lastInputTokens = latest?.inputTokens ?? 0;
	const models = root.agents.find((a) => a.provider === provider)?.models;
	usage.contextWindow =
		models?.find((m) => m.id === (latest?.model || model))?.maxContextWindow ??
		0;
	return usage;
}

function chatError(session: SessionState, chat: ChatState): string | null {
	if (session.creationError) return session.creationError.message;
	const last = chat.activeTurn ? undefined : chat.turns.at(-1);
	if (last?.state === "cancelled") return "Cancelled";
	if (last?.state !== "error") return null;
	for (const part of last.responseParts)
		if (part.kind === "error") return part.error.message;
	return "The turn failed";
}

function chatLogin(
	session: SessionState,
	chat: ChatState,
): LoginMethod[] | undefined {
	const last = chat.activeTurn ? undefined : chat.turns.at(-1);
	if (session.creationError || last?.state !== "error") return undefined;
	const part = last.responseParts.find((part) => part.kind === "error");
	const methods = part?.error._meta?.["wingman.login"];
	return Array.isArray(methods) ? (methods as LoginMethod[]) : undefined;
}

function askPrompt(request: ChatInputRequest): PendingPrompt {
	return {
		id: request.id,
		kind: "ask",
		message: request.message ?? "",
		fields: (request.questions ?? []).map(questionField),
	};
}

/** The open request of a chat: in its running turn, or raised while none runs. */
export function inputRequest(
	session: SessionState,
	chat: ChatState,
	id: string,
): ChatInputRequest | undefined {
	for (const part of chat.activeTurn?.responseParts ?? [])
		if (part.kind === "inputRequest" && part.request.id === id)
			return part.request;
	for (const need of session.inputNeeded ?? [])
		if (
			need.kind === "chatInput" &&
			need.chat === chat.resource &&
			need.request.id === id
		)
			return need.request;
}

function questionField(question: ChatInputQuestion): PromptField {
	const field: PromptField = {
		name: question.id,
		title: question.title,
		description: question.message,
		required: question.required,
		type:
			question.kind === "boolean" ||
			question.kind === "number" ||
			question.kind === "integer"
				? question.kind
				: "string",
	};
	if ("options" in question) {
		const recommended = question.options
			.filter((option) => option.recommended)
			.map((option) => option.id);
		return {
			...field,
			enum: question.options.map((option) => option.id),
			enum_labels: question.options.map((option) => option.label),
			enum_descriptions: question.options.map(
				(option) => option.description ?? "",
			),
			strict: !question.allowFreeformInput,
			multiple: question.kind === "multi-select",
			...(recommended.length
				? {
						default:
							question.kind === "multi-select" ? recommended : recommended[0],
					}
				: {}),
		};
	}
	return question.defaultValue !== undefined
		? { ...field, default: question.defaultValue }
		: field;
}

/** Cache by the SDK reducers' immutable object identities: a token only
 * rebuilds its active turn; completed turns and unchanged tool entries retain
 * their React identities. */
export class AHPSessionProjection {
	private turns = new WeakMap<Turn | ActiveTurn, ChatEntry[]>();
	private parts = new WeakMap<ResponsePart, ChatEntry | null>();
	private users = new WeakMap<Message, ChatEntry>();
	private completed?: Turn[];
	private completedEntries: ChatEntry[] = [];
	// Settings and usage keep their identities across token updates.
	private memo = new Map<string, { key: unknown[]; value: unknown }>();
	private cached<T>(slot: string, key: unknown[], compute: () => T): T {
		const previous = this.memo.get(slot);
		if (previous?.key.every((value, i) => value === key[i]))
			return previous.value as T;
		const value = compute();
		this.memo.set(slot, { key, value });
		return value;
	}
	private readonly directory: string;
	/** `directory` is the workspace's file URI that tool locations are relative to. */
	constructor(directory = "") {
		this.directory = directory;
	}
	private result(content: ToolResultContent[] = []) {
		const text: string[] = [],
			images: string[] = [],
			locations: ToolLocation[] = [];
		for (const item of content) {
			if (item.type === "text") text.push(item.text);
			else if (
				item.type === "embeddedResource" &&
				item.contentType.startsWith("image/")
			)
				images.push(`data:${item.contentType};base64,${item.data}`);
			else if (item.type === "resource") {
				const location = toolLocation(item.uri, this.directory);
				if (location) locations.push(location);
			}
		}
		return { text: text.filter(Boolean).join("\n"), images, locations };
	}
	/** Files are the workspace paths this client sends; other attachments stay as sent. */
	private attachments(message: Pick<Message, "attachments">) {
		const files: string[] = [],
			images: string[] = [],
			attachments: MessageAttachment[] = [];
		for (const a of message.attachments ?? []) {
			if (
				a.type === "resource" &&
				!a.selection &&
				toolLocation(a.uri, this.directory)?.path === a.label
			)
				files.push(a.label);
			else if (
				a.type === "embeddedResource" &&
				a.contentType.startsWith("image/")
			)
				images.push(`data:${a.contentType};base64,${a.data}`);
			else attachments.push(a);
		}
		return { files, images, ...(attachments.length ? { attachments } : {}) };
	}
	private userContent(
		message: Pick<Message, "text" | "attachments">,
		provider: string,
	) {
		const attachments = this.attachments(message);
		let content = message.text;
		// Older Codex bridges flattened pasted images into this exact link.
		// Recover them at projection time without rewriting the saved prompt.
		if (provider === "codex" && !attachments.images.length) {
			content = content.replace(
				/\[@image\]\((data:image\/[a-zA-Z0-9.+-]+;base64,[a-zA-Z0-9+/]+={0,2})\)/g,
				(_match, image: string) => {
					attachments.images.push(image);
					return "";
				},
			);
		}
		return { content, ...attachments };
	}
	/** The active turn changes with every token; its message does not. */
	private user(turn: Turn | ActiveTurn, provider: string): ChatEntry {
		let entry = this.users.get(turn.message);
		if (!entry) {
			entry = {
				id: `user:${turn.id}`,
				inputId: turn.id,
				startedAt: turn.startedAt,
				type: "user",
				...this.userContent(turn.message, provider),
			};
			this.users.set(turn.message, entry);
		}
		return entry;
	}
	private part(
		part: ResponsePart,
		id: string,
		provider: string,
	): ChatEntry | null {
		if (this.parts.has(part)) return this.parts.get(part)!;
		let entry: ChatEntry | null = null;
		if (part.kind === "markdown" || part.kind === "reasoning") {
			const images: string[] = [];
			const content =
				part.kind === "markdown"
					? part.content.replace(
							/\n\n!\[Image\]\((data:image\/[a-zA-Z0-9.+-]+;base64,[a-zA-Z0-9+/=]+)\)/g,
							(_match, image: string) => {
								images.push(image);
								return "";
							},
						)
					: part.content;
			entry = {
				id: part.id,
				type: part.kind === "markdown" ? "assistant" : "reasoning",
				content,
				...(images.length ? { images } : {}),
				...(part.kind === "reasoning" && part.duration !== undefined
					? { reasoningDuration: part.duration }
					: {}),
			};
		} else if (part.kind === "systemNotification") {
			const content = display(part.content);
			const steering = part._meta?.["wingman.steering"];
			if (
				steering &&
				typeof steering === "object" &&
				"id" in steering &&
				typeof steering.id === "string"
			) {
				entry = {
					id: steering.id,
					type: "user",
					steering: true,
					...this.userContent(
						{
							text: content,
							attachments:
								"attachments" in steering && Array.isArray(steering.attachments)
									? steering.attachments
									: undefined,
						},
						provider,
					),
				};
			} else if (content) entry = { id, type: "notice", content };
		} else if (
			part.kind === "toolCall" &&
			!part.toolCall.toolCallId.startsWith("approval:")
		) {
			const tool = part.toolCall;
			const result =
				tool.status === "completed" || tool.status === "running"
					? this.result(tool.content)
					: undefined;
			entry = {
				id: tool.toolCallId,
				toolId: tool.toolCallId,
				type: "tool",
				content: "",
				toolName: tool.toolName,
				toolKind: toolKind(tool),
				toolHint: tool.intention,
				toolArgs:
					tool.status === "streaming"
						? (tool.partialInput ?? "")
						: typeof tool.toolInput === "string"
							? tool.toolInput
							: "",
				toolPartial: tool.status === "streaming",
				...(tool.status === "completed" && !tool.success
					? { toolFailed: true }
					: {}),
				...(result?.locations.length
					? { toolLocations: result.locations }
					: {}),
				...(result?.images.length ? { images: result.images } : {}),
				toolResult:
					tool.status === "completed"
						? result!.text || (tool.error?.message ?? "")
						: tool.status === "cancelled"
							? display(tool.reasonMessage)
							: undefined,
			};
		}
		this.parts.set(part, entry);
		return entry;
	}
	private turn(turn: Turn | ActiveTurn, provider: string): ChatEntry[] {
		let result = this.turns.get(turn);
		if (!result) {
			// Turns the host starts itself, such as a background task's result, have no user message.
			result =
				turn.message.origin.kind === "user" ? [this.user(turn, provider)] : [];
			turn.responseParts.forEach((part, index) => {
				const entry = this.part(part, `${turn.id}:${index}`, provider);
				if (entry) result!.push(entry);
			});
			this.turns.set(turn, result);
		}
		return result;
	}
	private queue(chat: ChatState): PendingTurnInput[] {
		const inputs: PendingTurnInput[] = (chat.queuedMessages ?? []).map(
			(pending) => ({
				id: pending.id,
				text: pending.message.text,
				...this.attachments(pending.message),
				state: "queued",
				intent: pending.kind === "steering" ? "steer" : "follow_up",
				position: 0,
				origin: "user",
			}),
		);
		inputs.sort(
			(a, b) => Number(b.intent === "steer") - Number(a.intent === "steer"),
		);
		// Steering joins the running turn; follow-ups are numbered from 1 like the host's queue.
		let position = 0;
		for (const input of inputs)
			input.position = input.intent === "steer" ? 0 : ++position;
		return inputs;
	}
	project(
		key: string,
		session: SessionState,
		chat: ChatState,
		revision: number,
		{
			uri = "",
			root = { agents: [] },
		}: { uri?: string; root?: RootState } = {},
	): SessionView {
		if (this.completed !== chat.turns) {
			this.completed = chat.turns;
			this.completedEntries = chat.turns.flatMap((turn) =>
				this.turn(turn, session.provider),
			);
		}
		const settings = this.cached(
			"settings",
			[session.config, session.provider, chat.config, root.agents],
			() => chatSettings(session, chat, root),
		);
		const prompts: PendingPrompt[] = [];
		for (const part of chat.activeTurn?.responseParts ?? []) {
			if (
				part.kind === "toolCall" &&
				part.toolCall.status === "pending-confirmation"
			) {
				prompts.push({
					id: part.toolCall.toolCallId,
					kind: "confirm",
					message: display(part.toolCall.invocationMessage),
					options: part.toolCall.options?.map(({ id, label, kind, group }) => ({
						id,
						label,
						kind,
						...(group !== undefined ? { group } : {}),
					})),
				});
			} else if (part.kind === "inputRequest" && !part.response) {
				prompts.push(askPrompt(part.request));
			}
		}
		// A question raised while no turn runs is only the session's.
		for (const need of session.inputNeeded ?? [])
			if (
				need.kind === "chatInput" &&
				need.chat === chat.resource &&
				!prompts.some((prompt) => prompt.id === need.request.id)
			)
				prompts.push(askPrompt(need.request));
		const pendingInputs = this.cached("queue", [chat.queuedMessages], () =>
			this.queue(chat),
		);
		const error = chatError(session, chat);
		const login = chatLogin(session, chat);
		return {
			...emptySession(key),
			id: key,
			session: uri,
			fileDirectory:
				session._meta?.["wingman.sessionFiles"] === true
					? (chat.workingDirectories ?? session.workingDirectories)?.[0]
					: undefined,
			provider: session.provider,
			status: session.creationError ? "error" : "ready",
			phase: chatPhase(chat),
			...(chat.activity ? { activity: chat.activity } : {}),
			error,
			...(login ? { login } : {}),
			usage: this.cached(
				"usage",
				[chat.turns, chat.activeTurn?.usage, root.agents, settings.model],
				() => chatUsage(chat, root, session.provider, settings.model),
			),
			settings,
			entries: chat.activeTurn
				? [
						...this.completedEntries,
						...this.turn(chat.activeTurn, session.provider),
					]
				: this.completedEntries,
			prompts,
			pendingInputs,
			revision,
			synchronized: true,
		};
	}
}

export function inputAnswers(
	request: ChatInputRequest | undefined,
	content: Record<string, unknown>,
): Record<string, ChatInputAnswer> {
	const answers: Record<string, ChatInputAnswer> = Object.create(null);
	for (const question of request?.questions ?? []) {
		const value = content[question.id];
		if (value === undefined) continue;
		switch (question.kind) {
			case "boolean":
				answers[question.id] = {
					state: ChatInputAnswerState.Submitted,
					value: {
						kind: ChatInputAnswerValueKind.Boolean,
						value: Boolean(value),
					},
				};
				break;
			case "number":
			case "integer":
				answers[question.id] = {
					state: ChatInputAnswerState.Submitted,
					value: {
						kind: ChatInputAnswerValueKind.Number,
						value: Number(value),
					},
				};
				break;
			case "single-select": {
				const text = String(value),
					selected = question.options.some((option) => option.id === text);
				answers[question.id] = {
					state: ChatInputAnswerState.Submitted,
					value: {
						kind: ChatInputAnswerValueKind.Selected,
						value: selected ? text : "",
						...(!selected ? { freeformValues: [text] } : {}),
					},
				};
				break;
			}
			case "multi-select": {
				const values = Array.isArray(value)
					? value.map(String)
					: [String(value)];
				const selected = values.filter((value) =>
					question.options.some((option) => option.id === value),
				);
				answers[question.id] = {
					state: ChatInputAnswerState.Submitted,
					value: {
						kind: ChatInputAnswerValueKind.SelectedMany,
						value: selected,
						freeformValues: values.filter((value) => !selected.includes(value)),
					},
				};
				break;
			}
			default:
				answers[question.id] = {
					state: ChatInputAnswerState.Submitted,
					value: { kind: ChatInputAnswerValueKind.Text, value: String(value) },
				};
		}
	}
	return answers;
}
