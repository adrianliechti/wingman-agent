import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	Check,
	ChevronDown,
	Folder,
	FolderOpen,
	Folders,
	SquarePen,
	X,
} from "lucide-react";
import { useState } from "react";
import { deviceFoldersQuery } from "../api/devices";
import type { WorkspaceInfo } from "../api/workspace";
import { listRecentFolders, removeRecentFolder } from "../api/workspaces";
import { useToast } from "./ui/Feedback";
import { CheckoutActions } from "./desktop/CheckoutActions";
import { FloatingMenu, MenuSeparator } from "./ui/Floating";

type Props = {
	workspace: WorkspaceInfo;
	onChangeFolder?: (folder?: string | null) => void;
	onBrowseFiles: () => void;
	onTerminal?: () => void;
	switching: boolean;
	sidebar?: boolean;
};

const recentFoldersKey = ["app", "recent-folders"] as const;
const sessionFolderNote =
	"Files are saved with this session until you delete it.";
const folderName = (path: string) =>
	path
		.split(/[/\\]+/)
		.filter(Boolean)
		.at(-1) ?? path;
const menuItem =
	"picker-control flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-[13px] text-fg hover:bg-bg-hover focus-visible:bg-bg-hover";

export function ComposerFolderPicker({
	workspace,
	onChangeFolder,
	onBrowseFiles,
	onTerminal,
	switching,
	sidebar,
}: Props) {
	const { device } = workspace;
	const [open, setOpen] = useState(false);
	const [filter, setFilter] = useState("");
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const expanded = !!onChangeFolder && open;
	const active = !!onTerminal && !onChangeFolder && !workspace.sessionFolder;
	const actions =
		(active || (expanded && workspace.worktree)) && onTerminal ? (
			<CheckoutActions
				workspace={workspace}
				close={() => setOpen(false)}
				onFiles={onBrowseFiles}
				onTerminal={onTerminal}
			/>
		) : null;
	const queryClient = useQueryClient();
	const toast = useToast();
	const recent = useQuery({
		queryKey: recentFoldersKey,
		queryFn: ({ signal }) => listRecentFolders(signal),
		enabled: expanded && !device,
		staleTime: 0,
		retry: false,
	});
	const remote = useQuery({
		...deviceFoldersQuery(device?.id ?? ""),
		enabled: expanded && !!device,
	});
	const folders = device ? remote : recent;
	const paths = device ? remote.data?.recent : recent.data;
	const matches = paths?.filter((path) =>
		path.toLowerCase().includes(filter.trim().toLowerCase()),
	);
	const remove = useMutation({
		mutationFn: removeRecentFolder,
		onSuccess: (paths) => queryClient.setQueryData(recentFoldersKey, paths),
		onError: (error) =>
			toast({
				title: "Could not remove recent folder",
				description: error.message,
				tone: "error",
			}),
	});
	const chooseFolder = workspace.sessionFolder && onChangeFolder;
	const name =
		(chooseFolder ? "Open a folder" : workspace.name) +
		(device ? ` on ${device.name}` : "");
	const Icon = sidebar ? Folders : chooseFolder ? SquarePen : Folder;
	const select = (folder?: string | null) => {
		setOpen(false);
		if (folder !== workspace.path) onChangeFolder?.(folder);
	};

	return (
		<>
			<button
				ref={setButton}
				type="button"
				title={workspace.sessionFolder ? sessionFolderNote : workspace.path}
				aria-label={
					sidebar
						? "Projects"
						: chooseFolder
							? name
							: onChangeFolder
								? `Folder: ${name}`
								: active
									? `Workspace folder: ${name}`
									: `Browse files in ${name}`
				}
				aria-haspopup={onChangeFolder || active ? "menu" : undefined}
				aria-expanded={onChangeFolder || active ? open : undefined}
				onClick={
					onChangeFolder || active
						? () => {
								setFilter("");
								setOpen(!open);
							}
						: onBrowseFiles
				}
				disabled={switching}
				className={
					sidebar
						? "flex min-h-[34px] w-full items-center gap-2.5 rounded-lg px-2.5 text-sm hover:bg-bg-hover aria-expanded:bg-bg-active"
						: "composer-project picker-control flex h-7 min-w-0 max-w-[38%] items-center gap-1.5 rounded-md px-1.5 text-xs text-fg-muted hover:bg-bg-hover hover:text-fg aria-expanded:bg-bg-hover disabled:opacity-50"
				}
			>
				<Icon
					size={sidebar ? 17 : 14}
					aria-hidden="true"
					className="shrink-0"
				/>
				<span className="truncate">{sidebar ? "Projects" : name}</span>
				{(onChangeFolder || active) && !sidebar && (
					<ChevronDown size={12} aria-hidden="true" className="shrink-0" />
				)}
			</button>
			{active && (
				<FloatingMenu
					open={open}
					onOpenChange={setOpen}
					reference={button}
					placement="top-start"
					label="Workspace folder"
					className="z-[100] w-[227px] rounded-xl border border-border-strong bg-bg-elevated p-1.5 shadow-xl"
				>
					{actions}
				</FloatingMenu>
			)}
			<FloatingMenu
				open={expanded}
				onOpenChange={setOpen}
				reference={button}
				placement={sidebar ? "right-start" : "bottom-start"}
				label={sidebar ? "Projects" : "Chat folder"}
				className="z-[100] w-[300px] rounded-xl border border-border-strong bg-bg-elevated p-1.5 shadow-xl"
			>
				{actions && (
					<>
						{actions}
						<MenuSeparator />
					</>
				)}
				<input
					type="search"
					aria-label="Search recent folders"
					placeholder="Search recent folders"
					className="mb-1 w-full border-b border-border px-2.5 py-2 text-[13px] text-fg placeholder:text-fg-dim"
					value={filter}
					onChange={(event) => setFilter(event.target.value)}
					onKeyDown={(event) => {
						if (event.nativeEvent.isComposing) return;
						if (event.key === "Home" || event.key === "End")
							event.stopPropagation();
						if (event.key === "Enter" && matches?.length) {
							event.preventDefault();
							select(matches[0]);
						}
					}}
				/>
				<button
					type="button"
					role="menuitem"
					className={menuItem}
					onClick={() => select()}
				>
					<FolderOpen size={14} aria-hidden="true" className="shrink-0" />
					Open folder…
				</button>
				{(!workspace.sessionFolder || sidebar) && (
					<button
						type="button"
						role="menuitem"
						className={menuItem}
						onClick={() => select(null)}
					>
						<SquarePen size={14} aria-hidden="true" className="shrink-0" />
						{sidebar ? "Start from scratch" : "Use session files"}
					</button>
				)}
				{((paths?.length ?? 0) > 0 || folders.isPending || folders.isError) && (
					<>
						<div role="separator" className="my-1 border-t border-border" />
						<div role="group" aria-label="Recent folders">
							<div
								aria-hidden="true"
								className="px-2 py-1 text-[11px] font-medium text-fg-dim"
							>
								Recent folders
							</div>
							{folders.isPending && (
								<div role="status" className="px-2 py-1 text-xs text-fg-dim">
									Loading recent folders…
								</div>
							)}
							{folders.isError && (
								<div role="status" className="px-2 py-1 text-xs text-fg-dim">
									Recent folders unavailable
								</div>
							)}
							{!!filter &&
								!matches?.length &&
								!folders.isPending &&
								!folders.isError && (
									<div role="status" className="px-2 py-2 text-xs text-fg-dim">
										No matching folders
									</div>
								)}
							{matches?.map((path) => (
								<div key={path} className="group flex items-center">
									<button
										type="button"
										role="menuitemradio"
										aria-checked={
											!workspace.sessionFolder && path === workspace.path
										}
										aria-label={folderName(path)}
										aria-description={path}
										title={path}
										className={`${menuItem} min-w-0 flex-1`}
										onClick={() => select(path)}
									>
										<Folder size={14} aria-hidden="true" className="shrink-0" />
										<span className="min-w-0 flex-1">
											<span className="block truncate">{folderName(path)}</span>
											<span className="block truncate text-[10.5px] text-fg-dim">
												{path}
											</span>
										</span>
										{path === workspace.path && (
											<Check
												size={13}
												aria-hidden="true"
												className="shrink-0"
											/>
										)}
									</button>
									{!device && (
										<button
											type="button"
											role="menuitem"
											aria-label={`Remove ${folderName(path)} from recent folders`}
											title="Remove from recent folders"
											className="picker-control grid size-6 shrink-0 place-items-center rounded text-fg-dim hover:bg-bg-hover hover:text-fg [@media(hover:hover)]:opacity-0 group-hover:opacity-100 group-focus-within:opacity-100"
											disabled={remove.isPending}
											onClick={() => remove.mutate(path)}
										>
											<X size={13} aria-hidden="true" />
										</button>
									)}
								</div>
							))}
						</div>
					</>
				)}
				{workspace.sessionFolder && (
					<p className="mt-1 border-t border-border px-2 pt-2 pb-1 text-[11px] leading-relaxed text-fg-dim">
						{sessionFolderNote}
					</p>
				)}
			</FloatingMenu>
		</>
	);
}
