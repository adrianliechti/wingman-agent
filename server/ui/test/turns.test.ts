import assert from "node:assert/strict";
import test from "node:test";
import { buildTurns } from "../src/components/chat/turns.ts";
import type { ChatEntry } from "../src/types/session.ts";

function entry(id: string, type: ChatEntry["type"]): ChatEntry {
	return { id, type, content: id };
}

test("keeps all consecutive answer messages visible after the work", () => {
	const user = entry("question", "user");
	const reasoning = entry("thinking", "reasoning");
	const diagram = entry("diagram", "assistant");
	const explanation = entry("explanation", "assistant");
	const [turn] = buildTurns([user, reasoning, diagram, explanation]);
	assert.equal(turn.user, user);
	assert.deepEqual(turn.rows, [
		user,
		{ type: "activity", id: "activity:thinking", entries: [reasoning] },
		diagram,
		explanation,
	]);
});

test("folds the work between two messages, retaining the first entry's key", () => {
	const progress = entry("progress", "assistant");
	const first = entry("check", "tool");
	const second = entry("edit", "tool");
	const answer = entry("answer", "assistant");
	const third = entry("verify", "tool");
	const summary = entry("summary", "assistant");
	const [before] = buildTurns([progress, first]);
	const [turn] = buildTurns([progress, first, second, answer, third, summary]);
	assert.equal(turn.rows[0], progress);
	assert.equal(turn.rows[1].id, before.rows[1].id);
	assert.deepEqual(turn.rows, [
		progress,
		{ type: "activity", id: "activity:check", entries: [first, second] },
		answer,
		{ type: "activity", id: "activity:verify", entries: [third] },
		summary,
	]);
});

test("steering interrupts a tool run but stays in the same turn as its review", () => {
	const first = entry("first", "user");
	const tool = entry("run", "tool");
	const steer = { ...entry("clarification", "user"), steering: true };
	const next = entry("rerun", "tool");
	const answer = entry("answer", "assistant");
	const second = entry("second", "user");
	const turns = buildTurns([first, tool, steer, next, answer, second]);
	assert.equal(turns.length, 2);
	assert.equal(turns[0].user, first);
	assert.equal(turns[0].key, first.id);
	assert.deepEqual(
		turns[0].rows.map((row) => row.type),
		["user", "activity", "user", "activity", "assistant"],
	);
	assert.equal(turns[0].rows[2], steer);
	assert.equal(turns[1].user, second);
});

test("thoughts and tools share one row that blank parts do not split", () => {
	const blank = (id: string, type: ChatEntry["type"]) => ({
		...entry(id, type),
		content: " \n",
	});
	const plan = entry("plan", "reasoning");
	const run = entry("run", "tool");
	const check = entry("check", "reasoning");
	const edit = entry("edit", "tool");
	const image = { ...blank("image", "assistant"), images: ["data:,"] };
	const [turn] = buildTurns([
		blank("empty", "reasoning"),
		plan,
		blank("text", "assistant"),
		run,
		blank("pause", "reasoning"),
		check,
		edit,
		image,
	]);
	assert.deepEqual(turn.rows, [
		{
			type: "activity",
			id: "activity:plan",
			entries: [plan, run, check, edit],
		},
		image,
	]);
});
