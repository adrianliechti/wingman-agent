import { ChevronRight, FileSearch, List, Search } from "lucide-react";
import {
	changeReviewSettings,
	listPositions,
	useReviewSettings,
} from "../hooks/useReviewSettings";
import { changeFileSettings, useFileSettings } from "../hooks/useFileSettings";
import { useSubmenu } from "../hooks/useSubmenu";
import { menuClass, MenuItem, MenuSeparator } from "./ui/Floating";
import { MenuToggle, optionRow } from "./ui/MenuOptions";

interface Props {
	onSearch?: () => void;
	onFind: () => void;
	onToggle: () => void;
	visible: boolean;
	close: () => void;
}
export function ReviewCommands({
	onSearch,
	onFind,
	onToggle,
	visible,
	close,
}: Props) {
	const submenu = useSubmenu<"File list position">("left-start");
	const { listPosition } = useReviewSettings();
	const mac = window.shell?.platform === "macos";
	return (
		<div className="w-[234px]" {...submenu.area}>
			{onSearch && (
				<MenuItem
					icon={<FileSearch size={15} />}
					label="Go to file"
					hint={mac ? "⌘P" : "Ctrl+P"}
					onClick={() => {
						close();
						onSearch();
					}}
				/>
			)}
			<MenuItem
				icon={<List size={15} />}
				label={visible ? "Hide file list" : "Show file list"}
				hint={mac ? "⇧⌘Y" : "Ctrl+Shift+Y"}
				onClick={() => {
					close();
					onToggle();
				}}
			/>
			<button className={optionRow} {...submenu.row("File list position")}>
				<span className="flex-1">File list position</span>
				<span className="text-fg-dim">{listPosition}</span>
				<ChevronRight size={14} className="text-fg-dim" />
			</button>
			{submenu.menu(
				"File list position",
				menuClass,
				listPositions.map((position) => (
					<MenuToggle
						key={position}
						label={position}
						checked={listPosition === position}
						radio
						onClick={() => {
							changeReviewSettings({ listPosition: position });
							submenu.back();
						}}
					/>
				)),
			)}
			<MenuSeparator />
			<MenuItem
				icon={<Search size={15} />}
				label="Find in changes"
				hint={mac ? "⌘F" : "Ctrl+F"}
				onClick={() => {
					close();
					onFind();
				}}
			/>
		</div>
	);
}

export function ReviewOptions({ compact }: { compact: boolean }) {
	const { sideBySide, hideWhitespace } = useReviewSettings();
	const { wordWrap } = useFileSettings();
	return (
		<>
			<MenuSeparator />
			<MenuToggle
				label={compact ? "Side by side (480 px+)" : "Side by side"}
				checked={sideBySide}
				onClick={() => changeReviewSettings({ sideBySide: !sideBySide })}
			/>
			<MenuToggle
				label="Word wrap"
				checked={wordWrap}
				onClick={() => changeFileSettings({ wordWrap: !wordWrap })}
			/>
			<MenuToggle
				label="Hide whitespace changes"
				checked={hideWhitespace}
				onClick={() =>
					changeReviewSettings({ hideWhitespace: !hideWhitespace })
				}
			/>
		</>
	);
}
