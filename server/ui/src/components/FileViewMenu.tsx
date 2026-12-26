import { Check, ChevronRight } from "lucide-react";
import { useState, type ReactNode } from "react";
import {
	changeFileSettings,
	tabSizes,
	useFileSettings,
} from "../hooks/useFileSettings";
import {
	FloatingMenu,
	menuClass,
	MenuSeparator,
	MoreMenu,
} from "./ui/Floating";

interface Props {
	position: "left" | "right";
	showList: boolean;
	onToggle?: () => void;
	onMove: () => void;
	onSearch: () => void;
	onCollapse: () => void;
}

const row =
	"flex h-8 w-full items-center gap-3 rounded-lg px-2.5 text-left text-[13px] text-fg enabled:hover:bg-bg-active focus-visible:bg-bg-active aria-expanded:bg-bg-active disabled:opacity-40";
function Toggle({
	label,
	checked,
	onClick,
	radio,
	disabled,
}: {
	label: string;
	checked: boolean;
	onClick: () => void;
	radio?: boolean;
	disabled?: boolean;
}) {
	return (
		<button
			type="button"
			role={radio ? "menuitemradio" : "menuitemcheckbox"}
			aria-checked={checked}
			className={row}
			onClick={onClick}
			disabled={disabled}
		>
			<span className="flex-1">{label}</span>
			{checked && <Check size={16} className="text-info" />}
		</button>
	);
}

type Submenu = "File tree position" | "Tab size" | "More settings";
const more = [
	["previewTabs", "Preview tabs"],
	["indentGuides", "Indent guides"],
	["showWhitespace", "Show whitespace"],
	["scrollPastEnd", "Scroll past end"],
] as const;

function Options({
	position,
	showList,
	onToggle,
	onMove,
	onSearch,
	onCollapse,
	close,
}: Props & { close: () => void }) {
	const settings = useFileSettings();
	const [child, setChild] = useState<{
		anchor: HTMLButtonElement;
		label: Submenu;
		focus: boolean;
	}>();
	const run = (action: () => void) => () => {
		close();
		action();
	};
	function branch(label: Submenu, hint?: ReactNode) {
		return (
			<button
				type="button"
				role="menuitem"
				aria-haspopup="menu"
				aria-expanded={child?.label === label}
				className={row}
				onPointerEnter={(e) => {
					if (e.pointerType === "mouse")
						setChild({ anchor: e.currentTarget, label, focus: false });
				}}
				onClick={(e) =>
					setChild({ anchor: e.currentTarget, label, focus: true })
				}
				onKeyDown={(e) => {
					if (e.key === "ArrowRight") {
						e.preventDefault();
						setChild({ anchor: e.currentTarget, label, focus: true });
					}
				}}
			>
				<span className="flex-1">{label}</span>
				<span className="text-fg-dim">{hint}</span>
				<ChevronRight size={14} className="text-fg-dim" />
			</button>
		);
	}
	return (
		<div
			className="w-[228px]"
			onPointerMove={(e) => {
				if (
					child &&
					e.target instanceof Element &&
					e.target
						.closest('[role^="menuitem"]')
						?.getAttribute("aria-haspopup") !== "menu" &&
					e.currentTarget.contains(e.target)
				)
					setChild(undefined);
			}}
		>
			<button
				type="button"
				className={row}
				role="menuitem"
				onClick={run(onSearch)}
			>
				<span className="flex-1">Go to file or search</span>
				<span className="text-fg-dim">
					{/Mac|iPhone|iPad/.test(navigator.platform) ? "⌘P" : "Ctrl+P"}
				</span>
			</button>
			<MenuSeparator />
			<Toggle
				label="Show file tree"
				checked={showList}
				disabled={!onToggle}
				onClick={run(() => onToggle?.())}
			/>
			{branch("File tree position", position === "left" ? "Left" : "Right")}
			<button
				type="button"
				className={row}
				role="menuitem"
				disabled={!showList}
				onClick={run(onCollapse)}
			>
				Collapse all folders
			</button>
			<MenuSeparator />
			<Toggle
				label="Word wrap"
				checked={settings.wordWrap}
				onClick={() => changeFileSettings({ wordWrap: !settings.wordWrap })}
			/>
			{branch("Tab size", settings.tabSize)}
			{branch("More settings")}
			{child && (
				<FloatingMenu
					open
					reference={child.anchor}
					placement="left-start"
					gap={5}
					label={child.label}
					key={child.label + child.focus}
					focusOnOpen={child.focus}
					className={menuClass}
					onOpenChange={(open) => {
						if (!open) setChild(undefined);
					}}
				>
					<div
						onKeyDown={(event) => {
							if (event.key === "ArrowLeft" || event.key === "Escape") {
								event.preventDefault();
								event.stopPropagation();
								child.anchor.focus();
								setChild(undefined);
							}
						}}
					>
						{child.label === "File tree position"
							? (["left", "right"] as const).map((side) => (
									<Toggle
										key={side}
										label={side === "left" ? "Left" : "Right"}
										checked={position === side}
										radio
										onClick={run(() => {
											if (side !== position) onMove();
										})}
									/>
								))
							: child.label === "Tab size"
								? tabSizes.map((tabSize) => (
										<Toggle
											key={tabSize}
											label={String(tabSize)}
											checked={tabSize === settings.tabSize}
											radio
											onClick={() => {
												changeFileSettings({ tabSize });
												child.anchor.focus();
												setChild(undefined);
											}}
										/>
									))
								: more.map(([key, label]) => (
										<Toggle
											key={key}
											label={label}
											checked={settings[key]}
											onClick={() =>
												changeFileSettings({ [key]: !settings[key] })
											}
										/>
									))}
					</div>
				</FloatingMenu>
			)}
		</div>
	);
}

export function FileViewMenu(props: Props) {
	return (
		<MoreMenu label="File view settings">
			{(close) => <Options {...props} close={close} />}
		</MoreMenu>
	);
}
