import { AlignCenter, AlignLeft, AlignRight } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import type { StyleChange } from "../../state/designSource";

/** Color inputs accept only `#rrggbb`; pages use every CSS color syntax. */
function readColor(value: string) {
	const context = document
		.createElement("canvas")
		.getContext("2d", { willReadFrequently: true })!;
	context.fillStyle = value;
	context.fillRect(0, 0, 1, 1);
	const [red, green, blue, alpha] = context.getImageData(0, 0, 1, 1).data;
	const hex = [red, green, blue]
		.map((part) => part.toString(16).padStart(2, "0"))
		.join("");
	return { hex: `#${hex}`, visible: alpha > 0 };
}

export function ColorField({
	label,
	value,
	onChange,
}: {
	label: string;
	value: string;
	onChange: (value: string) => void;
}) {
	const { hex, visible } = readColor(value);
	return (
		<input
			type="color"
			aria-label={label}
			title={visible ? label : `${label}: none`}
			value={hex}
			data-empty={!visible || undefined}
			className="data-empty:border-dashed data-empty:[&::-webkit-color-swatch]:opacity-0 size-5 shrink-0 cursor-pointer appearance-none overflow-hidden rounded border border-border-strong bg-transparent p-0 [&::-webkit-color-swatch]:border-0 [&::-webkit-color-swatch-wrapper]:p-0"
			onChange={(event) => onChange(event.target.value)}
		/>
	);
}

export function TextField({
	label,
	value,
	onCommit,
	onDone,
	className = "w-20",
}: {
	label: string;
	value: string;
	onCommit: (value: string) => void;
	/** Makes this a rename field: it takes the focus and ends when it loses it. */
	onDone?: () => void;
	className?: string;
}) {
	const [draft, setDraft] = useState<string>();
	const input = useRef<HTMLInputElement>(null);
	const renames = !!onDone;
	useEffect(() => {
		// The menu that opened this field first returns the focus to its button.
		const timer = window.setTimeout(() => renames && input.current?.select());
		return () => window.clearTimeout(timer);
	}, [renames]);
	const commit = () => {
		if (draft !== undefined && draft.trim() && draft !== value)
			onCommit(draft.trim());
		setDraft(undefined);
	};
	return (
		<input
			ref={input}
			aria-label={label}
			title={label}
			value={draft ?? value}
			spellCheck={false}
			className={`h-7 min-w-0 rounded-md bg-bg-input px-2 text-[12.5px] text-fg tabular-nums outline-none focus:ring-1 focus:ring-info ${className}`}
			onChange={(event) => setDraft(event.target.value)}
			onBlur={() => {
				commit();
				onDone?.();
			}}
			onKeyDown={(event) => {
				event.stopPropagation();
				if (event.key === "Enter") {
					commit();
					onDone?.();
				}
				if (event.key === "Escape") {
					setDraft(undefined);
					onDone?.();
				}
			}}
		/>
	);
}

export function Choice({
	label,
	value,
	options,
	onChange,
}: {
	label: string;
	value: string;
	options: { value: string; label: ReactNode; title?: string }[];
	onChange: (value: string) => void;
}) {
	return (
		<div
			role="group"
			aria-label={label}
			className="flex shrink-0 rounded-md bg-bg-input p-0.5"
		>
			{options.map((option) => (
				<button
					key={option.value}
					type="button"
					title={option.title}
					aria-label={option.title}
					aria-pressed={value === option.value}
					className="flex h-6 min-w-6 items-center justify-center rounded px-1.5 text-[12px] text-fg-dim hover:text-fg aria-pressed:bg-bg-active aria-pressed:text-fg"
					onClick={() => onChange(option.value)}
				>
					{option.label}
				</button>
			))}
		</div>
	);
}

export function AlignChoice({
	style,
	onStyle,
}: {
	style: Record<string, string>;
	onStyle: (style: StyleChange) => void;
}) {
	const value = style["text-align"];
	return (
		<Choice
			label="Align"
			value={value === "start" ? "left" : value}
			options={[
				{ value: "left", label: <AlignLeft size={14} />, title: "Align left" },
				{
					value: "center",
					label: <AlignCenter size={14} />,
					title: "Align center",
				},
				{
					value: "right",
					label: <AlignRight size={14} />,
					title: "Align right",
				},
			]}
			onChange={(align) => onStyle({ "text-align": align })}
		/>
	);
}

export function Row({
	label,
	children,
}: {
	label: string;
	children: ReactNode;
}) {
	return (
		<div className="flex min-h-8 items-center gap-2 text-[12.5px]">
			<span className="min-w-0 flex-1 truncate text-fg-muted">{label}</span>
			{children}
		</div>
	);
}

export function Section({
	title,
	children,
}: {
	title: string;
	children: ReactNode;
}) {
	return (
		<section className="border-b border-border-subtle px-3 py-2.5">
			<h3 className="mb-1 text-[12px] font-medium text-fg-dim">{title}</h3>
			{children}
		</section>
	);
}
