import { Check, ChevronRight } from "lucide-react";
import type { ReactNode } from "react";
import {
	changeFileSettings,
	tabSizes,
	useFileSettings,
} from "../hooks/useFileSettings";
import { useSubmenu } from "../hooks/useSubmenu";
import { menuClass, MenuSeparator, MoreMenu } from "./ui/Floating";

interface Props {
	position: "left" | "right";
	showList: boolean;
	onToggle?: () => void;
	onMove: () => void;
	onSearch?: () => void;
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
	const submenu = useSubmenu<Submenu>("left-start");
	const run = (action: () => void) => () => {
		close();
		action();
	};
	function branch(label: Submenu, hint?: ReactNode) {
		return (
			<button className={row} {...submenu.row(label)}>
				<span className="flex-1">{label}</span>
				<span className="text-fg-dim">{hint}</span>
				<ChevronRight size={14} className="text-fg-dim" />
			</button>
		);
	}
	return (
		<div className="w-[228px]" {...submenu.area}>
			{onSearch && (
				<>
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
				</>
			)}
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
			{submenu.id &&
				submenu.menu(
					submenu.id,
					menuClass,
					submenu.id === "File tree position"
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
						: submenu.id === "Tab size"
							? tabSizes.map((tabSize) => (
									<Toggle
										key={tabSize}
										label={String(tabSize)}
										checked={tabSize === settings.tabSize}
										radio
										onClick={() => {
											changeFileSettings({ tabSize });
											submenu.back();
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
								)),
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
