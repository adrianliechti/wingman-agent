import { workspaceFileDownloadURL } from "../api/files.ts";
import { workspaceClient } from "../state/workspaceClient.ts";

const workspaceFileType = "application/x-wingman-file";

// A drag that began in this page. WebKit hides the page's own data from it
// once the desktop app adds the file, so the path is kept here.
let pageDrag: { path?: string } | undefined;

/** Lets a drag carry a workspace file into a chat, and out to other apps. */
export function beginFileDrag(data: DataTransfer, path: string) {
	pageDrag = { path };
	const name = path.slice(path.lastIndexOf("/") + 1).replaceAll(":", "_");
	const url = new URL(workspaceFileDownloadURL(path), location.href);
	data.effectAllowed = "copy";
	data.setData(workspaceFileType, path);
	data.setData("text/plain", path);
	data.setData("DownloadURL", `application/octet-stream:${name}:${url}`);
	if (window.shell)
		data.setData(
			"application/x-shell-file",
			workspaceClient().files.localPath(path),
		);
}

export function draggedWorkspaceFile(data: DataTransfer): string {
	return pageDrag?.path ?? data.getData(workspaceFileType);
}

/** Whether a drag brings files from outside the page. */
export function bringsFiles(data: DataTransfer): boolean {
	return !pageDrag && data.types.includes("Files");
}

export function attachable(data: DataTransfer): boolean {
	return data.types.includes("Files") || data.types.includes(workspaceFileType);
}

export interface DroppedItem {
	entry?: FileSystemEntry | null;
	file?: File | null;
}

/** Reads a drop, whose data is gone once its event has been handled. */
export function droppedItems(data: DataTransfer): DroppedItem[] {
	return [...data.items]
		.filter((item) => item.kind === "file")
		.map((item) => ({
			entry: item.webkitGetAsEntry(),
			file: item.getAsFile(),
		}))
		.filter(({ entry, file }) => entry || file);
}

export function watchFileDrags() {
	window.addEventListener("dragstart", () => {
		pageDrag ??= {};
	});
	window.addEventListener("pointerdown", () => (pageDrag = undefined), true);
	window.addEventListener("dragend", () => {
		const ended = pageDrag;
		// WebKit can report the end just before the drop.
		setTimeout(() => {
			if (pageDrag === ended) pageDrag = undefined;
		}, 200);
	});
	// Browsers open a file that is dropped where nothing takes it, in place of the page.
	for (const type of ["dragover", "drop"] as const)
		window.addEventListener(type, (event) => {
			const data = event.dataTransfer;
			if (event.defaultPrevented || !data?.types.includes("Files")) return;
			event.preventDefault();
			data.dropEffect = "none";
		});
}
