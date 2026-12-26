import { ArrowUp, X } from "lucide-react";
import {
	useRef,
	useEffect,
	useState,
	useSyncExternalStore,
	type RefObject,
	type ReactNode,
} from "react";
import { lineLabel } from "../state/lineRequest";
import {
	LineRequestContext,
	type Draft,
	type LineChat,
} from "../state/lineRequestContext";

// Keep draft text when virtual rows or files scroll out of view.
export function LineRequests({
	children,
	value,
}: {
	children: ReactNode;
	value: LineChat;
}) {
	const [drafts, setDrafts] = useState<ReadonlyMap<string, Draft>>(
		() => new Map(),
	);
	const { composer } = value;
	const attachments = useSyncExternalStore(
		composer.subscribe,
		() => composer.getSnapshot().attachments,
	);
	return (
		<LineRequestContext value={{ ...value, attachments, drafts, setDrafts }}>
			{children}
		</LineRequestContext>
	);
}

export function LineForm({
	draft,
	focusNextRef,
	changed,
	onChange,
	onCancel,
	onSend,
}: {
	draft: Draft;
	focusNextRef: RefObject<boolean>;
	changed: boolean;
	onChange: (text: string) => void;
	onCancel: () => void;
	onSend: () => void;
}) {
	const field = useRef<HTMLTextAreaElement>(null);
	useEffect(() => {
		if (!focusNextRef.current) return;
		focusNextRef.current = false;
		field.current?.focus({ preventScroll: true });
		field.current?.closest("form")?.scrollIntoView({ block: "nearest" });
	}, [focusNextRef]);
	const label = draft.suggestion
		? "Suggest change"
		: "Tell Wingman what to change";
	return (
		<form
			className="my-2 mr-3 ml-8 rounded-lg border border-info/80 bg-bg-surface px-3 py-2 font-sans text-[13px] text-fg shadow-sm"
			onSubmit={(event) => {
				event.preventDefault();
				onSend();
			}}
		>
			<div className="flex items-center justify-between gap-2 text-xs text-fg-dim">
				<span className="truncate" title={draft.target.path}>
					{lineLabel(draft.target)}
					{draft.target.removed ? " · removed" : ""} · {draft.target.path}
				</span>
				<button
					type="button"
					onClick={onCancel}
					aria-label="Cancel comment"
					className="shrink-0 rounded p-1 hover:bg-bg-hover hover:text-fg"
				>
					<X size={13} />
				</button>
			</div>
			{changed && (
				<p className="text-xs text-warning">
					The file changed. This request includes the original selection.
				</p>
			)}
			<div className="flex items-end gap-2">
				<textarea
					rows={2}
					ref={field}
					value={draft.text}
					aria-label={label}
					placeholder={label + "…"}
					className="min-h-9 min-w-0 flex-1 resize-y bg-transparent py-1 leading-5 outline-none placeholder:text-fg-dim"
					onChange={(event) => onChange(event.target.value)}
					onKeyDown={(event) => {
						if (event.nativeEvent.isComposing) return;
						if (event.key === "Escape") {
							event.stopPropagation();
							onCancel();
						}
						if (event.key === "Enter" && !event.shiftKey) {
							event.preventDefault();
							onSend();
						}
					}}
				/>
				<button
					type="submit"
					className="flex size-7 items-center justify-center rounded-full bg-fg text-bg disabled:bg-bg-hover disabled:text-fg-dim"
					disabled={!draft.text.trim()}
					aria-label="Add to prompt"
					title="Add to prompt (Enter)"
				>
					<ArrowUp size={16} />
				</button>
			</div>
		</form>
	);
}
