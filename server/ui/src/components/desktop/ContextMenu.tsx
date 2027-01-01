import { useQuery } from "@tanstack/react-query";
import {
	ArrowLeft,
	ChevronRight,
	FileSearch,
	Folder,
	Paperclip,
	Plug,
	ShieldCheck,
	SquareSlash,
} from "lucide-react";
import { useState } from "react";
import { fileQueries } from "../../api/files";
import { useSubmenu } from "../../hooks/useSubmenu";
import type { SessionSettings } from "../../state/sessionStore";
import { IS_MAC } from "../../utils/platform";
import { ModeMenuItems } from "../ModeMenuItems";
import {
	FloatingMenu,
	menuClass,
	MenuItem,
	MenuSeparator,
} from "../ui/Floating";

type Props = {
	anchor: Element | null;
	starting: boolean;
	settings: SessionSettings;
	disabled: boolean;
	onSelectMode: (mode: string) => void;
	onUnattendedChange: (value: boolean) => void;
	onUpload: () => void;
	onFolder?: (path: string) => void;
	onFind: () => void;
	onCommands: () => void;
	onIntegrations: () => void;
	onClose: () => void;
};

export function ContextMenu({
	anchor,
	starting,
	settings,
	disabled,
	onSelectMode,
	onUnattendedChange,
	onUpload,
	onFolder,
	onFind,
	onCommands,
	onIntegrations,
	onClose,
}: Props) {
	const submenu = useSubmenu("right-end", 3);
	const [folder, setFolder] = useState<string>();
	const { modes, mode, unattended } = settings;
	const currentMode = modes.find((option) => option.id === mode)?.name ?? mode;
	const choose = (action: () => void) => () => {
		onClose();
		action();
	};
	return (
		<FloatingMenu
			open
			label={folder === undefined ? "Add context" : "Add project folder"}
			reference={anchor}
			onOpenChange={(open) => !open && onClose()}
			placement={starting ? "bottom-start" : "top-start"}
			className={`${menuClass} w-64`}
		>
			{folder !== undefined && onFolder ? (
				<FolderItems
					path={folder}
					onBrowse={setFolder}
					onSelect={(path) => choose(() => onFolder(path))()}
				/>
			) : (
				<div {...submenu.area}>
					<MenuItem
						icon={<Paperclip size={16} />}
						label="Add files or photos"
						hint={IS_MAC ? "⌘U" : "Ctrl+U"}
						onClick={choose(onUpload)}
					/>
					{onFolder && (
						<MenuItem
							icon={<Folder size={16} />}
							label="Add project folder"
							onClick={() => setFolder("")}
						/>
					)}
					<MenuItem
						icon={<FileSearch size={16} />}
						label="Find a file or chat"
						onClick={choose(onFind)}
					/>
					<MenuSeparator />
					<MenuItem
						icon={<SquareSlash size={16} />}
						label="Slash commands"
						hint="/"
						onClick={choose(onCommands)}
					/>
					<MenuItem
						icon={<Plug size={16} />}
						label="Integrations"
						onClick={choose(onIntegrations)}
					/>
					{!disabled && modes.length > 0 && (
						<>
							<button
								{...submenu.row("mode")}
								aria-label="Permission mode"
								aria-description={currentMode}
								className="flex h-8 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] hover:bg-bg-hover aria-expanded:bg-bg-hover"
							>
								<ShieldCheck size={16} className="shrink-0 text-fg-muted" />
								<span className="shrink-0">Permission mode</span>
								<span
									className={`ml-auto truncate text-xs ${unattended ? "text-danger" : "text-fg-dim"}`}
								>
									{unattended ? "Unattended" : currentMode}
								</span>
								<ChevronRight size={13} className="shrink-0 text-fg-dim" />
							</button>
							{submenu.menu(
								"Permission mode",
								`${menuClass} w-72`,
								<ModeMenuItems
									modes={modes}
									current={mode}
									unattended={unattended}
									onSelect={(next) => {
										if (next !== mode) onSelectMode(next);
										onClose();
									}}
									onUnattendedChange={(value) => {
										onUnattendedChange(value);
										onClose();
									}}
								/>,
							)}
						</>
					)}
					<p className="mt-1 border-t border-border px-2.5 pt-2 pb-1 text-[11px] leading-4 text-fg-dim">
						Uploaded files other than images are copied to the workspace.
					</p>
				</div>
			)}
		</FloatingMenu>
	);
}

/** Attach an existing workspace path, without importing a directory from another project. */
function FolderItems({
	path,
	onBrowse,
	onSelect,
}: {
	path: string;
	onBrowse: (path?: string) => void;
	onSelect: (path: string) => void;
}) {
	const { data, isPending, isError } = useQuery(fileQueries.tree(path));
	const folders = data?.filter((entry) => entry.is_dir);
	return (
		<>
			<MenuItem
				icon={<ArrowLeft size={15} />}
				label={path || "Project folders"}
				onClick={() =>
					onBrowse(path ? path.split("/").slice(0, -1).join("/") : undefined)
				}
			/>
			{path && (
				<MenuItem
					icon={<Paperclip size={15} />}
					label="Attach this folder"
					onClick={() => onSelect(path)}
				/>
			)}
			<MenuSeparator />
			{folders?.length ? (
				folders.map((entry) => (
					<MenuItem
						key={entry.path}
						label={entry.name}
						icon={<Folder size={15} />}
						hint={<ChevronRight size={13} />}
						onClick={() => onBrowse(entry.path)}
					/>
				))
			) : (
				<div role="status" className="px-2.5 py-2 text-xs text-fg-dim">
					{isPending
						? "Loading folders…"
						: isError
							? "Could not load folders"
							: "No subfolders"}
				</div>
			)}
		</>
	);
}
