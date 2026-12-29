import {
	Code2,
	CornerLeftUp,
	FileText,
	MessageSquarePlus,
	SwatchBook,
	Trash2,
	Upload,
} from "lucide-react";
import { type Design, dataFiles } from "../../state/designFolder";
import {
	readTweaks,
	type StyleChange,
	type Tweak,
} from "../../state/designSource";
import type { PageElement } from "./Artboard";
import {
	AlignChoice,
	Choice,
	ColorField,
	Row,
	Section,
	TextField,
} from "./controls";

function TweakControl({
	tweak,
	onChange,
}: {
	tweak: Tweak;
	onChange: (value: string) => void;
}) {
	switch (tweak.kind) {
		case "color":
			return (
				<Row label={tweak.label}>
					<span className="text-fg-dim tabular-nums">{tweak.value}</span>
					<ColorField
						label={tweak.label}
						value={tweak.value}
						onChange={onChange}
					/>
				</Row>
			);
		case "choice":
			return (
				<Row label={tweak.label}>
					<Choice
						label={tweak.label}
						value={tweak.value}
						options={tweak.options.map((value) => ({ value, label: value }))}
						onChange={onChange}
					/>
				</Row>
			);
		case "range":
			return (
				<label className="block py-1.5 text-[12.5px]">
					<span className="flex justify-between text-fg-muted">
						{tweak.label}
						<span className="text-fg-dim tabular-nums">{tweak.value}</span>
					</span>
					<input
						type="range"
						min={tweak.min}
						max={tweak.max}
						step={tweak.step}
						value={Number.parseFloat(tweak.value)}
						className="mt-1 w-full accent-fg"
						onChange={(event) => onChange(event.target.value + tweak.unit)}
					/>
				</label>
			);
		case "text":
			return (
				<Row label={tweak.label}>
					<TextField
						label={tweak.label}
						value={tweak.value}
						onCommit={onChange}
						className="w-32"
					/>
				</Row>
			);
	}
}

const action =
	"flex h-7 items-center gap-2 rounded-md px-2 text-[12.5px] text-fg-muted hover:bg-bg-hover hover:text-fg";

export function DesignInspector({
	design,
	drafts,
	onTweak,
	onAskTweaks,
	onOpenFile,
	onSystem,
	onImport,
}: {
	design: Design;
	/** Values that are on screen and not saved yet. */
	drafts: Record<string, string>;
	onTweak: (name: string, value: string) => void;
	onAskTweaks: () => void;
	onOpenFile: (path: string) => void;
	onSystem: () => void;
	onImport: () => void;
}) {
	const tweaks = readTweaks(design.tokens?.content ?? "");
	return (
		<>
			<Section title="Controls">
				{tweaks.map((tweak) => (
					<TweakControl
						key={tweak.name}
						tweak={{ ...tweak, value: drafts[tweak.name] ?? tweak.value }}
						onChange={(value) => onTweak(tweak.name, value)}
					/>
				))}
				<button
					type="button"
					className={`${action} -ml-2`}
					onClick={onAskTweaks}
				>
					<MessageSquarePlus size={14} />
					{tweaks.length ? "Ask for other controls" : "Ask for controls"}
				</button>
			</Section>
			<Section title="Design system">
				<button
					type="button"
					className={`${action} -ml-2`}
					onClick={() => (design.system ? onOpenFile("DESIGN.md") : onSystem())}
				>
					<SwatchBook size={14} />
					{design.system ? "DESIGN.md" : "Create from this project"}
				</button>
			</Section>
			<Section title="Data">
				{dataFiles(design).map((file) => (
					<button
						key={file.path}
						type="button"
						className={`${action} -ml-2 w-full`}
						onClick={() => onOpenFile(file.path)}
					>
						<FileText size={14} className="shrink-0" />
						<span className="truncate">{file.name}</span>
					</button>
				))}
				<button type="button" className={`${action} -ml-2`} onClick={onImport}>
					<Upload size={14} /> Import CSV, TSV or JSON
				</button>
			</Section>
		</>
	);
}

const pixels = (value: string) =>
	/^-?[\d.]+$/.test(value) ? `${value}px` : value;
const round = (value: string) =>
	value.replace(/-?\d*\.\d+/g, (number) =>
		String(Math.round(Number(number) * 100) / 100),
	);

export function ElementInspector({
	element,
	location,
	canSelectParent,
	onStyle,
	onParent,
	onSource,
	onDelete,
}: {
	element: PageElement;
	location: string;
	canSelectParent: boolean;
	onStyle: (style: StyleChange) => void;
	onParent: () => void;
	onSource: () => void;
	onDelete: () => void;
}) {
	const { style } = element;
	const field = (
		label: string,
		name: string,
		value = round(style[name]),
		format = pixels,
	) => (
		<Row label={label}>
			<TextField
				label={label}
				value={value}
				onCommit={(next) => onStyle({ [name]: format(next) })}
			/>
		</Row>
	);
	const color = (label: string, name: string) => (
		<Row label={label}>
			<ColorField
				label={label}
				value={style[name]}
				onChange={(value) => onStyle({ [name]: value })}
			/>
		</Row>
	);
	return (
		<>
			<div className="flex items-center gap-0.5 border-b border-border-subtle px-3 py-1.5">
				<code className="min-w-0 flex-1 truncate font-mono text-[12px]">
					&lt;{element.tag}&gt;
				</code>
				<button
					type="button"
					className="toolbar-button size-7!"
					title="Select parent"
					aria-label="Select parent"
					disabled={!canSelectParent}
					onClick={onParent}
				>
					<CornerLeftUp size={14} />
				</button>
				<button
					type="button"
					className="toolbar-button size-7!"
					title={`Show source · ${location}`}
					aria-label="Show source"
					onClick={onSource}
				>
					<Code2 size={14} />
				</button>
				<button
					type="button"
					className="toolbar-button size-7!"
					title="Delete element"
					aria-label="Delete element"
					onClick={onDelete}
				>
					<Trash2 size={14} />
				</button>
			</div>
			<Section title="Size">
				{field(
					"Width",
					"width",
					`${Math.round(element.width - element.insetX)}px`,
				)}
				{field(
					"Height",
					"height",
					`${Math.round(element.height - element.insetY)}px`,
				)}
			</Section>
			<Section title="Text">
				{color("Color", "color")}
				{field("Size", "font-size")}
				{field("Weight", "font-weight", style["font-weight"], (value) => value)}
				{field(
					"Line height",
					"line-height",
					round(style["line-height"]),
					(value) => value,
				)}
				{field("Tracking", "letter-spacing")}
				<Row label="Align">
					<AlignChoice style={style} onStyle={onStyle} />
				</Row>
			</Section>
			<Section title="Box">
				{color("Fill", "background-color")}
				{field("Padding", "padding")}
				{/(flex|grid)/.test(style.display) && field("Gap", "gap")}
				{field("Corners", "border-radius")}
				{field("Opacity", "opacity", round(style.opacity), (value) => value)}
			</Section>
		</>
	);
}
