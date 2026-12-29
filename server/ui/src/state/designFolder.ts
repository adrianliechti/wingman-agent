import { resourceErrorCode } from "./fileClient.ts";
import {
	type ArtboardInfo,
	hasArtboard,
	readArtboard,
} from "./designSource.ts";
import { workspaceClient } from "./workspaceClient.ts";
import { addWorkspaceFile, workspaceFileDownloadURL } from "../api/files.ts";
import { fetchOK } from "../api/http.ts";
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
	/** Ordinary HTML beside the artboards of a folder outside `designs/`. */
	otherPages: TextFile[];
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

/** Every folder in `designs/`, also those without a design. */
export async function designFolders(signal?: AbortSignal): Promise<string[]> {
	const entries = await list(DESIGNS, signal);
	return entries.filter((entry) => entry.is_dir).map((entry) => entry.path);
}
/** The folders in `designs/` that hold pages or data. */
export async function listDesigns(signal?: AbortSignal): Promise<string[]> {
	const folders = await designFolders(signal);
	const shown = await Promise.all(
		folders.map(async (path) => {
			const entries = await list(path, signal);
			if (entries.some(isPage)) return true;
			const data = entries.find(
				({ name, is_dir }) => is_dir && name === "data",
			);
			return !!data && (await list(data.path, signal)).length > 0;
		}),
	);
	return folders.filter((_, index) => shown[index]);
}
/** Searches the whole project for pages with the artboard tag and reports each
 * folder as soon as it is found. */
export async function findDesigns(
	onFound: (path: string) => void,
	signal?: AbortSignal,
): Promise<string[]> {
	const found = new Set<string>();
	const checking = new Map<string, Promise<void>>();
	const project = files();
	await streamWorkspaceSearch(
		{
			query: String.raw`\bartboard\b`,
			regex: true,
			case_sensitive: false,
			whole_word: false,
			include: "*.html,*.htm",
			exclude: "**/.*/**",
		},
		(file) => {
			const folder = parentFolder(file.path);
			if (!folder || found.has(folder) || inDesigns(folder)) return;
			// A match might be a comment, an input or text in a script. Read
			// candidates in each folder only up to the first real artboard.
			const previous = checking.get(folder) ?? Promise.resolve();
			checking.set(
				folder,
				previous.then(async () => {
					if (found.has(folder)) return;
					try {
						const page = await project.read(file.path, signal);
						if (!page.content || !hasArtboard(page.content)) return;
						found.add(folder);
						onFound(folder);
					} catch {
						// A disappeared or unreadable page should not stop discovery.
					}
				}),
			);
		},
		signal,
	);
	await Promise.all(checking.values());
	signal?.throwIfAborted();
	return [...found];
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
	const used = new Set(taken);
	for (let n = 1; ; n++) {
		const candidate = n === 1 ? name : `${name}-${n}`;
		if (!used.has(candidate)) return candidate;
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
	return file.path === design.tokens?.path
		? { ...design, tokens: file, assets: design.assets + step }
		: {
				...design,
				boards: design.boards.map((board) =>
					board.path === file.path
						? boardFrom(file, board.version + step)
						: board,
				),
			};
}

export async function loadDesign(
	path: string,
	previous: Design | undefined,
	signal?: AbortSignal,
): Promise<Design> {
	const [entries, system] = await Promise.all([
		list(path, signal),
		revision("DESIGN.md", signal),
	]);
	const unreadable: string[] = [];
	const read = async (file: string, known?: TextFile) => {
		if (known && (await revision(file, signal)) === known.revision)
			return known;
		const { content, revision: loaded } = await files().read(file, signal);
		if (content === undefined) {
			unreadable.push(file);
			return;
		}
		return { path: file, content, revision: loaded };
	};
	const knownBoards = new Map(
		previous?.boards.map((page) => [page.path, page]),
	);
	const knownOthers = new Map(
		previous?.otherPages.map((page) => [page.path, page]),
	);
	const [pages, tokens] = await Promise.all([
		Promise.all(
			entries
				.filter(isPage)
				.map(({ path }) =>
					read(path, knownBoards.get(path) ?? knownOthers.get(path)),
				),
		),
		entries.some((entry) => entry.name === "tokens.css")
			? read(`${path}/tokens.css`, previous?.tokens)
			: undefined,
	]);
	const own = inDesigns(path);
	const boards: Board[] = [];
	const otherPages: TextFile[] = [];
	for (const page of pages) {
		if (!page) continue;
		const board = knownBoards.get(page.path);
		if (page === board) boards.push(board);
		else if (page === knownOthers.get(page.path)) otherPages.push(page);
		else if (own || hasArtboard(page.content))
			boards.push(boardFrom(page, (board?.version ?? 0) + 1));
		else otherPages.push(page);
	}
	const sources = [...boards, ...(tokens ? [tokens] : [])];
	const used = (name: string) =>
		own || sources.some(({ content }) => content.includes(name));
	const nested = await Promise.all(
		entries
			.filter(
				({ name, is_dir }) =>
					is_dir && (["data", "images"].includes(name) || used(`${name}/`)),
			)
			.map((entry) => list(entry.path, signal)),
	);
	const others = [
		...entries.filter((entry) => used(entry.name)),
		...nested.flat(),
	].filter(
		(entry) => !entry.is_dir && !isPage(entry) && entry.path !== tokens?.path,
	);
	const shared = await Promise.all(
		others.map(async (entry) => ({
			path: entry.path,
			name: entry.name,
			revision: await revision(entry.path, signal),
		})),
	);
	// The stylesheet the user edits is compared by what was last shown.
	const assets = (design?: Pick<Design, "tokens" | "shared">) =>
		JSON.stringify([
			design?.tokens?.revision,
			design?.shared.map((file) => [file.path, file.revision]),
		]);
	return {
		path,
		boards: boards.toSorted((a, b) =>
			a.name.localeCompare(b.name, undefined, { numeric: true }),
		),
		otherPages,
		unreadable: unreadable.sort(),
		tokens,
		shared,
		system: !!system,
		assets:
			(previous?.assets ?? 0) +
			(assets(previous) === assets({ tokens, shared }) ? 0 : 1),
	};
}

export async function createFile(path: string, content: string) {
	const project = files();
	await project.create(parentFolder(path), { directory: true });
	await project.create(path, { content });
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
	directory: "images" | "data",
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
