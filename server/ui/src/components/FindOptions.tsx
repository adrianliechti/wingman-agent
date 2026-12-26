import { CaseSensitive, Regex, WholeWord, ListFilter } from "lucide-react";
import type { FindOptions } from "../api/search";

const options = [
	["case_sensitive", "Match case", CaseSensitive],
	["whole_word", "Match whole word", WholeWord],
	["regex", "Use regular expression", Regex],
] as const;

export function FindButtons({
	value,
	onChange,
}: {
	value: FindOptions;
	onChange: (value: FindOptions) => void;
}) {
	return options.map(([key, label, Icon]) => (
		<button
			key={key}
			type="button"
			aria-pressed={value[key]}
			className="flex size-6 shrink-0 items-center justify-center rounded-md text-fg-muted hover:bg-bg-active aria-pressed:bg-info/20 aria-pressed:text-info"
			title={label}
			aria-label={label}
			onMouseDown={(event) => event.preventDefault()}
			onClick={() => onChange({ ...value, [key]: !value[key] })}
		>
			<Icon size={15} />
		</button>
	));
}

export function FilterToggle({
	visible,
	toggle,
	active,
}: {
	visible: boolean;
	toggle: () => void;
	active: boolean;
}) {
	const label = visible ? "Hide file filters" : "Show file filters";
	return (
		<button
			type="button"
			title={label}
			aria-label={label}
			aria-expanded={visible}
			className={`flex size-6 shrink-0 items-center justify-center rounded-md hover:bg-bg-active ${visible || active ? "text-info" : "text-fg-dim"}`}
			onClick={toggle}
		>
			<ListFilter size={15} />
		</button>
	);
}

export type PathFilters = { include: string; exclude: string };
export function FileFilters({
	value,
	onChange,
}: {
	value: PathFilters;
	onChange: (value: PathFilters) => void;
}) {
	return (
		<div className="grid gap-2 pb-2 sm:grid-cols-[repeat(auto-fit,minmax(min(100%,200px),1fr))]">
			{(["include", "exclude"] as const).map((key) => (
				<label key={key} className="min-w-0 text-xs text-fg-muted">
					Files to {key}
					<input
						type="text"
						spellCheck={false}
						autoCapitalize="none"
						autoComplete="off"
						autoCorrect="off"
						className="mt-1 h-7 w-full rounded-lg border border-border-strong bg-bg-surface px-2 font-mono text-xs text-fg placeholder:text-fg-dim focus:border-info"
						value={value[key]}
						onChange={(event) =>
							onChange({ ...value, [key]: event.target.value })
						}
						placeholder={
							key === "include" ? "*.ts, src/**" : "dist/**, **/*.test.*"
						}
					/>
				</label>
			))}
		</div>
	);
}
