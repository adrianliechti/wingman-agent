import { Check, ChevronRight, ListFilter } from "lucide-react";
import { useState } from "react";
import { useFleetView, type SessionListSettings } from "../hooks/useFleet";
import { useSubmenu } from "../hooks/useSubmenu";
import {
	DEFAULT_SECTION,
	GROUP_BY,
	LAST_ACTIVITY,
	LIVE_GROUPS,
	SHOW,
	SORT_BY,
	type SectionView,
} from "../state/fleet";
import { FloatingMenu, menuClass, MenuSeparator } from "./ui/Floating";

type Props = {
	id: string;
	settings: SessionListSettings;
	label: string;
	touch: boolean;
	/** Leave room for a project action between the button and the menu. */
	projectAction: boolean;
};

const row =
	"flex w-full items-center gap-2 rounded-lg px-2.5 text-left text-[13px] text-fg enabled:hover:bg-bg-active focus-visible:bg-bg-active aria-expanded:bg-bg-active disabled:opacity-40";

function Options({
	id,
	settings,
	touch,
	close,
}: Pick<Props, "id" | "settings" | "touch"> & { close: () => void }) {
	const [view, setView] = useFleetView();
	const section = settings.sections[id] ?? DEFAULT_SECTION;
	// The row ends 7px inside its menu. Leave 4px between the two surfaces.
	const submenu = useSubmenu<string>("right-start", 11);
	const { archived } = view;
	const change = (patch: Partial<SectionView>) =>
		settings.setSection(id, patch);

	function branch<T extends string>(
		label: string,
		options: Record<T, string>,
		selected: T,
		select: (value: T) => void,
		exclude?: T,
	) {
		const keys = (Object.keys(options) as T[]).filter((key) => key !== exclude);
		const choose = (value: T) => {
			close();
			select(value);
		};
		const content = (
			<>
				<span className="flex-1">{label}</span>
				<span className="text-fg-dim">{options[selected]}</span>
				<ChevronRight size={14} className="text-fg-dim" />
			</>
		);
		// Inside the phone's Sessions dialog use its native picker. There
		// isn't space for two flyouts side by side.
		if (touch)
			return (
				<label className={`${row} relative h-11 focus-within:bg-bg-active`}>
					{content}
					<select
						aria-label={label}
						value={selected}
						onChange={(event) => choose(event.target.value as T)}
						className="absolute inset-0 size-full opacity-0"
					>
						{keys.map((key) => (
							<option key={key} value={key}>
								{options[key]}
							</option>
						))}
					</select>
				</label>
			);
		return (
			<>
				<button className={`${row} h-8`} {...submenu.row(label)}>
					{content}
				</button>
				{submenu.id === label &&
					submenu.menu(
						label,
						menuClass,
						keys.map((key) => (
							<button
								key={key}
								type="button"
								role="menuitemradio"
								aria-checked={key === selected}
								className={`${row} h-8`}
								onClick={() => choose(key)}
							>
								<span className="flex-1">{options[key]}</span>
								{key === selected && <Check size={15} />}
							</button>
						)),
					)}
			</>
		);
	}
	const button = `${row} ${touch ? "h-11" : "h-8"}`;
	return (
		<div {...submenu.area}>
			{branch("Group by", GROUP_BY, settings.groupBy, settings.setGroupBy)}
			{branch(
				"Sort by",
				SORT_BY,
				section.sortBy,
				(sortBy) => change({ sortBy }),
				id === "drafts" ? "created" : undefined,
			)}
			{branch("Last activity", LAST_ACTIVITY, section.activity, (activity) =>
				change({ activity }),
			)}
			{id !== "drafts" &&
				branch(
					"Show",
					SHOW,
					section.show,
					(show) => change({ show }),
					LIVE_GROUPS.has(id) ? "failed" : undefined,
				)}
			<MenuSeparator />
			<button
				type="button"
				role="menuitem"
				className={button}
				disabled={!settings.sections[id]}
				onClick={() => {
					close();
					settings.setSection(id, null);
				}}
			>
				Reset to defaults
			</button>
			<button
				type="button"
				role="menuitem"
				className={button}
				onClick={() => {
					close();
					setView({ archived: !archived });
				}}
			>
				{archived ? "View all" : "View archived"}
			</button>
		</div>
	);
}

export function SessionSectionMenu({
	id,
	label,
	settings,
	touch,
	projectAction,
}: Props) {
	const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
	const override = settings.sections[id];
	const name = `Filter and sort ${label}`;
	return (
		<>
			<button
				type="button"
				title={
					override
						? [
								SORT_BY[override.sortBy],
								override.activity !== "all" && LAST_ACTIVITY[override.activity],
								override.show !== "all" && SHOW[override.show],
							]
								.filter(Boolean)
								.join(" · ")
						: name
				}
				aria-label={name}
				aria-haspopup="menu"
				aria-expanded={!!anchor}
				className={`flex shrink-0 items-center justify-center rounded-md hover:bg-bg-active hover:text-fg aria-expanded:bg-bg-active ${override ? "text-info" : "text-fg-muted"} ${touch ? "size-11" : "size-6"} ${touch || override || anchor ? "" : "opacity-0 group-focus-within/heading:opacity-100 group-hover/heading:opacity-100"}`}
				onClick={(event) => {
					event.currentTarget.focus();
					setAnchor(anchor ? null : event.currentTarget);
				}}
			>
				<ListFilter size={touch ? 18 : 16} />
			</button>
			{anchor && (
				<FloatingMenu
					open
					reference={anchor}
					placement={touch ? "bottom-end" : "right-start"}
					gap={touch ? 4 : projectAction ? 42 : 16}
					label={name}
					onOpenChange={(open) => !open && setAnchor(null)}
					className={`${menuClass} w-[224px] ${touch ? "z-[160]" : ""}`}
				>
					<Options
						id={id}
						settings={settings}
						touch={touch}
						close={() => setAnchor(null)}
					/>
				</FloatingMenu>
			)}
		</>
	);
}
