import { resourceErrorCode } from "./fileClient.ts";
import {
	type ArtboardInfo,
	hasArtboard,
	readArtboard,
} from "./designSource.ts";
import { workspaceClient } from "./workspaceClient.ts";
import { addWorkspaceFile, workspaceFileDownloadURL } from "../api/files.ts";
import { fetchJSON, fetchOK } from "../api/http.ts";
import { streamWorkspaceSearch } from "../api/search.ts";

export const DESIGNS = "designs";
/** Shows the project's look. New designs start with its `tokens.css`. */
export const DESIGN_SYSTEM = `${DESIGNS}/design-system`;

export interface TextFile {
	path: string;
	content: string;
	revision: string;
}
export interface Board extends TextFile, ArtboardInfo {
	name: string;
	/** Changes when the artboard has to load again. */
	version: number;
}
export type PlacedBoard = Board & { x: number; y: number };
export interface Design {
	path: string;
	boards: Board[];
	/** Last check of each page and tokens.css, including pages we skipped. */
	stamps: Record<string, string>;
	/** Binary or oversized pages must never become empty, editable artboards. */
	unreadable: string[];
	tokens?: TextFile;
	/** Other files the pages can load: styles, scripts, data and images. */
	shared: { path: string; name: string; revision: string }[];
	system: boolean;
	/** Changes when a shared file changed on disk. */
	assets: number;
}

export const dataFiles = (design: Design) =>
	design.shared.filter((file) => file.path.startsWith(`${design.path}/data/`));

const files = () => workspaceClient().files;
const missing = (error: unknown) => resourceErrorCode(error) === -32008;

async function list(path: string, signal?: AbortSignal) {
	try {
		return (await files().list(path, signal)).filter(
			({ name }) => !name.startsWith("."),
		);
	} catch (error) {
		if (missing(error)) return [];
		throw error;
	}
}
async function revision(path: string, signal?: AbortSignal) {
	try {
		return await files().revision(path, signal);
	} catch (error) {
		if (missing(error)) return "";
		throw error;
	}
}

const isPage = (entry: { name: string; is_dir?: boolean }) =>
	!entry.is_dir && /\.html?$/i.test(entry.name);
export const parentFolder = (path: string) =>
	path.slice(0, Math.max(0, path.lastIndexOf("/")));
/** Whether the folder is only for designs. Elsewhere it can hold other files. */
export const inDesigns = (path: string) => parentFolder(path) === DESIGNS;

/** Avoid queueing a request per file on the shared agent connection. */
async function mapFiles<T, U>(
	items: T[],
	signal: AbortSignal | undefined,
	load: (item: T) => Promise<U>,
): Promise<U[]> {
	const result: U[] = [];
	let next = 0;
	const worker = async () => {
		while (next < items.length) {
			signal?.throwIfAborted();
			const index = next++;
			result[index] = await load(items[index]);
		}
	};
	await Promise.all(Array.from({ length: Math.min(4, items.length) }, worker));
	return result;
}

/** Every folder in `designs/`, also those without a design. */
export async function designFolders(signal?: AbortSignal): Promise<string[]> {
	const entries = await list(DESIGNS, signal);
	return entries.filter((entry) => entry.is_dir).map((entry) => entry.path);
}
/** The folders in `designs/` that hold pages or data. */
export async function listDesigns(signal?: AbortSignal): Promise<string[]> {
	const folders = await designFolders(signal);
	const shown = await mapFiles(folders, signal, async (path) => {
		const entries = await list(path, signal);
		if (entries.some(isPage)) return true;
		const data = entries.find(({ name, is_dir }) => is_dir && name === "data");
		return !!data && (await list(data.path, signal)).length > 0;
	});
	return folders.filter((_, index) => shown[index]);
}
interface DesignSearch {
	folders: string[];
	truncated?: boolean;
}

export async function findDesigns(signal?: AbortSignal): Promise<DesignSearch> {
	if (workspaceClient().scope.designFiles)
		return fetchJSON<DesignSearch>("/api/workspace/artboards", { signal });

	// Older shared hosts only have text search, which can run for a minute.
	// Bound both the scan and its follow-up reads to the same five seconds.
	const timeout = AbortSignal.timeout(5_000);
	const bounded = signal ? AbortSignal.any([signal, timeout]) : timeout;
	const folders: string[] = [];
	try {
		const truncated = await searchLegacyDesigns(folders, bounded);
		return { folders, truncated };
	} catch (error) {
		if (signal?.aborted || !timeout.aborted) throw error;
		return { folders, truncated: true };
	}
}

async function searchLegacyDesigns(folders: string[], signal: AbortSignal) {
	const candidates = new Map<string, string[]>();
	const project = files();
	const { truncated } = await streamWorkspaceSearch(
		{
			query: String.raw`\bartboard\b`,
			regex: true,
			case_sensitive: false,
			whole_word: false,
			include: "*.[hH][tT][mM][lL],*.[hH][tT][mM]",
			exclude: "**/.*/**,.*,designs/*/*.[hH][tT][mM]*",
		},
		(file) => {
			const folder = parentFolder(file.path);
			if (!folder || inDesigns(folder)) return;
			const paths = candidates.get(folder) ?? [];
			paths.push(file.path);
			candidates.set(folder, paths);
		},
		signal,
	);
	await mapFiles([...candidates], signal, async ([folder, paths]) => {
		for (const path of paths) {
			signal.throwIfAborted();
			try {
				const page = await project.read(path, signal);
				if (page.content && hasArtboard(page.content)) {
					folders.push(folder);
					return;
				}
			} catch {
				// A disappeared or unreadable page should not stop discovery.
				signal.throwIfAborted();
			}
		}
	});
	folders.sort();
	return truncated;
}
export const hasDesignSystem = async (signal?: AbortSignal) =>
	!!(await revision("DESIGN.md", signal));

/** A file name for something the user named. */
export const fileName = (name: string) =>
	name
		.trim()
		.toLowerCase()
		.replace(/[^\p{L}\p{N}._]+/gu, "-")
		.replace(/^[-.]+|[-.]+$/g, "");

export function unusedName(name: string, taken: string[]) {
	const used = new Set(taken.map((name) => name.toLowerCase()));
	for (let n = 1; ; n++) {
		const candidate = n === 1 ? name : `${name}-${n}`;
		if (!used.has(candidate.toLowerCase())) return candidate;
	}
}

const GAP = 120;
/** Leaves room for the titles, which keep their size when the canvas shrinks. */
const rowGap = (board: Board) => Math.max(GAP, Math.round(board.height * 0.3));
const COLUMNS = 4;
/** Places artboards without a saved position: each round of options, such as
 * `2a-dense` and `2b-calm`, gets its own row. A deck wraps into a grid. */
export function arrange(boards: Board[]): PlacedBoard[] {
	const round = (board: Board) => /^(\d+)[a-z]\b/i.exec(board.name)?.[1] ?? "";
	const saved = (board: Board): board is PlacedBoard =>
		board.x !== undefined && board.y !== undefined;
	const placed = boards.filter(saved);
	const wrap = !placed.length;
	return boards.map((board) => {
		if (saved(board)) return board;
		const row = placed.filter(
			(other) =>
				round(other) === round(board) &&
				(!wrap || other.y === placed.at(-1)!.y),
		);
		let [x, y] = [0, 0];
		if (row.length && !(wrap && !round(board) && row.length >= COLUMNS)) {
			x = Math.max(...row.map((other) => other.x + other.width)) + GAP;
			y = Math.min(...row.map((other) => other.y));
		} else if (placed.length) {
			x = Math.min(...placed.map((other) => other.x));
			y =
				Math.max(...placed.map((other) => other.y + other.height)) +
				rowGap(board);
		}
		const result = { ...board, x, y };
		placed.push(result);
		return result;
	});
}

const boardName = (path: string) =>
	path
		.split("/")
		.pop()!
		.replace(/\.html?$/i, "");

/** Include unreadable and untagged pages when choosing a new file name. */
export function pageNames(design: Design) {
	return Object.keys(design.stamps)
		.filter((name) => isPage({ name }))
		.map(boardName);
}

export function boardFrom(
	{ path, content, revision }: TextFile,
	version: number,
): Board {
	const name = boardName(path);
	const info = readArtboard(content, name);
	return { path, content, revision, name, version, ...info };
}

/** The design after one of its files was saved. A live change is already
 * visible in the loaded artboards. */
export function withFile(design: Design, file: TextFile, live: boolean) {
	const step = live ? 0 : 1;
	// The old stamp belongs to the pre-save contents. A quick revert could
	// otherwise look unchanged. Older hosts use the revision as their stamp.
	const name = file.path.slice(design.path.length + 1);
	const stamps = { ...design.stamps, [name]: file.revision };
	return file.path === design.tokens?.path
		? { ...design, stamps, tokens: file, assets: design.assets + step }
		: {
				...design,
				stamps,
				boards: design.boards.map((board) =>
					board.path === file.path
						? boardFrom(file, board.version + step)
						: board,
				),
			};
}

interface DesignEntry {
	name: string;
	is_dir?: boolean;
	stamp?: string;
	untagged?: boolean;
}

/** Only the older desktop host needs per-file revision requests. */
async function designEntries(
	path: string,
	signal?: AbortSignal,
	pages?: Record<string, string>,
): Promise<{ entries: DesignEntry[]; system?: boolean }> {
	if (!workspaceClient().scope.designFiles)
		return { entries: await list(path, signal) };
	return fetchJSON("/api/workspace/design-files", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ path, pages }),
		signal,
	});
}

export async function loadDesign(
	path: string,
	previous: Design | undefined,
	signal?: AbortSignal,
): Promise<Design> {
	const own = inDesigns(path);
	const { entries, system } = await designEntries(
		path,
		signal,
		own ? undefined : (previous?.stamps ?? {}),
	);
	const stamps: Record<string, string> = {};
	const unreadable: string[] = [];
	const read = async (entry: DesignEntry, known?: TextFile) => {
		const file = path + "/" + entry.name;
		const stamp = entry.stamp ?? (await revision(file, signal));
		stamps[entry.name] = stamp;
		if (entry.untagged) return;
		if (stamp && previous?.stamps[entry.name] === stamp) {
			if (!known && previous.unreadable.includes(file)) unreadable.push(file);
			return known;
		}
		const { content, revision: loaded } = await files().read(file, signal);
		if (content === undefined) {
			unreadable.push(file);
			return;
		}
		// A local save has already updated the cached source and live frame.
		if (known?.revision === loaded) return known;
		return { path: file, content, revision: loaded };
	};
	const knownBoards = new Map(
		previous?.boards.map((page) => [page.path, page]),
	);
	const stylesheet = entries.find(
		(entry) => !entry.is_dir && entry.name === "tokens.css",
	);
	const [pages, tokens] = await Promise.all([
		mapFiles(entries.filter(isPage), signal, (entry) =>
			read(entry, knownBoards.get(path + "/" + entry.name)),
		),
		stylesheet && read(stylesheet, previous?.tokens),
	]);
	const boards: Board[] = [];
	for (const page of pages) {
		if (!page) continue;
		const board = knownBoards.get(page.path);
		if (page === board) boards.push(board);
		else if (own || hasArtboard(page.content))
			boards.push(boardFrom(page, (board?.version ?? 0) + 1));
	}
	const sources = [...boards, ...(tokens ? [tokens] : [])];
	const used = (name: string) =>
		own || sources.some(({ content }) => content.includes(name));
	const folders = entries.filter(
		({ name, is_dir }) =>
			is_dir && (["data", "images"].includes(name) || used(name + "/")),
	);
	const assetsIn = (folder: string, entries: DesignEntry[]) =>
		entries
			.filter(
				(entry) =>
					!entry.is_dir &&
					!isPage(entry) &&
					(folder !== path ||
						(entry.name !== "tokens.css" && used(entry.name))),
			)
			.map((entry) => ({ ...entry, path: folder + "/" + entry.name }));
	const nested = await mapFiles(folders, signal, async ({ name }) => {
		const folder = path + "/" + name;
		return assetsIn(folder, (await designEntries(folder, signal)).entries);
	});
	const shared = await mapFiles(
		[...assetsIn(path, entries), ...nested.flat()],
		signal,
		async (entry) => ({
			path: entry.path,
			name: entry.name,
			revision: entry.stamp ?? (await revision(entry.path, signal)),
		}),
	);
	const sameAssets =
		previous?.tokens?.revision === tokens?.revision &&
		previous?.shared.length === shared.length &&
		shared.every((file, index) => {
			const before = previous.shared[index];
			return before.path === file.path && before.revision === file.revision;
		});
	return {
		path,
		boards: boards.toSorted((a, b) =>
			a.name.localeCompare(b.name, undefined, { numeric: true }),
		),
		stamps,
		unreadable: unreadable.sort(),
		tokens,
		shared,
		system: system ?? (await hasDesignSystem(signal)),
		assets: (previous?.assets ?? 0) + (sameAssets ? 0 : 1),
	};
}

export async function createFile(path: string, content: string) {
	const project = files();
	await project.create(parentFolder(path), { directory: true });
	await project.create(path, { content });
}

export async function deleteArtboard({ path, revision }: Board) {
	const { scope, files } = workspaceClient();
	// Shared hosts predating the file API ignore conditional-delete metadata.
	if (!scope.designFiles && (await files.revision(path)) !== revision)
		throw new Error("The file changed on disk.");
	await files.delete(path, revision);
}

/** The CSS a new design starts with, when the project has a design system. */
export async function systemTokens() {
	try {
		const path = `${DESIGN_SYSTEM}/tokens.css`;
		const { content } = await files().read(path);
		if (content === undefined) throw new Error(`Cannot read ${path} as text.`);
		return content;
	} catch (error) {
		if (missing(error)) return undefined;
		throw error;
	}
}

const dataURL = (blob: Blob) =>
	new Promise<string>((resolve, reject) => {
		const reader = new FileReader();
		reader.onload = () => resolve(String(reader.result));
		reader.onerror = () => reject(reader.error ?? new Error("Unreadable file"));
		reader.readAsDataURL(blob);
	});

/** Use the same exclusive upload as the file tree. The server returns the
 * real name, including any suffix needed to keep existing files intact. */
export async function addAsset(
	design: string,
	directory: "images" | "data" | "media",
	file: File,
) {
	const folder = `${design}/${directory}`;
	const extension =
		/\.([^.]+)$/.exec(file.name)?.[1] ?? file.type.split("/")[1];
	const stem =
		fileName(file.name.replace(/\.[^.]+$/, "")) ||
		(directory === "images" ? "image" : "data");
	const name = `${stem}.${fileName(extension ?? "") || "bin"}`;
	await files().create(folder, { directory: true });
	const path = await addWorkspaceFile(`${folder}/${name}`, file);
	return path.slice(design.length + 1);
}

/** One cache per download or print job, shared by all its artboards. */
export function readAssets(folder: string) {
	const cache = new Map<string, Promise<string>>();
	return (path: string, as: "text" | "url") => {
		const key = as + ":" + path;
		let result = cache.get(key);
		if (!result) {
			result = fetchOK(workspaceFileDownloadURL(folder + "/" + path))
				.then(async (response) =>
					as === "text" ? response.text() : dataURL(await response.blob()),
				)
				.catch(() => {
					throw new Error("Could not include " + path + " in the export.");
				});
			cache.set(key, result);
		}
		return result;
	};
}
