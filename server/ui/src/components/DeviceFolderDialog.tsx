import { useQuery } from "@tanstack/react-query";
import { CornerLeftUp, Folder } from "lucide-react";
import { useState } from "react";
import { deviceFoldersQuery } from "../api/devices";
import { Dialog } from "./ui/Feedback";

const row =
	"picker-control flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-fg-muted hover:bg-bg-hover hover:text-fg";

/** Chooses a folder on another computer, where the system's own dialog cannot look. */
export function DeviceFolderDialog({
	device,
	onOpen,
	onClose,
}: {
	device: { id: string; name: string };
	onOpen: (path: string) => void;
	onClose: () => void;
}) {
	const [path, setPath] = useState("");
	const [typed, setTyped] = useState<string>();
	const { data, error, isPending } = useQuery(
		deviceFoldersQuery(device.id, path),
	);
	const go = (next: string) => {
		setPath(next);
		setTyped(undefined);
	};
	return (
		<Dialog
			open
			title={`Open a folder on ${device.name}`}
			initialFocus="first"
			onClose={onClose}
			panelClassName="flex max-h-[min(34rem,calc(100dvh-2rem))] max-w-lg flex-col overflow-hidden bg-bg-surface p-4 text-sm"
		>
			<h2 aria-hidden className="mb-3 text-[15px] font-medium">
				Open a folder on {device.name}
			</h2>
			<form
				className="flex gap-2"
				onSubmit={(event) => {
					event.preventDefault();
					if (typed !== undefined && typed !== data?.path) go(typed);
					else if (data) onOpen(data.path);
				}}
			>
				<input
					type="text"
					aria-label="Folder path"
					spellCheck={false}
					className="settings-control min-w-0 !flex-1"
					value={typed ?? data?.path ?? path}
					onChange={(e) => setTyped(e.target.value)}
				/>
				<button
					type="submit"
					className="h-8 shrink-0 rounded-lg bg-fg px-3 text-[13px] font-medium text-bg disabled:opacity-30"
					disabled={!data && typed === undefined}
				>
					{typed !== undefined && typed !== data?.path ? "Go" : "Open"}
				</button>
			</form>
			<div className="mt-3 min-h-40 flex-1 overflow-y-auto">
				{error ? (
					<p role="alert" className="px-2 py-1 text-[13px] text-danger">
						{error.message}
					</p>
				) : isPending ? (
					<p role="status" className="px-2 py-1 text-[13px] text-fg-dim">
						Loading folders…
					</p>
				) : (
					<>
						{data.parent && (
							<button
								type="button"
								className={row}
								onClick={() => go(data.parent!)}
							>
								<CornerLeftUp size={14} aria-hidden className="shrink-0" />
								Parent folder
							</button>
						)}
						{data.folders.map((folder) => (
							<button
								key={folder.path}
								type="button"
								className={row}
								onClick={() => go(folder.path)}
							>
								<Folder size={14} aria-hidden className="shrink-0" />
								<span className="truncate">{folder.name}</span>
							</button>
						))}
						{!data.folders.length && (
							<p className="px-2 py-1 text-[13px] text-fg-dim">
								No folders in here
							</p>
						)}
					</>
				)}
			</div>
		</Dialog>
	);
}
