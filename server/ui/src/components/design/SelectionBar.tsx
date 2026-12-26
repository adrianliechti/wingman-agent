import {
	ArrowUp,
	Bold,
	Italic,
	MessageCircle,
	SlidersHorizontal,
	Underline,
} from "lucide-react";
import { useState } from "react";
import type { StyleChange } from "../../state/designSource";
import { FloatingSurface } from "../ui/Floating";
import type { PageElement } from "./Artboard";
import { AlignChoice, ColorField, TextField } from "./controls";

const surface =
	"z-[90] flex items-center gap-1 rounded-xl border border-border-strong bg-bg-elevated p-1 shadow-xl";
const button = "toolbar-button size-7!";

export function SelectionBar({
	element,
	anchor,
	onStyle,
	onComment,
	onInspect,
}: {
	element: PageElement;
	anchor: HTMLElement | null;
	onStyle: (style: StyleChange) => void;
	onComment: () => void;
	onInspect: () => void;
}) {
	const { style } = element;
	const toggle = (
		label: string,
		Icon: typeof Bold,
		name: string,
		active: boolean,
		on: string,
		off: string,
	) => (
		<button
			type="button"
			className={button}
			title={label}
			aria-label={label}
			aria-pressed={active}
			onClick={() => onStyle({ [name]: active ? off : on })}
		>
			<Icon size={14} />
		</button>
	);
	return (
		<FloatingSurface
			open
			onOpenChange={() => {}}
			reference={anchor}
			placement="top"
			gap={10}
			label="Element"
			returnFocus={false}
			className={surface}
		>
			{element.text ? (
				<>
					<TextField
						label="Font size"
						className="w-14"
						value={String(Math.round(Number.parseFloat(style["font-size"])))}
						onCommit={(value) =>
							Number.parseFloat(value) > 0 &&
							onStyle({ "font-size": `${Number.parseFloat(value)}px` })
						}
					/>
					{toggle(
						"Bold",
						Bold,
						"font-weight",
						Number(style["font-weight"]) >= 600,
						"700",
						"400",
					)}
					{toggle(
						"Italic",
						Italic,
						"font-style",
						style["font-style"] === "italic",
						"italic",
						"normal",
					)}
					{toggle(
						"Underline",
						Underline,
						"text-decoration-line",
						style["text-decoration-line"].includes("underline"),
						"underline",
						"none",
					)}
					<ColorField
						label="Text color"
						value={style.color}
						onChange={(color) => onStyle({ color })}
					/>
					<AlignChoice style={style} onStyle={onStyle} />
				</>
			) : (
				<ColorField
					label="Fill"
					value={style["background-color"]}
					onChange={(value) => onStyle({ "background-color": value })}
				/>
			)}
			<span className="toolbar-divider" />
			<button
				type="button"
				className={button}
				title="Comment (C)"
				aria-label="Comment on this element"
				onClick={onComment}
			>
				<MessageCircle size={14} />
			</button>
			<button
				type="button"
				className={button}
				title="Properties"
				aria-label="Properties"
				onClick={onInspect}
			>
				<SlidersHorizontal size={14} />
			</button>
		</FloatingSurface>
	);
}

/** Adds to the prompt instead of sending, so that comments can be collected. */
export function CommentForm({
	anchor,
	onSubmit,
	onClose,
}: {
	anchor: HTMLElement | null;
	onSubmit: (text: string) => void;
	onClose: () => void;
}) {
	const [text, setText] = useState("");
	const label = "Tell Wingman what to change";
	const submit = () => text.trim() && onSubmit(text);
	return (
		<FloatingSurface
			open
			onOpenChange={(open) => !open && !text.trim() && onClose()}
			reference={anchor}
			placement="bottom"
			gap={10}
			label="Comment"
			focusOnOpen
			returnFocus={false}
			className={`${surface} w-80 items-end`}
		>
			<textarea
				rows={2}
				value={text}
				aria-label={label}
				placeholder={`${label}…`}
				className="min-h-9 min-w-0 flex-1 resize-none bg-transparent px-2 py-1 text-[13px] leading-5 outline-none placeholder:text-fg-dim"
				onChange={(event) => setText(event.target.value)}
				onKeyDown={(event) => {
					if (event.nativeEvent.isComposing) return;
					event.stopPropagation();
					if (event.key === "Escape") onClose();
					if (event.key === "Enter" && !event.shiftKey) {
						event.preventDefault();
						submit();
					}
				}}
			/>
			<button
				type="button"
				className="flex size-7 shrink-0 items-center justify-center rounded-full bg-fg text-bg disabled:bg-bg-hover disabled:text-fg-dim"
				disabled={!text.trim()}
				aria-label="Add to prompt"
				title="Add to prompt (Enter)"
				onClick={submit}
			>
				<ArrowUp size={16} />
			</button>
		</FloatingSurface>
	);
}
