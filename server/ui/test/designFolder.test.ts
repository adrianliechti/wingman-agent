import assert from "node:assert/strict";
import { test } from "node:test";
import { arrange, boardFrom } from "../src/state/designFolder.ts";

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
