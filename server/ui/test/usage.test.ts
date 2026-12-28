import assert from "node:assert/strict";
import test from "node:test";
import {
	addDays,
	chatUsageRows,
	contextRemainingPercent,
	dayKey,
	shouldShowContextIndicator,
	sumUsage,
} from "../src/utils/usage.ts";

test("shows context usage only when less than a quarter remains", () => {
	assert.equal(shouldShowContextIndicator(74, 100), false);
	assert.equal(shouldShowContextIndicator(75, 100), false);
	assert.equal(shouldShowContextIndicator(76, 100), true);
	assert.equal(shouldShowContextIndicator(100, 100), true);
	assert.equal(shouldShowContextIndicator(0, 100), false);
	assert.equal(shouldShowContextIndicator(10, 0), false);
	assert.equal(contextRemainingPercent(82, 100), 18);
});

test("usage windows include today and 29 prior calendar days, without counting cached tokens twice", () => {
	const now = new Date(2026, 0, 3, 23, 59);
	const row = {
		model: "model",
		requests: 5,
		errors: 1,
		input_tokens: 100,
		output_tokens: 20,
		cached_tokens: 75,
	};
	const rows = [-30, -29, 0, 1].map((offset) => ({
		...row,
		date: dayKey(addDays(now, offset)),
	}));
	assert.equal(rows[1].date, "2025-12-05");
	assert.deepEqual(sumUsage(rows, 30, now), {
		requests: 10,
		errors: 2,
		input: 200,
		output: 40,
		cached: 150,
	});
	assert.equal(dayKey(addDays(new Date(2024, 2, 1), -1)), "2024-02-29");
});

test("chat usage includes the active turn and errors, skips undated history, and groups by local day", () => {
	const now = new Date(2026, 4, 2, 0, 15);
	const turn = {
		id: "test",
		startedAt: now.toISOString(),
		state: "complete",
		message: { text: "hello", origin: { kind: "user" } },
		responseParts: [],
	} as const;
	const rows = chatUsageRows({
		turns: [
			{ ...turn, startedAt: "" },
			{ ...turn, startedAt: "unknown" },
			{ ...turn, state: "error" },
			{
				...turn,
				usage: {
					model: "small",
					inputTokens: 80,
					outputTokens: 5,
					cacheReadTokens: 20,
				},
			},
		],
		activeTurn: {
			...turn,
			id: "active",
			usage: { model: "large", inputTokens: 200, outputTokens: 7 },
		},
	});
	assert.deepEqual(
		rows.map((row) => row.model),
		["Unspecified model", "small", "large"],
	);
	assert.ok(rows.every((row) => row.date === "2026-05-02"));
	assert.deepEqual(sumUsage(rows, 1, now), {
		requests: 3,
		errors: 1,
		input: 280,
		output: 12,
		cached: 20,
	});
});
