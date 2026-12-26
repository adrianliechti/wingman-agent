import { resourceErrorCode } from "./fileClient.ts";
import { type ArtboardInfo, readArtboard } from "./designSource.ts";
import { workspaceClient } from "./workspaceClient.ts";

export const DESIGNS = "designs";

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
	data: { path: string; name: string; revision: string }[];
	system: boolean;
	/** Changes when a shared stylesheet or data file changed on disk. */
	assets: number;
}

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

export function unusedName(name: string, taken: string[]) {
	const used = new Set(taken);
	for (let n = 1; ; n++) {
		const candidate = n === 1 ? name : `${name}-${n}`;
		if (!used.has(candidate)) return candidate;
	}
}

const GAP = 120;
/** Places artboards without a saved position: each round of options, such as
 * `2a-dense` and `2b-calm`, gets its own row. */
export function arrange(boards: Board[]): PlacedBoard[] {
	const round = (board: Board) => /^(\d+)[a-z]\b/i.exec(board.name)?.[1] ?? "";
	const saved = (board: Board): board is PlacedBoard =>
		board.x !== undefined && board.y !== undefined;
	const placed = boards.filter(saved);
	return boards.map((board) => {
		if (saved(board)) return board;
		const row = placed.filter((other) => round(other) === round(board));
		let [x, y] = [0, 0];
		if (row.length) {
			x = Math.max(...row.map((other) => other.x + other.width)) + GAP;
			y = Math.min(...row.map((other) => other.y));
		} else if (placed.length) {
			x = Math.min(...placed.map((other) => other.x));
			y = Math.max(...placed.map((other) => other.y + other.height)) + GAP;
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
	const [entries, dataEntries, system] = await Promise.all([
		list(path, signal),
		list(`${path}/data`, signal),
		revision("DESIGN.md", signal),
	]);
	const read = async (file: string, known?: TextFile): Promise<TextFile> => {
		if (known && (await revision(file, signal)) === known.revision)
			return known;
		const { content = "", revision: loaded } = await files().read(file, signal);
		return { path: file, content, revision: loaded };
	};
	const pages = entries.filter(
		(entry) => !entry.is_dir && /\.html?$/i.test(entry.name),
	);
	const [boards, tokens, data] = await Promise.all([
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
			dataEntries
				.filter((entry) => !entry.is_dir)
				.map(async (entry) => ({
					path: entry.path,
					name: entry.name,
					revision: await revision(entry.path, signal),
				})),
		),
	]);
	const assets = (design?: Pick<Design, "tokens" | "data">) =>
		JSON.stringify([
			design?.tokens?.revision,
			design?.data.map((file) => [file.path, file.revision]),
		]);
	return {
		path,
		boards: boards.toSorted((a, b) =>
			a.name.localeCompare(b.name, undefined, { numeric: true }),
		),
		tokens,
		data,
		system: !!system,
		assets:
			(previous?.assets ?? 0) +
			(assets(previous) === assets({ tokens, data }) ? 0 : 1),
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
