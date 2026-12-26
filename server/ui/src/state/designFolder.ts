import { resourceErrorCode } from "./fileClient.ts";
import { type ArtboardInfo, readArtboard } from "./designSource.ts";
import { workspaceClient } from "./workspaceClient.ts";
import { workspaceFileDownloadURL } from "../api/files.ts";
import { fetchOK } from "../api/http.ts";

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
	tokens?: TextFile;
	/** Everything else in the folder: styles, scripts, data and images. */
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
		return await files().list(path, signal);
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

export async function listDesigns(signal?: AbortSignal): Promise<string[]> {
	const entries = await list(DESIGNS, signal);
	return entries.filter((entry) => entry.is_dir).map((entry) => entry.path);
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
	const nested = await Promise.all(
		entries
			.filter((entry) => entry.is_dir)
			.map((entry) => list(entry.path, signal)),
	);
	const others = [entries, ...nested]
		.flat()
		.filter((entry) => !entry.is_dir && !/\.html?$/i.test(entry.name));
	const read = async (file: string, known?: TextFile): Promise<TextFile> => {
		if (known && (await revision(file, signal)) === known.revision)
			return known;
		const { content = "", revision: loaded } = await files().read(file, signal);
		return { path: file, content, revision: loaded };
	};
	const pages = entries.filter(
		(entry) => !entry.is_dir && /\.html?$/i.test(entry.name),
	);
	const [boards, tokens, shared] = await Promise.all([
		Promise.all(
			pages.map(async (entry) => {
				const known = previous?.boards.find(
					(board) => board.path === entry.path,
				);
				const file = await read(entry.path, known);
				return boardFrom(
					file,
					(known?.version ?? 0) + (file === known ? 0 : 1),
				);
			}),
		),
		entries.some((entry) => entry.name === "tokens.css")
			? read(`${path}/tokens.css`, previous?.tokens)
			: undefined,
		Promise.all(
			others.map(async (entry) => ({
				path: entry.path,
				name: entry.name,
				revision: await revision(entry.path, signal),
			})),
		),
	]);
	// The stylesheet the user edits is compared by what was last shown.
	const assets = (design?: Pick<Design, "tokens" | "shared">) =>
		JSON.stringify([
			design?.tokens?.revision,
			design?.shared
				.filter((file) => file.path !== design.tokens?.path)
				.map((file) => [file.path, file.revision]),
		]);
	return {
		path,
		boards: boards.toSorted((a, b) =>
			a.name.localeCompare(b.name, undefined, { numeric: true }),
		),
		tokens,
		shared,
		system: !!system,
		assets:
			(previous?.assets ?? 0) +
			(assets(previous) === assets({ tokens, shared }) ? 0 : 1),
	};
}

export async function saveFile(file: TextFile, content: string) {
	return files().write({
		path: file.path,
		content,
		revision: file.revision,
	});
}
export async function createFile(path: string, content: string) {
	const folder = path.slice(0, path.lastIndexOf("/"));
	await files().create(folder, { directory: true });
	await files().create(path, { content });
}
export async function replaceFile(path: string, content: string) {
	const folder = path.slice(0, path.lastIndexOf("/"));
	await files().create(folder, { directory: true });
	await files().write({ path, content, force: true });
}
export async function readFile(path: string) {
	return (await files().read(path)).content ?? "";
}

/** The CSS a new design starts with, when the project has a design system. */
export async function systemTokens() {
	try {
		return await readFile(`${DESIGN_SYSTEM}/tokens.css`);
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

/** Stores an image in the design and returns its path relative to the pages. */
export async function addImage(design: string, image: File) {
	const folder = `${design}/images`;
	const taken = (await list(folder)).map((entry) => entry.name);
	const [, stem, extension] = /^(.*?)(\.[^.]*)?$/.exec(fileName(image.name))!;
	const suffix = extension ?? `.${image.type.split("/")[1]}`;
	const name =
		unusedName(
			stem || "image",
			taken
				.filter((other) => other.endsWith(suffix))
				.map((other) => other.slice(0, -suffix.length)),
		) + suffix;
	await files().create(folder, { directory: true });
	const base64 = (await dataURL(image)).split(",")[1];
	await files().create(`${folder}/${name}`, { base64 });
	return `images/${name}`;
}

/** What the pages of a design load, to share them without the folder. */
export async function sharedFiles(design: Design) {
	const text: Record<string, string> = {};
	const binary: Record<string, string> = {};
	await Promise.all(
		design.shared.map(async ({ path }) => {
			const response = await fetchOK(workspaceFileDownloadURL(path));
			const name = path.slice(design.path.length + 1);
			if (/\.(css|csv|tsv|json|txt|md)$/i.test(name))
				text[name] = await response.text();
			else binary[name] = await dataURL(await response.blob());
		}),
	);
	return { text, binary };
}
