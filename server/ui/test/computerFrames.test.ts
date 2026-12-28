import assert from "node:assert/strict";
import test from "node:test";
import {
	buildFrames,
	mergeCalls,
	pointerPosition,
	type ComputerCall,
	type ComputerStep,
} from "../src/utils/computerFrames.ts";

const at = (second: number) => `2026-12-27T10:00:0${second}Z`;
const look: ComputerStep = { type: "screenshot", label: "Take screenshot" };
const click: ComputerStep = {
	type: "click",
	label: "Click",
	points: [[0.5, 0.25]],
};
const type: ComputerStep = { type: "type", label: "Type 3 characters" };
const url = (id: string) => `/shot/${id}`;

test("steps belong to the screenshot they acted on", () => {
	const calls: ComputerCall[] = [
		{ id: "a", time: at(1), steps: [look], index: 1, screenshot: true },
		{
			id: "b",
			time: at(2),
			recipient: "Notes on Display 1",
			steps: [look, click, type],
			index: 3,
			screenshot: true,
		},
	];
	const frames = buildFrames(calls, url);
	assert.deepEqual(
		frames.map(({ id, src, steps, done }) => [id, src, steps.length, done]),
		[
			["a", "/shot/a", 2, 2],
			["b", "/shot/b", 0, 0],
		],
	);
	assert.equal(frames[0].recipient, "Notes on Display 1");
	assert.deepEqual(pointerPosition(frames, 0), [0.5, 0.25]);
	assert.equal(pointerPosition(frames, Date.parse(at(2))), undefined);
});

test("a failed call marks where it stopped and the next look starts over", () => {
	const frames = buildFrames(
		[
			{ id: "a", time: at(1), steps: [look], screenshot: true },
			{
				id: "b",
				time: at(2),
				steps: [click, type],
				index: 1,
				error: "target changed",
			},
			{ id: "c", time: at(3), error: "take a fresh screenshot" },
			{ id: "d", time: at(4), steps: [look], screenshot: true },
		],
		url,
	);
	assert.deepEqual(
		frames.map(({ src, done, error }) => [src, done, error]),
		[
			["/shot/a", 1, "target changed"],
			[undefined, 0, "take a fresh screenshot"],
			["/shot/d", 0, undefined],
		],
	);
});

test("the agent's first look replaces the preview", () => {
	const preview: ComputerCall = {
		id: "blob:preview",
		time: at(1),
		src: "blob:preview",
		screenshot: true,
		preview: true,
	};
	const first = { id: "a", time: at(2), steps: [look], screenshot: true };
	const running = {
		id: "b",
		time: at(3),
		steps: [click, type],
		index: 0,
		running: true,
	};
	assert.equal(buildFrames([preview], url)[0].src, "blob:preview");
	const frames = buildFrames([preview, first, running], url);
	assert.equal(frames.length, 1);
	assert.equal(frames[0].running, true);
	assert.deepEqual(pointerPosition(frames, Date.parse(at(1))), [0.5, 0.25]);
});

test("live calls replace their saved copy in order", () => {
	const saved = [
		{ id: "b", time: at(2) },
		{ id: "a", time: at(1) },
	];
	const merged = mergeCalls(saved, [{ id: "b", time: at(2), src: "blob:b" }]);
	assert.deepEqual(
		merged.map(({ id, src }: ComputerCall) => [id, src]),
		[
			["a", undefined],
			["b", "blob:b"],
		],
	);
});
