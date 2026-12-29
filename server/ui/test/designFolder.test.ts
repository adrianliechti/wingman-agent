import assert from "node:assert/strict";
import { test } from "node:test";
import {
	arrange,
	boardFrom,
	findDesigns,
	loadDesign,
	withFile,
} from "../src/state/designFolder.ts";
import {
	setWorkspaceClient,
	type WorkspaceClient,
} from "../src/state/workspaceClient.ts";

const board = (name: string, meta = "") =>
	boardFrom(
		{
			path: `designs/demo/${name}.html`,
			content: `<meta name="artboard" content="width=100, height=50${meta}">`,
			revision: "1",
		},
		1,
	);
const positions = (...boards: ReturnType<typeof board>[]) =>
	arrange(boards).map(({ name, x, y }) => [name, x, y]);

test("each round of options gets its own row", () => {
	assert.deepEqual(positions(board("1a"), board("1b"), board("2a")), [
		["1a", 0, 0],
		["1b", 220, 0],
		["2a", 0, 170],
	]);
});

test("saved positions stay and new artboards go beside them", () => {
	assert.deepEqual(positions(board("home", ", x=40, y=10"), board("cart")), [
		["home", 40, 10],
		["cart", 260, 10],
	]);
});

test("a deck wraps into rows until its artboards have positions", () => {
	const names = ["01-a", "02-b", "03-c", "04-d", "05-e"];
	assert.deepEqual(positions(...names.map((name) => board(name))).at(-1), [
		"05-e",
		0,
		170,
	]);
	assert.deepEqual(
		positions(
			board("01-a", ", x=0, y=0"),
			...names.slice(1).map((name) => board(name)),
		).at(-1),
		["05-e", 880, 0],
	);
});

test("a revert before the next refresh replaces a saved artboard and stylesheet", async (t) => {
	const path = "designs/demo";
	const original = board("home");
	const tokens = {
		path: path + "/tokens.css",
		revision: "2",
		content: ":root {}",
	};
	const disk = [original, tokens];
	// The older desktop host returns content revisions for change detection.
	const previous = setWorkspaceClient({
		scope: {},
		files: {
			list: async () => [{ name: "home.html" }, { name: "tokens.css" }],
			revision: async (file: string) =>
				disk.find((f) => f.path === file)?.revision ?? "",
			read: async (file: string) => disk.find((f) => f.path === file),
		},
	} as unknown as WorkspaceClient);
	t.after(() => {
		if (previous) setWorkspaceClient(previous);
	});
	const initial = await loadDesign(path, undefined);
	const saved = disk.reduce(
		(design, file) =>
			withFile(design, { ...file, revision: "3", content: "Edited" }, true),
		initial,
	);
	const reverted = await loadDesign(path, saved);
	assert.equal(reverted.boards[0].content, original.content);
	assert.equal(reverted.tokens?.content, tokens.content);
});

test("legacy discovery stops follow-up reads at its deadline and respects workspace cancellation", async (t) => {
	const timeout = new AbortController();
	t.mock.method(AbortSignal, "timeout", (ms: number) => {
		assert.equal(ms, 5000);
		return timeout.signal;
	});
	const reads: string[] = [];
	const previous = setWorkspaceClient({
		scope: {},
		http: {
			fetchOK: async (_url: string, { signal }: { signal: AbortSignal }) => {
				signal.throwIfAborted();
				return new Response(
					["docs/a.htm", "docs/b.htm", "docs/c.htm"]
						.map((path) => JSON.stringify({ type: "file", file: { path } }))
						.concat('{"type":"done","truncated":false}')
						.join("\n"),
				);
			},
		},
		files: {
			read: async (path: string, signal: AbortSignal) => {
				reads.push(path);
				if (reads.length === 2) timeout.abort();
				signal.throwIfAborted();
				return { content: "<p>artboard</p>" };
			},
		},
	} as unknown as WorkspaceClient);
	t.after(() => {
		if (previous) setWorkspaceClient(previous);
	});
	await assert.rejects(findDesigns(AbortSignal.abort()), {
		name: "AbortError",
	});
	assert.deepEqual(await findDesigns(new AbortController().signal), {
		folders: [],
		truncated: true,
	});
	assert.deepEqual(reads, ["docs/a.htm", "docs/b.htm"]);
});
