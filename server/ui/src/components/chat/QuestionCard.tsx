import {
	ArrowUp,
	Check,
	ChevronLeft,
	ChevronRight,
	CircleDot,
	Loader2,
	Mic,
	Square,
} from "lucide-react";
import { type RefObject, useId, useRef, useState } from "react";
import { useVoiceInput } from "../../hooks/useVoiceInput";
import type { PromptField, PromptReply } from "../../types/protocol";
import type { PendingPrompt } from "../../types/session";
import { useToast } from "../ui/Feedback";

type Answer = { choices: string[]; text: string; invalid?: boolean };

function initialAnswer(field: PromptField): Answer {
	const value = field.default;
	const options = field.enum;
	if (options?.length) {
		const choices = (
			Array.isArray(value) ? value : value == null ? [] : [value]
		)
			.map(String)
			.filter((item) => options.includes(item));
		return {
			choices: field.multiple ? choices : choices.slice(0, 1),
			text: "",
		};
	}
	return { choices: [], text: value == null ? "" : String(value) };
}

function answerValue(field: PromptField, answer: Answer) {
	const text = answer.text.trim();
	if (field.multiple) {
		const values = text ? [...answer.choices, text] : answer.choices;
		return values.length ? values : undefined;
	}
	const value = text || answer.choices[0];
	if (value === undefined) return undefined;
	if (field.type === "boolean") return value === "true";
	if (field.type === "number" || field.type === "integer") return Number(value);
	return value;
}

const actionClass =
	"inline-flex min-h-8 shrink-0 items-center justify-center rounded-lg px-2 text-[13px] text-fg-muted transition-colors enabled:hover:bg-bg-active enabled:hover:text-fg disabled:opacity-35";
const rowClass =
	"flex w-full min-w-0 gap-2.5 rounded-xl px-2.5 py-2 text-left transition-colors hover:bg-bg-active focus-within:bg-bg-active";

function ChoiceKey({ index, selected }: { index: number; selected?: boolean }) {
	return (
		<span
			aria-hidden="true"
			className={`flex size-7 shrink-0 items-center justify-center rounded-lg text-[13px] ${selected ? "bg-fg text-bg" : "bg-fg/[0.065] text-fg-dim"}`}
		>
			{selected ? (
				<Check size={15} />
			) : index < 26 ? (
				String.fromCharCode(65 + index)
			) : (
				index + 1
			)}
		</span>
	);
}

export function QuestionCard({
	ref,
	prompt,
	available,
	voiceBackend,
	onReply,
}: {
	ref: RefObject<HTMLFieldSetElement | null>;
	prompt: PendingPrompt;
	available: boolean;
	voiceBackend?: string;
	onReply: (reply: PromptReply) => void;
}) {
	const fields = prompt.fields ?? [];
	const [answers, setAnswers] = useState(() => fields.map(initialAnswer));
	const [index, setIndex] = useState(0);
	const field = fields[index];
	const answer = answers[index];
	const input = useRef<HTMLInputElement>(null);
	const titleId = useId();
	const multiplePages = fields.length > 1;
	const options = field?.enum ?? [];
	const singleChoice = options.length > 0 && !field.multiple;
	const instant = !multiplePages && singleChoice;
	const canType = !options.length || !field.strict;
	const last = index === fields.length - 1;
	const answered = (f: PromptField, i: number) =>
		!answers[i].invalid &&
		(!f.required || answerValue(f, answers[i]) !== undefined);
	const complete = fields.every(answered);
	const canAdvance = !field || answered(field, index);

	const message = prompt.message.trim();
	const description =
		field?.description === field?.name ? undefined : field?.description?.trim();
	const title =
		field?.title?.trim() || description || message || field?.name || "Question";
	const details = [description, message].filter(
		(text, i, all) => text && text !== title && all.indexOf(text) === i,
	);

	const update = (next: Answer) => {
		setAnswers(answers.map((current, i) => (i === index ? next : current)));
	};
	const toast = useToast();
	const voice = useVoiceInput({
		backend: voiceBackend ?? "",
		onText: (text) => {
			update({
				...answer,
				text: [answer.text.trimEnd(), text].filter(Boolean).join(" "),
			});
			input.current?.focus();
		},
		onError: (error) =>
			toast({
				title: "Voice input failed",
				description: error.message,
				tone: "error",
			}),
	});
	const dictating = voice.phase !== "idle";
	const goTo = (page: number) => {
		if (page < 0 || page >= fields.length) return;
		setIndex(page);
		// Keep letter shortcuts scoped to the card after replacing its controls.
		ref.current?.focus({ preventScroll: true });
	};
	const submit = () => {
		if (!complete || dictating) return;
		// Field names come from the agent, including names like "__proto__".
		const content: Record<string, unknown> = Object.create(null);
		fields.forEach((f, i) => {
			const value = answerValue(f, answers[i]);
			if (value !== undefined) content[f.name] = value;
		});
		onReply({ action: "accept", content });
	};
	const choose = (value: string) => {
		if (instant) {
			onReply({ action: "accept", content: { [field.name]: value } });
			return;
		}
		if (field.multiple) {
			const choices = answer.choices.includes(value)
				? answer.choices.filter((v) => v !== value)
				: [...answer.choices, value];
			update({ ...answer, choices });
		} else {
			const clear =
				!field.required && !answer.text && answer.choices[0] === value;
			update({ choices: clear ? [] : [value], text: "" });
			if (!clear && !last) goTo(index + 1);
		}
	};
	const proceed = () => {
		if (dictating || !canAdvance) return;
		if (multiplePages && !last) goTo(index + 1);
		else submit();
	};

	return (
		<fieldset
			ref={ref}
			disabled={!available}
			data-prompt
			role="group"
			aria-label="Question · Alt+A to focus"
			tabIndex={-1}
			onKeyDown={(event) => {
				if (
					!available ||
					dictating ||
					event.nativeEvent.isComposing ||
					event.repeat ||
					event.metaKey ||
					event.ctrlKey ||
					event.altKey ||
					(event.target as Element).closest("input, textarea, select")
				)
					return;
				const key = event.key.toUpperCase();
				if (multiplePages && (key === "ARROWLEFT" || key === "ARROWRIGHT")) {
					event.preventDefault();
					if (key === "ARROWLEFT") goTo(index - 1);
					else if (canAdvance) goTo(index + 1);
				} else if (/^[A-Z]$/.test(key)) {
					const i = key.charCodeAt(0) - 65;
					if (i < options.length) choose(options[i]);
					else if (options.length && i === options.length && canType)
						input.current?.focus();
					else return;
					event.preventDefault();
				}
			}}
			className="question-card min-w-0 rounded-2xl text-fg focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-warning"
		>
			<div className="mb-3 flex items-center gap-1.5 px-1 text-warning">
				<CircleDot size={16} aria-hidden="true" />
				<span className="rounded-full bg-warning/10 px-2 py-0.5 text-xs font-medium">
					Needs your input
				</span>
			</div>
			<div className="rounded-2xl border border-border-strong bg-bg-input p-1.5">
				<div
					key={field?.name}
					className="question-body overflow-y-auto overscroll-contain wrap-anywhere"
				>
					<div
						className="px-2.5 pt-1.5 pb-2.5"
						aria-live="polite"
						aria-atomic="true"
					>
						<h3 id={titleId} className="whitespace-pre-wrap">
							{title}
						</h3>
						{details.map((text) => (
							<p
								key={text}
								className="chat-detail mt-1 whitespace-pre-wrap text-fg-dim"
							>
								{text}
							</p>
						))}
						{field?.multiple && (
							<p className="chat-detail mt-1 text-fg-dim">
								Select all that apply
							</p>
						)}
					</div>
					{options.map((option, i) => {
						const selected =
							answer.choices.includes(option) &&
							(field.multiple || !answer.text.trim());
						const detail = field.enum_descriptions?.[i];
						return (
							<button
								key={option}
								type="button"
								disabled={dictating}
								className={`${rowClass} items-start ${selected ? "bg-bg-active" : ""}`}
								aria-pressed={instant ? undefined : selected}
								aria-keyshortcuts={
									i < 26 ? String.fromCharCode(65 + i) : undefined
								}
								onClick={() => choose(option)}
							>
								<ChoiceKey index={i} selected={selected} />
								<span className="min-w-0 self-center">
									<span className="block">
										{field.enum_labels?.[i] || option}
									</span>
									{detail && (
										<span className="chat-detail mt-0.5 block text-fg-dim">
											{detail}
										</span>
									)}
								</span>
							</button>
						);
					})}
					{field && canType && (
						<AnswerInput
							ref={input}
							label={titleId}
							field={field}
							value={answer.text}
							invalid={answer.invalid}
							voice={voiceBackend ? voice : undefined}
							onChange={(text, invalid) => update({ ...answer, text, invalid })}
							onEnter={proceed}
							inlineAction={
								instant
									? "Send answer"
									: singleChoice && !last
										? "Use answer"
										: undefined
							}
						/>
					)}
				</div>
				<div className="mt-1 flex flex-wrap items-center gap-1 px-0.5 text-fg-dim">
					{multiplePages && (
						<div className="flex items-center">
							<button
								type="button"
								className={actionClass}
								aria-label="Previous question"
								disabled={index === 0 || dictating}
								onClick={() => goTo(index - 1)}
							>
								<ChevronLeft size={15} />
							</button>
							<span className="text-[13px] tabular-nums">
								{index + 1} of {fields.length}
							</span>
							<button
								type="button"
								className={actionClass}
								aria-label="Next question"
								disabled={last || !canAdvance || dictating}
								onClick={() => goTo(index + 1)}
							>
								<ChevronRight size={15} />
							</button>
						</div>
					)}
					<div className="ml-auto flex items-center gap-1">
						<button
							type="button"
							className={actionClass}
							disabled={dictating}
							onClick={() => onReply({ action: "decline" })}
						>
							{multiplePages ? "Skip all" : "Skip"}
						</button>
						{(!singleChoice || (multiplePages && last)) && (
							<button
								type="button"
								className="min-h-8 rounded-lg bg-fg px-3 text-[13px] font-medium text-bg enabled:hover:bg-fg-muted disabled:opacity-40"
								disabled={
									dictating ||
									(multiplePages && !last ? !canAdvance : !complete)
								}
								onClick={proceed}
							>
								{!fields.length ? "Accept" : !last ? "Next" : "Submit"}
							</button>
						)}
					</div>
				</div>
			</div>
		</fieldset>
	);
}

function AnswerInput({
	ref,
	label,
	field,
	value,
	invalid,
	voice,
	onChange,
	onEnter,
	inlineAction,
}: {
	ref: RefObject<HTMLInputElement | null>;
	label: string;
	field: PromptField;
	value: string;
	invalid?: boolean;
	voice?: ReturnType<typeof useVoiceInput>;
	onChange: (value: string, invalid?: boolean) => void;
	onEnter: () => void;
	inlineAction?: string;
}) {
	const count = field.enum?.length ?? 0;
	const numeric = field.type === "integer" || field.type === "number";
	if (field.type === "boolean" && !count)
		return (
			<select
				aria-labelledby={label}
				className="w-full rounded-lg bg-bg-surface px-2.5 py-2"
				value={value}
				onChange={(e) => onChange(e.target.value)}
			>
				<option value="">Choose an answer</option>
				<option value="true">Yes</option>
				<option value="false">No</option>
			</select>
		);
	const listening = voice?.phase === "recording";
	return (
		<>
			<div
				className={`${rowClass} items-center ${!count ? "bg-bg-surface" : ""}`}
			>
				{count > 0 && <ChoiceKey index={count} selected={!!value.trim()} />}
				<input
					ref={ref}
					type={numeric ? "number" : "text"}
					step={numeric ? "any" : undefined}
					className="min-w-0 flex-1 bg-transparent py-1 outline-none placeholder:text-fg-dim"
					placeholder={count ? "Something else" : "Type your answer…"}
					aria-label={count ? "Something else" : undefined}
					aria-labelledby={count ? undefined : label}
					aria-invalid={invalid}
					value={value}
					onChange={({ currentTarget: el }) =>
						onChange(
							el.value,
							el.validity.badInput ||
								(field.type === "integer" &&
									el.value !== "" &&
									!Number.isInteger(el.valueAsNumber)),
						)
					}
					onKeyDown={(event) => {
						if (
							event.key !== "Enter" ||
							event.nativeEvent.isComposing ||
							event.shiftKey
						)
							return;
						event.preventDefault();
						event.stopPropagation();
						if (!inlineAction || value.trim()) onEnter();
					}}
				/>
				{voice && !numeric && (
					<button
						type="button"
						aria-label={
							listening
								? "Stop dictating answer"
								: voice.phase === "transcribing"
									? "Transcribing answer"
									: "Dictate answer"
						}
						className="flex size-7 shrink-0 items-center justify-center rounded-lg text-fg-muted hover:bg-bg-hover hover:text-fg"
						disabled={voice.phase === "transcribing"}
						onClick={() => (listening ? void voice.stop() : voice.start())}
					>
						{listening ? (
							<Square size={14} fill="currentColor" />
						) : voice.phase === "transcribing" ? (
							<Loader2 size={16} className="animate-spin" />
						) : (
							<Mic size={17} />
						)}
					</button>
				)}
				{inlineAction && (
					<button
						className="flex size-7 shrink-0 items-center justify-center rounded-lg text-fg enabled:hover:bg-bg-hover disabled:opacity-35"
						type="button"
						aria-label={inlineAction}
						disabled={!value.trim() || (!!voice && voice.phase !== "idle")}
						onClick={onEnter}
					>
						<ArrowUp size={18} />
					</button>
				)}
			</div>
			{invalid && (
				<p role="alert" className="chat-detail px-2.5 pt-1 text-danger">
					{field.type === "integer"
						? "Enter a whole number."
						: "Enter a number."}
				</p>
			)}
		</>
	);
}
