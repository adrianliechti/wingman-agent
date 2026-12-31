import { sampleSpinnerVerb } from "../spinnerVerbs";
import { linePrompt } from "../state/lineRequest";
import type {
	MessageAttachment,
	MessageAttachmentKind,
} from "@microsoft/agent-host-protocol";
import { TaskProgress } from "./desktop/SessionActivity";
import { formatElapsed } from "../utils/tasks";
import { DesktopMessages } from "./desktop/MessageActions";
import { ContextMenu } from "./desktop/ContextMenu";
import { WorktreePicker } from "./desktop/WorktreePicker";
import { useLocalBranches } from "../hooks/useLocalBranches";
import { validWorktreeName } from "../state/worktreeReview";
import { SessionStart } from "./desktop/SessionStart";
import { DesktopSessionContext } from "./desktop/session";
import { UsageIndicator } from "./UsageIndicator";
import { VirtualTurns } from "./chat/VirtualTurns";
import {
	AudioLines,
	ArrowDown,
	ArrowUp,
	Headphones,
	ListEnd,
	Loader2,
	Mic,
	MicOff,
	PhoneOff,
	Plus,
	Square,
	X,
} from "lucide-react";
import {
	useContext,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
	useSyncExternalStore,
	useCallback,
} from "react";
import { ComposerDraft } from "../state/composerDraft.ts";
import { isDraft, type LoginMethod } from "../state/sessionStore.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { useSessionSettings } from "../state/workspaceContext.ts";
import { useToast } from "./ui/Feedback.tsx";
import { atTextareaEdge } from "../utils/textareaNavigation";
import { useChatSettings, chatStyle } from "../hooks/useChatSettings";
import { useWorkspaceInfo } from "../hooks/useWorkspaceInfo";
import { useCanCompact, useChatCommands } from "../hooks/useChatCommands";
import { useVoiceAvailable, useVoiceInput } from "../hooks/useVoiceInput";
import { useConversation } from "../hooks/useConversation";
import { useAddFiles } from "../hooks/useAddFiles";
import {
	attachable,
	draggedWorkspaceFile,
	type DroppedItem,
	droppedItems,
} from "../utils/fileDrag";
import { VoiceMeter } from "./chat/VoiceMeter";
import {
	type ChatCommand,
	sentAttachments,
	visibleAttachments,
} from "../api/chatCommands";
import type {
	ChatEntry,
	PendingPrompt,
	PendingTurnInput,
} from "../types/session";
import type {
	Phase,
	PromptReply,
	TurnInputIntent,
	TurnInputState,
} from "../types/protocol";
import { type PendingImage, processImage } from "./chat/images";
import { PromptBar } from "./chat/PromptBar";
import { ScrollSnapshot } from "./chat/ScrollSnapshot";
import { useChatScroll } from "./chat/useChatScroll";
import { AttachmentChip } from "./chat/entries";
import { buildTurns } from "./chat/turns";
import { FilePicker } from "./FilePicker";
import { FileDropZone } from "./FileDropZone";
import type { ChatHit } from "../state/fleet";
import { AgentPicker } from "./AgentPicker";
import { ModelPicker } from "./ModelPicker";
import { ComposerFolderPicker } from "./ComposerFolderPicker";
import { CommandPicker } from "./CommandPicker";
import { TurnQueue } from "./TurnQueue";
import { AgentLogin } from "./chat/AgentLogin";
import { useMissingLogin } from "../hooks/useMissingLogin";
import { IncompleteTurnNotice } from "./chat/IncompleteTurnNotice";

export interface ChatPanelProps {
	onConversationSession?: () => Promise<string>;
	draft: ComposerDraft;
	draftId: string;
	sessionId?: string;
	onSelectBackend: (id: string, device?: string) => void;
	onBrowseFiles: () => void;
	onChangeFolder?: (folder?: string | null) => void;
	switchingFolder: boolean;
	placeholder?: string;
	entries: ChatEntry[];
	phase: Phase;
	activity?: string;
	available?: boolean;
	onSend: (
		text: string,
		files?: string[],
		images?: string[],
		intent?: TurnInputIntent,
		attachments?: MessageAttachment[],
	) => boolean | Promise<boolean>;
	onCancel: () => void;
	onCompact?: (focus: string) => boolean | Promise<boolean>;
	pendingInputs?: PendingTurnInput[];
	onRemoveQueued?: (id: string, state: TurnInputState) => void;
	onUpdateQueued?: (
		id: string,
		text: string,
		files?: string[],
		images?: string[],
		attachments?: MessageAttachment[],
	) => boolean | Promise<boolean>;
	onClearQueue?: () => void;
	loading?: boolean;
	loadError?: string | null;
	error?: string | null;
	/** The running agent, once the session is ready or was refused. */
	agent?: string;
	onSignedIn?: () => void;
	login?: LoginMethod[];
	incomplete?: boolean;
	onDismissError?: () => void;
	prompts?: PendingPrompt[];
	onPromptReply?: (id: string, reply: PromptReply) => void;
	onOpenFile?: (path: string, line?: number) => void;
	seed?: {
		text: string;
		attachments?: MessageAttachment[];
		files?: string[];
		nonce: number;
	} | null;
	onSeedConsumed?: (nonce: number) => void;
}

// Match the terminal wordmark in pkg/tui/format.go.
const sessionWordmark = [
	"██╗    ██╗██╗███╗   ██╗ ██████╗ ███╗   ███╗ █████╗ ███╗   ██╗",
	"██║    ██║██║████╗  ██║██╔════╝ ████╗ ████║██╔══██╗████╗  ██║",
	"██║ █╗ ██║██║██╔██╗ ██║██║  ███╗██╔████╔██║███████║██╔██╗ ██║",
	"██║███╗██║██║██║╚██╗██║██║   ██║██║╚██╔╝██║██╔══██║██║╚██╗██║",
	"╚███╔███╔╝██║██║ ╚████║╚██████╔╝██║ ╚═╝ ██║██║  ██║██║ ╚████║",
	" ╚══╝╚══╝ ╚═╝╚═╝  ╚═══╝ ╚═════╝ ╚═╝     ╚═╝╚═╝  ╚═╝╚═╝  ╚═══╝",
].join("\n");

// slashTokenAt returns the /command token the caret sits in: the index of its
// leading slash and the typed query behind it. A token starts at the beginning
// of the text or after whitespace and contains no whitespace, so paths and
// URLs never form one.
function slashTokenAt(
	text: string,
	caret: number,
): { start: number; query: string } | null {
	const pos = Math.min(caret, text.length);
	for (let i = pos; i > 0; i--) {
		const ch = text[i - 1];
		if (ch === " " || ch === "\t" || ch === "\n") return null;
		if (ch !== "/") continue;
		if (i >= 2) {
			const prev = text[i - 2];
			if (prev !== " " && prev !== "\t" && prev !== "\n") return null;
		}
		return { start: i - 1, query: text.slice(i, pos) };
	}
	return null;
}

// compactFocus returns the focus of a /compact command, or null for other input.
function compactFocus(text: string): string | null {
	const match = /^\/compact(?:\s+([\s\S]*))?$/.exec(text);
	return match ? (match[1] ?? "").trim() : null;
}

function wordEndAt(text: string, caret: number): number {
	let end = Math.min(caret, text.length);
	while (end < text.length) {
		const code = text.charCodeAt(end);
		if (code === 9 || code === 10 || code === 32) break;
		end++;
	}
	return end;
}

// A Space held this long dictates; a shorter press types a space.
const SPACE_HOLD_MS = 300;

const composerIconButton =
	"flex h-7 w-7 items-center justify-center rounded-md text-fg-muted transition-colors hover:bg-bg-hover hover:text-fg disabled:opacity-40";

export function ChatPanel({
	onConversationSession,
	draft,
	draftId,
	sessionId,
	onSelectBackend,
	onBrowseFiles,
	onChangeFolder,
	switchingFolder,
	placeholder = "Message Wingman…",
	entries,
	phase,
	activity,
	available = true,
	onSend,
	onCancel,
	onCompact,
	pendingInputs = [],
	onRemoveQueued,
	onUpdateQueued,
	onClearQueue,
	loading,
	loadError,
	error,
	agent,
	login,
	incomplete,
	onSignedIn,
	onDismissError,
	prompts = [],
	onPromptReply,
	onOpenFile,
	seed,
	onSeedConsumed,
}: ChatPanelProps) {
	const workspace = useWorkspaceInfo();
	const desktop = useContext(DesktopSessionContext);
	const toast = useToast();
	const { settings, setSettings, retryModels } = useSessionSettings(
		sessionId,
		draftId,
	);
	const {
		text: input,
		worktree,
		files,
		images,
		attachments,
		editingQueueId,
		submitting,
		error: sendError,
	} = useSyncExternalStore(draft.subscribe, draft.getSnapshot);
	// Inline comments can supply the whole request.
	const hasDraft =
		!!input.trim() ||
		images.length > 0 ||
		files.length > 0 ||
		!!linePrompt(attachments);
	const blocked =
		!available ||
		submitting ||
		prompts.length > 0 ||
		(!!worktree && !validWorktreeName(worktree.name));
	const [caret, setCaret] = useState(input.length);
	const [dismissedToken, setDismissedToken] = useState<string | null>(null);
	const [picker, setPicker] = useState<"context" | "files" | null>(null);
	// The sign-in bar stands in for the error of a turn that needs one.
	const signedOut = !!useMissingLogin(agent).data?.length;
	const needsLogin = !!agent && !!error && !!login;
	const inputError = sendError ?? (needsLogin ? null : error);
	const queueSettling =
		pendingInputs.length > 0 &&
		pendingInputs.every((item) => item.state === "sending");
	const [revealSettling, setRevealSettling] = useState(false);
	if (!queueSettling && revealSettling) setRevealSettling(false);
	useEffect(() => {
		if (!queueSettling) return;
		const timer = setTimeout(() => setRevealSettling(true), 400);
		return () => clearTimeout(timer);
	}, [queueSettling]);
	const showQueue =
		pendingInputs.length > 0 && (!queueSettling || revealSettling);
	const textareaRef = useRef<HTMLTextAreaElement>(null);
	const uploadRef = useRef<HTMLInputElement>(null);
	const [composer, setComposer] = useState<HTMLDivElement | null>(null);
	const [filePickerButton, setFilePickerButton] =
		useState<HTMLButtonElement | null>(null);
	const chatSettings = useChatSettings();
	const navigateRef = useRef<(index: number) => void>(null);
	const turns = useMemo(() => buildTurns(entries), [entries]);

	const historyIdxRef = useRef<number | null>(null);
	const historyDraftRef = useRef("");

	const isActive = phase !== "idle";

	useEffect(() => {
		if (
			document.activeElement === document.body &&
			!matchMedia("(pointer: coarse)").matches
		)
			textareaRef.current?.focus();
	}, []);

	// setDraft replaces the composer text and keeps the tracked caret in sync;
	// every programmatic text change must go through it (or set both).
	const setDraft = useCallback(
		(text: string) => {
			draft.update({ text });
			setCaret(text.length);
		},
		[draft],
	);

	// Start empty so a seed delivered while switching from the workspace is applied
	// by the newly mounted chat panel, not mistaken for one it already consumed.
	const consumedSeed = useRef<number | undefined>(undefined);
	useEffect(() => {
		if (!seed || consumedSeed.current === seed.nonce) return;
		consumedSeed.current = seed.nonce;
		const current = draft.getSnapshot();
		draft.update({
			attachments: [
				...visibleAttachments(current.attachments),
				...(seed.attachments ?? []),
			],
		});
		setDraft(seed.text);
		if (seed.files?.length)
			draft.update({ files: [...new Set([...current.files, ...seed.files])] });
		historyIdxRef.current = null;
		textareaRef.current?.focus();
		onSeedConsumed?.(seed.nonce);
	}, [draft, onSeedConsumed, seed, setDraft]);

	const shownAttachments = visibleAttachments(attachments);

	const skillToken = slashTokenAt(input, caret);
	const tokenKey = skillToken
		? `${skillToken.start}:${skillToken.query}`
		: null;
	const [skillSelection, setSkillSelection] = useState<{
		token: string | null;
		index: number;
	}>({ token: tokenKey, index: 0 });
	const skillActive =
		skillSelection.token === tokenKey ? skillSelection.index : 0;
	const setSkillActive = (index: number) =>
		setSkillSelection({ token: tokenKey, index });

	const tokenOpen = !!skillToken;
	const skills = useChatCommands(
		sessionId,
		tokenOpen || picker === "context",
		skillToken ? skillToken.start > 0 : !!input,
	);
	const canCompact = useCanCompact(sessionId);

	const voiceBackend = workspaceClient().backendOf(sessionId ?? "");
	const catalogue = settings.models.map((m) => m.id).join();
	const voiceAvailable = useVoiceAvailable(
		voiceBackend,
		catalogue,
		"transcription",
	);
	const setTextAndCaret = (text: string, pos: number) => {
		draft.update({ text });
		setCaret(pos);
		requestAnimationFrame(() => {
			const ta = textareaRef.current;
			ta?.focus();
			ta?.setSelectionRange(pos, pos);
		});
	};
	const insertTranscript = (text: string) => {
		const value = draft.getSnapshot().text;
		const at = textareaRef.current?.selectionStart ?? value.length;
		const before = at > 0 && !/\s/.test(value[at - 1]) ? " " : "";
		const after = at < value.length && !/\s/.test(value[at]) ? " " : "";
		const insert = before + text + after;
		setTextAndCaret(
			value.slice(0, at) + insert + value.slice(at),
			at + insert.length,
		);
	};
	const voice = useVoiceInput({
		backend: voiceBackend,
		onText: insertTranscript,
		onError: (error) =>
			toast({
				title: "Voice input failed",
				description: error.message,
				tone: "error",
			}),
	});
	const conversationAvailable = useVoiceAvailable(
		voiceBackend,
		catalogue,
		"conversation",
	);
	const conversation = useConversation({
		backend: voiceBackend,
		owner: draftId ?? sessionId ?? "",
		getSession:
			onConversationSession ??
			(async () => {
				if (!sessionId || isDraft(sessionId))
					throw new Error("Open a chat before starting a voice conversation.");
				return sessionId;
			}),
		onError: (error) =>
			toast({
				title: "Voice conversation ended",
				description: error.message,
				tone: "error",
			}),
		onNotice: (message) =>
			toast({ title: "Voice conversation", description: message }),
	});
	const conversationActive = conversation.phase !== "idle";
	// With nothing to send, the send button starts a voice conversation instead.
	const startsVoice =
		conversationAvailable &&
		!worktree &&
		!conversationActive &&
		!hasDraft &&
		!editingQueueId;
	const spaceHold = useRef<{
		at: number;
		started: boolean;
		timer?: ReturnType<typeof setTimeout>;
	} | null>(null);
	useLayoutEffect(
		() => () => {
			clearTimeout(spaceHold.current?.timer);
			spaceHold.current = null;
		},
		[voiceBackend, draftId],
	);
	const endSpaceHold = (transcribe: boolean) => {
		const hold = spaceHold.current;
		if (!hold) return;
		spaceHold.current = null;
		clearTimeout(hold.timer);
		if (!hold.started) return;
		if (transcribe && Date.now() - hold.at >= SPACE_HOLD_MS) void voice.stop();
		else voice.cancel();
	};
	const handleVoiceKey = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
		if (conversationActive) return false;
		if (voice.phase === "recording") {
			e.preventDefault();
			// Another key ends a dictation, like releasing Space.
			if (!(e.key === " " && e.repeat)) {
				spaceHold.current = null;
				void voice.stop();
			}
			return true;
		}
		const plainSpace =
			e.key === " " && !e.shiftKey && !e.altKey && !e.metaKey && !e.ctrlKey;
		if (!plainSpace || !voiceAvailable || showSkills || voice.phase !== "idle")
			return false;
		if (e.repeat) {
			if (spaceHold.current) e.preventDefault();
			return true;
		}
		const ta = e.currentTarget;
		const atStart = ta.selectionStart === 0 && ta.selectionEnd === 0;
		const hold: NonNullable<typeof spaceHold.current> = {
			at: Date.now(),
			started: atStart,
		};
		spaceHold.current = hold;
		// Leading spaces do nothing, so at the start Space only dictates.
		if (atStart) {
			e.preventDefault();
			voice.start();
			return true;
		}
		hold.timer = setTimeout(() => {
			if (spaceHold.current !== hold) return;
			hold.started = true;
			const value = draft.getSnapshot().text;
			const c = ta.selectionStart;
			// The typed space separates the transcript unless it doubles one.
			if (c >= 2 && value[c - 1] === " " && value[c - 2] === " ")
				setTextAndCaret(value.slice(0, c - 1) + value.slice(c), c - 1);
			voice.start();
		}, SPACE_HOLD_MS);
		return false;
	};

	const skillQuery = skillToken ? skillToken.query.toLowerCase() : null;
	const skillMatches = useMemo(() => {
		if (skillQuery === null) return [];
		if (!skillQuery) return skills;
		return skills.filter(
			(s) =>
				s.name.toLowerCase().includes(skillQuery) ||
				(s.description ?? "").toLowerCase().includes(skillQuery),
		);
	}, [skills, skillQuery]);

	const activeSkill = Math.min(
		skillActive,
		Math.max(0, skillMatches.length - 1),
	);

	const showSkills =
		!picker && skillMatches.length > 0 && tokenKey !== dismissedToken;

	const history = useMemo(() => {
		const out: string[] = [];
		for (const e of entries) {
			const text = e.type === "user" ? e.content.trim() : "";
			if (text && out[out.length - 1] !== text) out.push(text);
		}
		return out;
	}, [entries]);

	// A new agent can allocate its chat before the first message. Keep the
	// composer centered through both creation and the first subscription.
	const [startupSettings, setStartupSettings] = useState(() =>
		isDraft(sessionId ?? "") ? settings : null,
	);
	const agentLoading =
		loading &&
		entries.length === 0 &&
		(startupSettings !== null || isDraft(sessionId ?? ""));
	// Keep the previous labels in place until the new agent reports its own
	// configuration. Only the live settings can be edited or sent.
	const pickerSettings =
		agentLoading && startupSettings ? startupSettings : settings;
	const transcriptView =
		loading && !agentLoading && entries.length === 0
			? "loading"
			: loadError && !signedOut
				? "error"
				: entries.length === 0 && phase === "idle"
					? "empty"
					: "entries";
	const scroll = useChatScroll(
		transcriptView === "entries",
		entries.at(-1),
		chatSettings,
	);

	const handleSubmit = async (
		intent?: TurnInputIntent,
		overrideText?: string,
	): Promise<boolean> => {
		if (!available || prompts.length) return false;
		const current = draft.getSnapshot();
		const text =
			(overrideText ?? current.text).trim() || linePrompt(current.attachments);
		if (
			(!text && current.images.length === 0 && current.files.length === 0) ||
			current.submitting
		) {
			return false;
		}
		const focus = compactFocus(text);
		if (
			focus !== null &&
			onCompact &&
			canCompact &&
			!current.editingQueueId &&
			current.files.length +
				current.images.length +
				visibleAttachments(current.attachments).length ===
				0
		) {
			if (!sessionId || isDraft(sessionId)) {
				toast({ title: "Nothing to compact yet" });
				return false;
			}
			return draft.submit(() => onCompact(focus));
		}
		const focused = document.activeElement;
		const interaction = scroll.interaction.current;
		const sent = await draft.submit(
			({ images, files, editingQueueId, attachments }) => {
				const selected = sentAttachments(text, attachments);
				const imageData =
					images.length > 0 ? images.map((i) => i.dataUrl) : undefined;
				if (editingQueueId && onUpdateQueued) {
					return onUpdateQueued(
						editingQueueId,
						text,
						files.length > 0 ? files : undefined,
						imageData,
						selected,
					);
				} else {
					const nextIntent = intent ?? (isActive ? "steer" : "follow_up");
					return onSend(
						text,
						files.length > 0 ? files : undefined,
						imageData,
						nextIntent,
						selected,
					);
				}
			},
		);
		if (!sent) return false;
		// A late send receipt must not override scrolling since the submit.
		if (
			!current.editingQueueId &&
			chatSettings.scrollOnSend &&
			scroll.interaction.current === interaction
		)
			scroll.jumpToLatest();
		historyIdxRef.current = null;
		historyDraftRef.current = "";
		if (
			document.activeElement === focused &&
			focused?.closest("[data-chat-composer]")
		)
			textareaRef.current?.focus();
		return true;
	};

	// selectSkill completes the slash token at the caret in place; only a lone
	// leading command without an input hint submits directly.
	const selectSkill = (s: ChatCommand) => {
		const tok = slashTokenAt(input, caret);
		if (!tok) return;

		const end = wordEndAt(input, caret);
		const whole = tok.start === 0 && end === input.length;
		const needsInput = !!s.input_hint;
		if (s.attachment)
			draft.update({
				attachments: [
					...(draft.getSnapshot().attachments ?? []).filter(
						(item) => item.label !== s.attachment!.label,
					),
					s.attachment,
				],
			});

		if (whole && !needsInput) {
			void handleSubmit(undefined, `/${s.name}`);
			return;
		}

		const insert = `/${s.name}`;
		const trailing = input.slice(end);
		const glue = trailing.startsWith(" ") ? "" : " ";
		draft.update({
			text: input.slice(0, tok.start) + insert + glue + trailing,
		});
		const pos = tok.start + insert.length + 1;
		setCaret(pos);
		requestAnimationFrame(() => {
			const ta = textareaRef.current;
			if (ta) {
				ta.focus();
				ta.setSelectionRange(pos, pos);
			}
		});
	};

	const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
		if (e.nativeEvent.isComposing) return;
		if (handleVoiceKey(e)) return;
		if (
			desktop &&
			(e.ctrlKey || e.metaKey) &&
			!e.altKey &&
			!e.shiftKey &&
			e.key.toLowerCase() === "u"
		) {
			e.preventDefault();
			uploadRef.current?.click();
			return;
		}
		if (showSkills) {
			switch (e.key) {
				case "ArrowDown":
					e.preventDefault();
					setSkillActive(Math.min(activeSkill + 1, skillMatches.length - 1));
					return;
				case "ArrowUp":
					e.preventDefault();
					setSkillActive(Math.max(activeSkill - 1, 0));
					return;
				case "Enter":
				case "Tab": {
					e.preventDefault();
					const s = skillMatches[activeSkill];
					if (s) selectSkill(s);
					return;
				}
				case "Escape":
					e.preventDefault();
					setDismissedToken(tokenKey);
					return;
			}
		}
		if (e.key === "Enter" && !e.shiftKey) {
			e.preventDefault();
			void handleSubmit(e.altKey ? "follow_up" : undefined);
		}
		if (e.key === "Escape" && conversationActive) {
			e.preventDefault();
			e.stopPropagation();
			conversation.stop();
			return;
		}
		if (e.key === "Escape" && isActive) {
			onCancel();
		}
		if (e.shiftKey || e.altKey || e.metaKey || e.ctrlKey) return;
		if (e.key === "ArrowUp" && !editingQueueId && history.length > 0) {
			const ta = e.currentTarget as HTMLTextAreaElement;
			if (ta.selectionStart !== ta.selectionEnd) return;
			const onFirstLine = atTextareaEdge(ta, "first");
			if (onFirstLine) {
				e.preventDefault();
				const navigating = historyIdxRef.current !== null;
				const idx = navigating
					? Math.max(0, (historyIdxRef.current as number) - 1)
					: history.length - 1;
				if (!navigating) historyDraftRef.current = input;
				historyIdxRef.current = idx;
				// Replacing the textarea value places the caret at the end.
				// A deferred selection would override the user's next edit.
				setDraft(history[idx]);
			}
		}
		if (e.key === "ArrowDown" && historyIdxRef.current !== null) {
			const ta = e.currentTarget as HTMLTextAreaElement;
			if (ta.selectionStart !== ta.selectionEnd) return;
			const onLastLine = atTextareaEdge(ta, "last");
			if (onLastLine) {
				e.preventDefault();
				const idx = (historyIdxRef.current as number) + 1;
				if (idx >= history.length) {
					historyIdxRef.current = null;
					setDraft(historyDraftRef.current);
				} else {
					historyIdxRef.current = idx;
					setDraft(history[idx]);
				}
			}
		}
	};

	const editPendingInput = (item: PendingTurnInput) => {
		const next = {
			text: item.text,
			files: item.files,
			images: item.images.map((dataUrl) => ({
				id: crypto.randomUUID(),
				dataUrl,
			})),
			attachments: item.attachments,
			editingQueueId: item.state === "queued" ? item.id : null,
		};
		if (next.editingQueueId) draft.beginQueueEdit(next);
		else draft.update(next);
		setCaret(item.text.length);
		textareaRef.current?.focus();
	};

	const addFiles = useAddFiles();
	const attachFiles = (paths: string[]) => {
		const { files } = draft.getSnapshot();
		const added = paths.filter((path) => !files.includes(path));
		if (added.length) draft.update({ files: [...files, ...added] });
	};

	const addFile = (path: string) => {
		attachFiles([path]);
		setPicker(null);
		textareaRef.current?.focus();
	};

	const addChat = ({ id, title }: ChatHit) => {
		const attachments = draft.getSnapshot().attachments ?? [];
		if (
			!attachments.some((item) => item.type === "chat" && item.resource === id)
		)
			draft.update({
				attachments: [
					...attachments,
					{
						type: "chat" as MessageAttachmentKind.Chat,
						label: title,
						resource: id,
					},
				],
			});
		setPicker(null);
		textareaRef.current?.focus();
	};

	const removeFile = (path: string) => {
		draft.update({
			files: draft.getSnapshot().files.filter((p) => p !== path),
		});
	};

	const removeAttachment = (attachment: MessageAttachment) => {
		draft.update({
			attachments: draft
				.getSnapshot()
				.attachments?.filter((item) => item !== attachment),
		});
	};

	const addImageFiles = async (fileList: FileList | File[]) => {
		const next: PendingImage[] = [];
		for (const f of Array.from(fileList)) {
			if (!f.type.startsWith("image/")) continue;
			try {
				const dataUrl = await processImage(f);
				next.push({ id: crypto.randomUUID(), dataUrl, name: f.name });
			} catch {}
		}
		if (next.length > 0)
			draft.update({ images: [...draft.getSnapshot().images, ...next] });
	};

	const removeImage = (id: string) => {
		draft.update({
			images: draft.getSnapshot().images.filter((i) => i.id !== id),
		});
	};

	const attachItems = async (items: DroppedItem[]) => {
		textareaRef.current?.focus();
		const images: File[] = [];
		const others: DroppedItem[] = [];
		for (const item of items) {
			if (item.file?.type.startsWith("image/")) images.push(item.file);
			else others.push(item);
		}
		if (images.length) void addImageFiles(images);
		if (others.length) attachFiles(await addFiles(others));
	};

	const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
		const items = e.clipboardData?.items;
		if (!items) return;
		const pasted: File[] = [];
		for (const item of items) {
			if (item.kind !== "file") continue;
			if (!item.type.startsWith("image/")) continue;
			const f = item.getAsFile();
			if (f) pasted.push(f);
		}
		if (pasted.length === 0) return;
		e.preventDefault();
		void addImageFiles(pasted);
	};

	const selectMode = (mode: string) => {
		void setSettings({ mode }).catch((error) =>
			toast({
				title: "Could not change mode",
				description: String(error),
				tone: "error",
			}),
		);
	};
	const changeUnattended = (unattended: boolean) => {
		void setSettings({ unattended }).catch((error) =>
			toast({
				title: "Could not change unattended setting",
				description: String(error),
				tone: "error",
			}),
		);
	};
	const folderPicker = workspace?.name && (
		<ComposerFolderPicker
			workspace={workspace}
			onChangeFolder={
				(available || agentLoading) &&
				entries.length === 0 &&
				phase === "idle" &&
				pendingInputs.length === 0 &&
				prompts.length === 0 &&
				!conversationActive &&
				!submitting
					? onChangeFolder
					: undefined
			}
			onBrowseFiles={onBrowseFiles}
			onTerminal={desktop?.onInstructions ? desktop.onTerminal : undefined}
			switching={switchingFolder}
		/>
	);
	const starting =
		transcriptView === "empty" && !showQueue && !prompts.length && !incomplete;
	const [worktreeMenu, setWorktreeMenu] = useState(false);
	const { names: localBranches } = useLocalBranches(
		!!(desktop?.git?.head && starting),
	);
	const enableWorktree = () => {
		const base =
			["main", "master"].find((name) => localBranches.includes(name)) ??
			desktop?.git?.branch ??
			"";
		draft.update({
			worktree: { base, name: "task-" + crypto.randomUUID().slice(0, 8) },
		});
	};
	const historyView = (
		<div
			data-chat-history
			role="region"
			aria-label="Chat history"
			tabIndex={transcriptView === "entries" ? 0 : -1}
			onKeyDown={(event) => {
				// A native animated jump can stop midway when virtual rows
				// are measured. Leave nested tool and code controls alone.
				if (event.target !== event.currentTarget || event.shiftKey) return;
				if (event.key === "Home") {
					event.preventDefault();
					scroll.navigate(() => scroll.writeTop(0));
				} else if (event.key === "End") {
					event.preventDefault();
					scroll.jumpToLatest();
				}
			}}
			className="h-full overflow-x-hidden overflow-y-auto overscroll-y-none [overflow-anchor:none]"
			ref={scroll.container}
		>
			{transcriptView === "loading" ? (
				<div className="h-full flex items-center justify-center">
					<Loader2 size={16} className="text-fg-dim animate-spin" />
				</div>
			) : transcriptView === "error" ? (
				<div className="h-full flex items-center justify-center">
					<div className="max-w-sm px-4 text-center text-[13px] text-danger break-words">
						{loadError}
					</div>
				</div>
			) : transcriptView === "empty" ? null : (
				<div
					className="chat-column chat-transcript mx-auto w-full"
					ref={scroll.content}
				>
					<VirtualTurns
						navigateRef={desktop ? navigateRef : undefined}
						settings={chatSettings}
						turns={turns}
						phase={phase}
						scroll={scroll}
						onOpenFile={onOpenFile}
					/>
					{desktop && <TaskProgress session={desktop} />}
					{isActive && (
						<PhaseIndicator
							key={turns.at(-1)?.key}
							waiting={prompts.length > 0}
						/>
					)}
				</div>
			)}
		</div>
	);
	return (
		<div
			data-session-start={starting || undefined}
			style={chatStyle(chatSettings)}
			className="chat-panel relative flex h-full flex-col overflow-hidden bg-bg"
		>
			<ScrollSnapshot phase={phase} settings={chatSettings} scroll={scroll} />
			<FileDropZone
				label="Drop to attach"
				accepts={attachable}
				onDrop={(data) => {
					const path = draggedWorkspaceFile(data);
					if (path) addFile(path);
					else void attachItems(droppedItems(data));
				}}
			/>
			{agent && (
				<AgentLogin
					key={agent}
					agent={agent}
					refused={needsLogin ? login : undefined}
					onDismiss={onDismissError}
					onSignedIn={onSignedIn}
				/>
			)}
			<div className={starting ? "hidden" : "relative min-h-0 flex-1"}>
				{desktop && sessionId && !isDraft(sessionId) ? (
					<DesktopMessages
						chat={sessionId}
						onFork={desktop.onFork}
						onReuse={(text) => {
							const before = draft.getSnapshot().text;
							const next = before ? before + "\n" + text : text;
							historyIdxRef.current = null;
							setTextAndCaret(next, next.length);
						}}
						turns={turns}
						onJump={(index) => navigateRef.current?.(index)}
					>
						{historyView}
					</DesktopMessages>
				) : (
					historyView
				)}
				{scroll.showJump && (
					<button
						type="button"
						className="absolute bottom-3 left-1/2 flex size-9 -translate-x-1/2 items-center justify-center rounded-full border border-border-strong bg-bg-surface text-fg shadow-md hover:bg-bg-hover"
						title="Jump to latest"
						onClick={scroll.jumpToLatest}
					>
						<ArrowDown size={18} />
						{scroll.unread && (
							<span className="absolute top-0 right-0 size-2 rounded-full bg-info" />
						)}
						<span className="sr-only">
							{scroll.unread ? "New output · Jump to latest" : "Jump to latest"}
						</span>
					</button>
				)}
			</div>

			<div className="chat-dock z-20 shrink-0 overflow-y-auto">
				<div className="chat-column mx-auto w-full">
					{starting && (
						<div className="session-greeting relative text-center">
							{desktop ? (
								<h1>What’s up next?</h1>
							) : (
								<h1 aria-label="WINGMAN">
									<span aria-hidden="true">{sessionWordmark}</span>
								</h1>
							)}
							<img
								src="/wingman.png"
								alt=""
								className="absolute -bottom-1 right-6 size-14"
							/>
						</div>
					)}
					{activity && (
						<div
							role="status"
							className="mb-2 truncate text-[12px] text-fg-muted"
							title={activity}
						>
							{activity}
						</div>
					)}
					{showQueue && (
						<TurnQueue
							items={pendingInputs}
							onEdit={editPendingInput}
							onRemove={onRemoveQueued}
							onClear={onClearQueue}
						/>
					)}
					{incomplete && !isActive && (
						<IncompleteTurnNotice
							key={sessionId}
							disabled={blocked || pendingInputs.length > 0}
							onContinue={() =>
								onSend(
									"Continue the unfinished task from the saved conversation. Check what was already completed and avoid repeating it.",
									undefined,
									undefined,
									"follow_up",
								)
							}
						/>
					)}
					{inputError && (
						<div
							role="alert"
							className="mb-1.5 flex items-start gap-2 rounded border border-danger/40 bg-danger/5 px-2 py-1 text-[11px] text-danger"
						>
							<span className="min-w-0 flex-1 break-words">{inputError}</span>
							<button
								type="button"
								className="shrink-0 opacity-70 hover:opacity-100"
								onClick={() => {
									draft.dismissError();
									onDismissError?.();
								}}
								aria-label="Dismiss error"
							>
								<X size={12} />
							</button>
						</div>
					)}
					{prompts.length > 0 && onPromptReply && (
						<>
							{prompts.map((prompt) => (
								<PromptBar
									key={prompt.id}
									prompt={prompt}
									available={available}
									voiceBackend={
										voiceAvailable &&
										voice.phase === "idle" &&
										!conversationActive
											? voiceBackend
											: undefined
									}
									onReply={(reply) => onPromptReply(prompt.id, reply)}
								/>
							))}
						</>
					)}
					{
						<div
							ref={setComposer}
							data-chat-composer
							onKeyDown={(event) => {
								if (
									event.key === "Escape" &&
									!event.defaultPrevented &&
									conversationActive &&
									event.currentTarget.contains(event.target as Node)
								) {
									event.preventDefault();
									event.stopPropagation();
									conversation.stop();
								}
							}}
							className="relative"
						>
							<div data-composer-surface>
								{editingQueueId && (
									<div className="flex items-center justify-between px-2.5 pt-2 text-[10px] text-warning font-mono">
										<span>Editing queued message</span>
										<button
											type="button"
											className="text-fg-dim hover:text-fg"
											onClick={() => draft.cancelQueueEdit()}
										>
											Cancel
										</button>
									</div>
								)}
								{showSkills && (
									<CommandPicker
										anchor={composer}
										skills={skillMatches}
										active={activeSkill}
										onSelect={selectSkill}
										onHover={setSkillActive}
										onClose={() => setDismissedToken(tokenKey)}
									/>
								)}
								{files.length + shownAttachments.length > 0 && (
									<div className="flex max-h-[30dvh] flex-wrap items-start gap-1.5 overflow-auto px-2.5 pt-2">
										{files.map((p) => {
											const name = p.split("/").pop() || p;
											return (
												<span
													key={p}
													className="group flex items-center gap-1 px-1.5 py-0.5 rounded bg-bg-active text-[11px] text-fg-muted font-mono"
													title={p}
												>
													<span className="truncate max-w-[180px]">{name}</span>
													<button
														type="button"
														className="text-fg-dim hover:text-fg cursor-pointer"
														onClick={() => removeFile(p)}
														aria-label="Remove file"
													>
														<X size={10} />
													</button>
												</span>
											);
										})}
										{shownAttachments.map((attachment, i) => (
											<AttachmentChip
												key={`attachment-${i}`}
												attachment={attachment}
											>
												<button
													type="button"
													className="text-fg-dim hover:text-fg cursor-pointer"
													onClick={() => removeAttachment(attachment)}
													aria-label="Remove attachment"
												>
													<X size={10} />
												</button>
											</AttachmentChip>
										))}
									</div>
								)}

								{images.length > 0 && (
									<div className="flex flex-wrap gap-1.5 px-2.5 pt-2">
										{images.map((img) => (
											<span
												key={img.id}
												className="group relative inline-flex items-center rounded overflow-hidden bg-bg-active"
												title={img.name || "image"}
											>
												<img
													src={img.dataUrl}
													alt={img.name || "image"}
													className="block w-12 h-12 object-cover"
												/>
												<button
													type="button"
													className="absolute top-0.5 right-0.5 w-4 h-4 flex items-center justify-center rounded-full bg-bg/80 text-fg-dim hover:text-fg cursor-pointer"
													onClick={() => removeImage(img.id)}
													aria-label="Remove image"
												>
													<X size={10} />
												</button>
											</span>
										))}
									</div>
								)}

								<div className="composer-entry">
									<textarea
										ref={textareaRef}
										autoFocus
										className="chat-composer-textarea field-sizing-content w-full min-w-0 appearance-none bg-transparent text-fg resize-none leading-normal placeholder:text-fg-dim max-h-[40vh] overflow-y-auto"
										value={input}
										onChange={(e) => {
											historyIdxRef.current = null;
											draft.update({ text: e.target.value });
											setCaret(e.target.selectionStart);
										}}
										onSelect={(e) =>
											setCaret((e.target as HTMLTextAreaElement).selectionStart)
										}
										onKeyDown={handleKeyDown}
										onKeyUp={(e) => {
											if (e.key === " ") endSpaceHold(true);
										}}
										onBlur={() => endSpaceHold(true)}
										onPaste={handlePaste}
										data-dictation={voiceAvailable ? voice.phase : undefined}
										placeholder={placeholder}
										rows={1}
									/>
									<div className="composer-context flex items-center">
										<div className="relative flex shrink-0 items-center">
											<button
												ref={setFilePickerButton}
												type="button"
												className="toolbar-button cursor-pointer"
												onClick={() =>
													setPicker(
														picker ? null : desktop ? "context" : "files",
													)
												}
												aria-expanded={!!picker}
												aria-haspopup={desktop ? "menu" : "dialog"}
												title="Add context"
											>
												<Plus size={18} />
											</button>
											{picker === "context" && desktop && (
												<ContextMenu
													anchor={filePickerButton}
													starting={starting}
													settings={pickerSettings}
													disabled={agentLoading || submitting}
													onClose={() => setPicker(null)}
													onUpload={() => uploadRef.current?.click()}
													onFolder={
														desktop.onInstructions ? addFile : undefined
													}
													onFind={() => setPicker("files")}
													onCommands={() => {
														if (!skills.length) {
															toast({
																title: input
																	? "No inline skills available"
																	: "No commands or skills available in this session",
															});
															textareaRef.current?.focus();
															return;
														}
														setDismissedToken(null);
														if (skillToken) setTextAndCaret(input, caret);
														else {
															const text =
																input +
																(input && !/\s$/.test(input) ? " /" : "/");
															setTextAndCaret(text, text.length);
														}
													}}
													onSelectMode={selectMode}
													onUnattendedChange={changeUnattended}
													onIntegrations={desktop.onIntegrations}
												/>
											)}
											{picker === "files" && (
												<FilePicker
													anchor={filePickerButton}
													chat={sessionId}
													onSelect={addFile}
													onSelectChat={addChat}
													onClose={() => setPicker(null)}
													onUpload={() => {
														setPicker(null);
														uploadRef.current?.click();
													}}
												/>
											)}
										</div>
										<input
											ref={uploadRef}
											type="file"
											accept={desktop ? undefined : "image/*"}
											multiple
											className="hidden"
											onChange={(e) => {
												if (e.target.files)
													void attachItems(
														Array.from(e.target.files, (file) => ({ file })),
													);
												e.target.value = "";
											}}
										/>
									</div>

									{/* Send stays right-most; run-only controls appear to its left so nothing visible moves. */}
									<div className="composer-actions flex shrink-0 items-center gap-1">
										{isActive && !editingQueueId && hasDraft && (
											<button
												type="button"
												className={composerIconButton}
												disabled={blocked}
												onClick={() => void handleSubmit("follow_up")}
												title="Queue after current turn (Alt+Enter)"
												aria-label="Queue after current turn (Alt+Enter)"
											>
												<ListEnd size={14} />
											</button>
										)}
										{isActive && (
											<button
												type="button"
												className={composerIconButton}
												title="Stop (Esc)"
												aria-label="Stop (Esc)"
												disabled={!available}
												onClick={() => onCancel()}
											>
												<Square size={11} fill="currentColor" />
											</button>
										)}
										{conversationActive && (
											// Read out for screen readers; the meter and icons show it.
											<span role="status" className="sr-only">
												{conversation.phase === "connecting"
													? "Connecting…"
													: conversation.muted
														? "Muted"
														: conversation.phase === "speaking"
															? "Speaking…"
															: "Listening…"}
											</span>
										)}
										{conversation.phase === "connecting" && (
											<span className="flex h-7 w-7 items-center justify-center text-fg-muted">
												<Loader2 size={14} className="animate-spin" />
											</span>
										)}
										{conversationActive &&
											conversation.phase !== "connecting" && (
												// The level meter is the mute button; hovering shows what a click does.
												<button
													type="button"
													className={`group ${composerIconButton}`}
													onMouseDown={(e) => e.preventDefault()}
													onClick={(e) => {
														if (!composer?.contains(document.activeElement))
															e.currentTarget.focus({ preventScroll: true });
														conversation.toggleMuted();
													}}
													aria-label={
														conversation.muted
															? "Unmute microphone"
															: "Mute microphone"
													}
													title={
														conversation.muted
															? "Unmute microphone"
															: "Mute microphone"
													}
												>
													{!conversation.muted && (
														<span className="group-hover:hidden group-focus-visible:hidden">
															<VoiceMeter level={conversation.level} />
														</span>
													)}
													<MicOff
														size={14}
														className={
															conversation.muted
																? undefined
																: "hidden group-hover:block group-focus-visible:block"
														}
													/>
												</button>
											)}
										{conversationActive && (
											<button
												type="button"
												className={composerIconButton}
												onMouseDown={(e) => e.preventDefault()}
												onClick={conversation.stop}
												aria-label="End voice conversation"
												title="End voice conversation · Esc"
											>
												<PhoneOff size={14} />
											</button>
										)}
										{desktop &&
											voiceAvailable &&
											!conversationActive &&
											voice.phase !== "transcribing" && (
												<button
													type="button"
													className={composerIconButton}
													title={
														voice.phase === "recording"
															? "Finish dictation"
															: "Dictate (hold Space)"
													}
													onMouseDown={(e) => e.preventDefault()}
													onClick={() => {
														textareaRef.current?.focus();
														if (voice.phase === "recording") void voice.stop();
														else voice.start();
													}}
												>
													{voice.phase === "recording" ? (
														<Square size={12} fill="currentColor" />
													) : (
														<Mic size={17} />
													)}
												</button>
											)}
										{voice.phase !== "idle" && (
											<span
												role="status"
												className="flex h-7 w-7 items-center justify-center text-fg-muted"
											>
												<span className="sr-only">
													{voice.phase === "recording"
														? "Listening…"
														: "Transcribing…"}
												</span>
												{voice.phase === "recording" ? (
													<VoiceMeter level={voice.level} />
												) : (
													<Loader2 size={14} className="animate-spin" />
												)}
											</span>
										)}
										<button
											type="button"
											hidden={
												!!desktop &&
												((isActive && !hasDraft) || voice.phase !== "idle")
											}
											data-send={startsVoice ? "voice" : "text"}
											className="flex h-7 w-7 items-center justify-center rounded-full bg-fg text-bg transition-colors hover:bg-fg-muted disabled:bg-bg-active disabled:text-fg-dim"
											// Starting voice keeps focus in the composer so Esc can end it.
											onMouseDown={
												startsVoice ? (e) => e.preventDefault() : undefined
											}
											onClick={() => {
												if (!startsVoice) return void handleSubmit();
												if (!matchMedia("(pointer: coarse)").matches)
													textareaRef.current?.focus({ preventScroll: true });
												endSpaceHold(false);
												voice.cancel();
												void conversation.start();
											}}
											disabled={startsVoice ? !available : blocked || !hasDraft}
											title={
												startsVoice
													? "Start voice conversation"
													: editingQueueId
														? "Update queued message (Enter)"
														: isActive
															? "Steer current turn (Enter) · Queue with Alt+Enter"
															: "Send (Enter)"
											}
										>
											{startsVoice ? (
												desktop ? (
													<AudioLines size={17} />
												) : (
													<Headphones size={16} />
												)
											) : (
												<ArrowUp size={16} />
											)}
										</button>
									</div>
								</div>
							</div>
							<div
								data-composer-settings
								className="mt-1 flex min-w-0 items-center"
							>
								{desktop && folderPicker}
								<AgentPicker
									desktop={!!desktop}
									loading={agentLoading}
									currentId={
										sessionId
											? workspaceClient().backendOf(sessionId)
											: undefined
									}
									onSelect={(id, device) => {
										if (!entries.length) setStartupSettings(pickerSettings);
										onSelectBackend(id, device);
									}}
									newChat={
										entries.length > 0 ||
										phase !== "idle" ||
										pendingInputs.length > 0
									}
									disabled={submitting}
									modes={pickerSettings.modes}
									mode={pickerSettings.mode}
									unattended={pickerSettings.unattended}
									onSelectMode={selectMode}
									onUnattendedChange={changeUnattended}
								/>
								{!desktop && folderPicker}
								{desktop && (desktop.git?.head || worktree) && (
									<WorktreePicker
										session={desktop}
										target={worktree}
										starting={starting}
										disabled={submitting || switchingFolder}
										onChange={(worktree) => draft.update({ worktree })}
										enable={enableWorktree}
										onRequestBranch={(branch) => {
											const request =
												"Switch this workspace to the Git branch " +
												JSON.stringify(branch) +
												". Preserve any uncommitted changes.";
											setDraft([input, request].filter(Boolean).join("\n"));
											requestAnimationFrame(() => textareaRef.current?.focus());
										}}
										open={worktreeMenu}
										setOpen={setWorktreeMenu}
									/>
								)}
								<ModelPicker
									settings={pickerSettings}
									disabled={agentLoading}
									setSettings={setSettings}
									retryModels={retryModels}
								/>
								{desktop && <UsageIndicator meter {...desktop.usage} />}
							</div>
							{starting && desktop && (
								<SessionStart
									session={desktop}
									worktree={worktree}
									onEnable={() => {
										if (worktree) setWorktreeMenu(true);
										else {
											enableWorktree();
											textareaRef.current?.focus();
										}
									}}
									disabled={submitting}
								/>
							)}
						</div>
					}
				</div>
			</div>
		</div>
	);
}

// One indicator per turn, independent of the last response part or its disclosure.
function PhaseIndicator({ waiting }: { waiting: boolean }) {
	const [verb] = useState(sampleSpinnerVerb);

	const [clock, setClock] = useState(() => {
		const startedAt = Date.now();
		return { startedAt, now: startedAt };
	});
	useEffect(() => {
		const id = setInterval(() => {
			setClock((prev) => ({ ...prev, now: Date.now() }));
		}, 1000);
		return () => clearInterval(id);
	}, []);

	// The question or approval card explains what happens next. Keep the
	// timer mounted so answering does not reset the turn's elapsed time.
	if (waiting) return null;
	const elapsed = Math.max(0, Math.floor((clock.now - clock.startedAt) / 1000));

	return (
		<div
			data-chat-working
			role="status"
			aria-label="Working"
			className="mb-3 flex items-baseline gap-2 py-[3px] chat-detail"
		>
			<span className="text-shimmer">{verb}…</span>
			<span aria-hidden="true" className="text-fg-dim tabular-nums">
				{formatElapsed(elapsed)} · esc to interrupt
			</span>
		</div>
	);
}
