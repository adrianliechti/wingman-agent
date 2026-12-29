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
	assert.deepEqual(turn.rows, [user, reasoning, diagram, explanation]);
});

test("folds only consecutive tool runs, retaining messages and the first tool's key", () => {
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
		{ type: "tools", id: "tools:check", entries: [first, second] },
		answer,
		{ type: "tools", id: "tools:verify", entries: [third] },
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
		["user", "tools", "user", "tools", "assistant"],
	);
	assert.equal(turns[0].rows[2], steer);
	assert.equal(turns[1].user, second);
});

test("joins adjacent heading-only Codex parts, keeping prose and tool boundaries", () => {
	const first = {
		...entry("a", "reasoning"),
		content: "**Planning**\n\n*Checking*",
		reasoningDuration: 5000,
	};
	const next = {
		...entry("b", "reasoning"),
		content: "**Testing**",
		reasoningDuration: 3000,
	};
	const prose = {
		...entry("c", "reasoning"),
		content: "**Adjusting**\n\nKeep this paragraph.",
	};
	const last = { ...entry("d", "reasoning"), content: "**Finalizing**" };
	const tool = entry("run", "tool");
	const [turn] = buildTurns([first, next, prose, last, tool, next]);
	assert.equal(turn.rows.length, 5);
	assert.deepEqual(turn.rows[0], {
		...first,
		content: first.content + "\n\n" + next.content,
		reasoningDuration: 8000,
	});
	assert.equal(turn.rows[1], prose);
	assert.equal(turn.rows[2], last);
	assert.equal(turn.rows[4], next);
});
