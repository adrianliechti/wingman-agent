import { Copy, Folder, FolderOpen, Terminal } from "lucide-react";
import type { WorkspaceInfo } from "../../api/workspace";
import { revealWorkspace } from "../../api/workspaces";
import { useToast } from "../ui/Feedback";
import { MenuItem } from "../ui/Floating";

export function CopyAction({
	label,
	value,
	close,
}: {
	label: string;
	value: string;
	close: () => void;
}) {
	const toast = useToast();
	return (
		<MenuItem
			icon={<Copy size={15} />}
			label={label}
			onClick={() => {
				close();
				void navigator.clipboard.writeText(value).then(
					() => toast({ title: "Copied to clipboard", tone: "success" }),
					() => toast({ title: "Could not copy to clipboard", tone: "error" }),
				);
			}}
		/>
	);
}

export function CheckoutActions({
	workspace,
	close,
	onFiles,
	onTerminal,
}: {
	workspace: WorkspaceInfo;
	close: () => void;
	onFiles: () => void;
	onTerminal: () => void;
}) {
	const toast = useToast();
	return (
		<>
			<MenuItem
				label="Browse files"
				icon={<Folder size={15} />}
				onClick={() => {
					close();
					onFiles();
				}}
			/>
			{!workspace.device && (
				<MenuItem
					icon={<FolderOpen size={15} />}
					label={
						window.shell?.platform === "macos"
							? "Show in Finder"
							: "Show in File Explorer"
					}
					onClick={() => {
						close();
						void revealWorkspace().catch((error: Error) =>
							toast({
								title: "Could not show this folder",
								description: error.message,
								tone: "error",
							}),
						);
					}}
				/>
			)}
			<CopyAction label="Copy path" value={workspace.path} close={close} />
			<MenuItem
				label="Open in terminal pane"
				icon={<Terminal size={15} />}
				onClick={() => {
					close();
					onTerminal();
				}}
			/>
		</>
	);
}
