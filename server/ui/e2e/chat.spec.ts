import { expect, test, type Locator, type Page } from "@playwright/test";
import { SPINNER_VERBS } from "../src/spinnerVerbs.ts";
import { canonicalChatURI } from "../src/state/sessionStore.ts";
import type { ChatEntry } from "../src/types/session.ts";
import { addDays, dayKey } from "../src/utils/usage.ts";
import { ahpFixture } from "./ahpFixture.ts";
import { earlierTurns, expectChatEnd } from "./chatFixture.ts";

test.use({
	extraHTTPHeaders: { "X-Wingman-Instance": process.env.E2E_INSTANCE ?? "" },
});

async function scrollingChat(
	page: Page,
	count: number,
	streaming = true,
	active?: ChatEntry[],
) {
	const id = "scroll-chat";
	const fixture = await ahpFixture(page);
	const entries = earlierTurns(count);
	const channel = canonicalChatURI("wingman", id);
	let turnId = "current";
	if (active) entries.push(...active);
	else if (streaming)
		entries.push(
			{ id: turnId, type: "user", content: "Tell me more" },
			{
				id: "live",
				type: "assistant",
				content: "First paragraph.\n\n".repeat(50) + "Initial end.",
			},
		);
	fixture.add(
		"wingman",
		{ id, title: "Scrolling", updated_at: new Date().toISOString() },
		entries,
		streaming ? "streaming" : "idle",
	);
	const start = (text: string, id: string) => {
		turnId = id;
		fixture.send(channel, {
			type: "chat/turnStarted",
			turnId,
			startedAt: new Date().toISOString(),
			message: { text, origin: { kind: "user" } },
		});
	};
	fixture.onCommand = async (command) => {
		if (command.type === "send") start(command.text, command.id);
	};
	await page.goto(`/wingman/${id}`);
	const history = page.locator("[data-chat-history]").filter({ visible: true });
	const input = page
		.getByPlaceholder("Message Wingman…")
		.filter({ visible: true });
	const jump = page.getByRole("button", { name: /Jump to latest/ });
	await expect(input).toBeEnabled();
	if (streaming) await expect(history).toContainText("Initial end.");
	else if (count) await expect(history).toContainText(`Answer ${count - 1}.`);
	return {
		fixture,
		channel,
		history,
		input,
		jump,
		start,
		reply: (content: string) =>
			fixture.send(channel, {
				type: "chat/responsePart",
				turnId,
				part: { kind: "markdown", id: "live", content },
			}),
		append: async (marker: string) => {
			fixture.send(channel, {
				type: "chat/delta",
				turnId,
				partId: "live",
				content: "\n\n" + "Streaming.\n\n".repeat(10) + marker,
			});
			await expect(history).toContainText(marker);
		},
		finish: () =>
			fixture.send(channel, { type: "chat/turnComplete", turnId, duration: 1 }),
	};
}

test("chat scroll: a short send never creates a blank scrollable page", async ({
	page,
}) => {
	const { history, input, reply, finish } = await scrollingChat(page, 0, false);
	await input.fill("Say hello");
	await input.press("Enter");
	await expect(history).toContainText("Say hello");
	const overflow = () =>
		history.evaluate((el) => el.scrollHeight - el.clientHeight);
	expect(await overflow()).toBe(0);
	reply("Hello!");
	await expect(history).toContainText("Hello!");
	expect(await overflow()).toBe(0);
	finish();
	await expect(history.locator("[data-streaming]")).toHaveCount(0);
	expect(await overflow()).toBe(0);
});

test("chat scroll: sending while reading returns to the real end through the 80-turn boundary", async ({
	page,
}) => {
	const { history, input, jump, reply, append, finish } = await scrollingChat(
		page,
		80,
		false,
	);
	await expectChatEnd(history);
	await history.evaluate((el) => {
		el.scrollTop = 100;
	});
	await expect(jump).toBeVisible();
	await input.fill("Continue from here");
	await input.press("Enter");
	await expect(history).toContainText("Continue from here");
	await expect(history.locator("[data-virtual-transcript]")).toBeAttached();
	reply("Of course.");
	await expect(history).toContainText("Of course.");
	await expectChatEnd(history);
	for (let i = 0; i < 4; i++) {
		await append(`Sent chunk ${i}`);
		await expectChatEnd(history);
	}
	await history.evaluate((el) => {
		el.scrollTop = el.scrollHeight;
	});
	await expectChatEnd(history);
	finish();
	await expect(history.locator("[data-streaming]")).toHaveCount(0);
	await expectChatEnd(history);
});

for (const count of [5, 1000]) {
	test(`chat scroll: streaming output is followed until the user scrolls away (${count} earlier turns)`, async ({
		page,
	}) => {
		const { history, input, jump, append } = await scrollingChat(page, count);
		await expectChatEnd(history);
		await append("First chunk");
		await expectChatEnd(history);
		// One small trackpad movement must be enough to start reading.
		const before = await history.evaluate((el) => el.scrollTop);
		await history.hover();
		await page.mouse.wheel(0, -12);
		await expect
			.poll(() => history.evaluate((el) => el.scrollTop))
			.toBeLessThan(before);
		const reading = await history.evaluate((el) => el.scrollTop);
		await append("While reading");
		await expect(jump).toBeVisible();
		expect(await history.evaluate((el) => el.scrollTop)).toBeCloseTo(
			reading,
			0,
		);
		await page.mouse.wheel(0, 4000);
		await expectChatEnd(history);
		await expect(jump).toBeHidden();
		await append("After returning");
		await expectChatEnd(history);
		await input.fill("Draft\n".repeat(6));
		await expectChatEnd(history);
		await page.setViewportSize({ width: 860, height: 600 });
		await expectChatEnd(history);
		// Jump while the resize is settling. In a windowed history, measuring
		// the first rows can change the scroll limit before the scroll event.
		await history.evaluate((el) => {
			el.scrollTop = 0;
		});
		await expect(
			history.getByText("Question 0", { exact: true }),
		).toBeInViewport();
		await expect(jump).toBeVisible();
		await append("New while at the start");
		await expect(jump).toContainText("New output");
		await expect(
			history.getByText("Question 0", { exact: true }),
		).toBeInViewport();
		await jump.click();
		await expectChatEnd(history);
		await append("After jumping");
		await expectChatEnd(history);
	});
}

test("chat scroll: a remote turn keeps the reader on the same text as virtualization starts", async ({
	page,
}) => {
	const { history, jump, start, reply } = await scrollingChat(page, 80, false);
	const anchor = history.locator('[data-entry-id="a-37"]');
	await anchor.evaluate((el) => el.scrollIntoView({ block: "center" }));
	await expect(jump).toBeVisible();
	const before = await anchor.evaluate((el) => el.getBoundingClientRect().top);
	start("Another question", "elsewhere");
	reply("Another answer.");
	await expect(history).toContainText("Another answer.");
	await expect(history.locator("[data-virtual-transcript]")).toBeAttached();
	await expect(anchor).toBeInViewport();
	expect(
		await anchor.evaluate((el) => el.getBoundingClientRect().top),
	).toBeCloseTo(before, 0);
	await jump.click();
	await expectChatEnd(history);
});

async function rememberReadingPosition(history: Locator) {
	const position = () =>
		history.evaluate(async (el) => {
			for (let i = 0; i < 3; i++) await new Promise(requestAnimationFrame);
			const top = el.getBoundingClientRect().top;
			const entry = Array.from(
				el.querySelectorAll<HTMLElement>("[data-entry-id]"),
			).find((e) => e.getBoundingClientRect().bottom > top);
			if (!entry) throw new Error("No visible chat entry");
			return {
				id: entry.dataset.entryId,
				top: entry.getBoundingClientRect().top,
			};
		});
	const before = await position();
	return async () => {
		const next = await position();
		expect(next.id).toBe(before.id);
		// scrollTop is rounded to device pixels on each layout change.
		expect(Math.abs(next.top - before.top)).toBeLessThanOrEqual(1);
	};
}

for (const count of [20, 250]) {
	test(`chat scroll: workspace layout changes preserve the end and a reader (${count} earlier turns)`, async ({
		page,
	}) => {
		const { history, append, jump, finish } = await scrollingChat(
			page,
			count,
			true,
			[
				{ id: "current", type: "user", content: "How is the build going?" },
				{
					id: "live",
					type: "assistant",
					content:
						"Results from the first part of the test suite. ".repeat(80) +
						"Initial end.",
				},
			],
		);
		const click = async (name: string) =>
			page.getByRole("button", { name, exact: true }).click();
		await expectChatEnd(history);
		await click("Open workspace");
		await append("While split");
		await expectChatEnd(history);
		await click("Files");
		await click("Enter fullscreen");
		await expect(history).toBeHidden();
		await click("Exit fullscreen");
		await append("After fullscreen");
		await expectChatEnd(history);
		await click("Hide workspace");
		await append("After closing");
		await expectChatEnd(history);

		await history.evaluate((el) => {
			el.scrollTop = el.scrollHeight / 3;
		});
		await expect(jump).toBeVisible();
		const checkPosition = await rememberReadingPosition(history);
		await click("Open workspace");
		await append("While reading");
		await checkPosition();
		await click("Hide workspace");
		await checkPosition();
		await jump.click();
		await append("Back at the end");
		await expectChatEnd(history);
		finish();
		await expect(history.locator("[data-chat-working]")).toHaveCount(0);
		await expectChatEnd(history);
	});
}

for (const layout of [
	"mixed turns",
	"soft-wrapped text and tables",
	"progress and collapsed tools",
	"file changes and checks",
]) {
	test(`chat scroll: measuring ${layout} keeps the native scrollbar steady in both directions`, async ({
		page,
	}) => {
		const entries = earlierTurns(145);
		const pending = Promise.withResolvers<void>();
		if (layout === "mixed turns") {
			for (let i = 0; i < 145; i += 5) {
				const entry = entries[i * 2 + 1];
				entry.content +=
					i % 10
						? "\n\n" + "Another paragraph.\n\n".repeat(120)
						: "\n\n```sh\n" + "echo hello\n".repeat(180) + "```";
			}
		} else if (layout === "progress and collapsed tools") {
			for (let i = 144; i >= 0; i--) {
				entries.splice(
					2 * i + 1,
					0,
					{
						type: "assistant",
						id: `start-${i}`,
						content: "Checking the build.",
					},
					...Array.from({ length: 1 + (i % 8) }, (_, j) =>
						commandEntry(`check-${i}-${j}`, 5),
					),
					{
						type: "reasoning",
						id: `reason-${i}`,
						content: "**Reviewing results**",
					},
					commandEntry(`final-${i}`, 5),
				);
			}
		} else if (layout === "file changes and checks") {
			const reviews = Array.from({ length: 145 }, (_, i) => ({
				id: `review-${i}`,
				inputId: `q-${i}`,
				outcome: "complete",
				files: Array.from({ length: 1 + (i % 8) }, (_, f) => ({
					path: `pkg/handler${f}.go`,
					added: 12,
					removed: 2,
				})),
				checks: [{ command: "go test ./...", outcome: "passed" }],
				validation: "passed",
			}));
			await page.route("**/reviews", async (route) => {
				await pending.promise;
				await route.fulfill({ json: reviews });
			});
		} else {
			for (let i = 0; i < 145; i++) {
				const entry = entries[2 * i + 1];
				entry.content +=
					"\n\n" +
					(i % 6 === 0
						? "| Package | Version |\n| --- | --- |\n" +
							"| Go | 1.28 |\n".repeat(25)
						: "Work in progress.\n".repeat(i % 4 === 0 ? 90 : 4));
			}
		}
		const fixture = await ahpFixture(page);
		fixture.add(
			"wingman",
			{ id: "mixed", title: "mixed", updated_at: new Date().toISOString() },
			entries,
		);
		await page.goto("/wingman/mixed");
		const history = page
			.locator("[data-chat-history]")
			.filter({ visible: true });
		await expect(history).toContainText("Answer 144.");
		if (layout === "file changes and checks") {
			// The separate review request can finish while the user is reading.
			await expectChatEnd(history);
			await history.evaluate((el) => {
				el.scrollTop = el.scrollHeight / 2;
			});
			const jump = page.getByRole("button", { name: /Jump to latest/ });
			await expect(jump).toBeVisible();
			const check = await rememberReadingPosition(history);
			pending.resolve();
			const last = history.locator("[data-turn-review]").last();
			await expect(last).toBeAttached();
			await check();
			await jump.click();
			await expect(last).toBeInViewport();
		}
		await expectChatEnd(history);
		const samples = await history.evaluate(async (el) => {
			// scrollHeight governs thumb size. Measure travel in pixels on the
			// track, so a layout correction can't silently reverse a drag.
			const samples = [];
			const viewport = el.getBoundingClientRect();
			for (let i = -16; i <= 16; i++) {
				const target = Math.abs(i) / 16;
				el.scrollTop = target * (el.scrollHeight - el.clientHeight);
				for (let frame = 0; frame < 3; frame++)
					await new Promise(requestAnimationFrame);
				const fraction = el.scrollTop / (el.scrollHeight - el.clientHeight);
				const rendered = Array.from(el.querySelectorAll("[data-entry-id]"));
				samples.push({
					height: el.scrollHeight,
					thumb: el.clientHeight ** 2 / el.scrollHeight,
					drift: Math.abs(fraction - target) * el.clientHeight,
					visible: rendered.some((entry) => {
						const r = entry.getBoundingClientRect();
						return r.bottom > viewport.top && r.top < viewport.bottom;
					}),
				});
			}
			return samples;
		});
		const heights = samples.map((s) => s.height);
		const thumbs = samples.map((s) => s.thumb);
		expect(Math.max(...heights) / Math.min(...heights)).toBeLessThan(1.1);
		expect(Math.max(...thumbs) - Math.min(...thumbs)).toBeLessThan(1);
		expect(Math.max(...samples.map((s) => s.drift))).toBeLessThan(5);
		expect(samples.filter((s) => !s.visible)).toEqual([]);
		await expectChatEnd(history);
	});
}

test("chat scroll: long paths wrap in the chat and horizontal scrolling stays inside code", async ({
	page,
}) => {
	const path = "src/" + "longFilename".repeat(15) + ".ts";
	const { history, jump } = await scrollingChat(page, 120, true, [
		{ id: "current", type: "user", content: "Check " + path },
		{ id: "status", type: "reasoning", content: `**Checking ${path}**` },
		{
			id: "details",
			type: "reasoning",
			content: `**Reviewing ${path}**\n\nMore details.`,
		},
		{
			id: "live",
			type: "assistant",
			content: "Initial end.\n\n```sh\ncat " + path + "\n```",
		},
	]);
	await expectChatEnd(history);
	const checkWidth = async () => {
		const width = await history.evaluate((el) => ({
			overflow: el.scrollWidth - el.clientWidth,
			left: el.scrollLeft,
		}));
		expect(width).toEqual({ overflow: 0, left: 0 });
	};
	await checkWidth();
	await page
		.getByRole("button", { name: "Open workspace", exact: true })
		.click();
	await expectChatEnd(history);
	await checkWidth();
	const code = history.locator("[data-markdown-code] pre");
	await code.hover();
	await page.mouse.wheel(240, 0);
	await expect
		.poll(() => code.evaluate((el) => el.scrollLeft))
		.toBeGreaterThan(0);
	await history.hover({ position: { x: 10, y: 50 } });
	await page.mouse.wheel(80, -120);
	await expect(jump).toBeVisible();
	await checkWidth();
	await jump.click();
	await expectChatEnd(history);
});

test("chat scroll: keyboard users can leave a stream, reach the end and keep following", async ({
	page,
}) => {
	const { history, jump, append } = await scrollingChat(page, 160);
	await expectChatEnd(history);
	const region = page.getByRole("region", { name: "Chat history" });
	await region.focus();
	await expect(region).toBeFocused();
	await Promise.all([region.press("Home"), append("Arriving during Home")]);
	await expect(
		history.getByText("Question 0", { exact: true }),
	).toBeInViewport();
	await append("Reading the beginning");
	await expect(jump).toBeVisible();
	await expect(
		history.getByText("Question 0", { exact: true }),
	).toBeInViewport();
	await region.press("End");
	await expectChatEnd(history);
	await expect(jump).toBeHidden();
	await append("Following the keyboard");
	await expectChatEnd(history);
});

test("chat scroll: expanding a long thought keeps the disclosure under the pointer", async ({
	page,
}) => {
	const entries: ChatEntry[] = [
		...earlierTurns(100),
		{ id: "request", type: "user", content: "Explain your approach" },
		{
			id: "thinking",
			type: "reasoning",
			content: "Here is a long explanation.\n".repeat(80),
		},
		{ id: "answer", type: "assistant", content: "Final answer." },
	];
	const fixture = await ahpFixture(page);
	fixture.add(
		"wingman",
		{ id: "expand", title: "expand", updated_at: new Date().toISOString() },
		entries,
	);
	await page.goto("/wingman/expand");
	const history = page.locator("[data-chat-history]").filter({ visible: true });
	await expectChatEnd(history);
	const button = history.getByRole("button", { name: "Thought", exact: true });
	const before = await button.evaluate((el) => el.getBoundingClientRect().top);
	await button.click();
	await expect(history).toContainText("Here is a long explanation.");
	await expect(
		page.getByRole("button", { name: /Jump to latest/ }),
	).toBeVisible();
	expect(
		await button.evaluate((el) => el.getBoundingClientRect().top),
	).toBeCloseTo(before, 0);
	await button.click();
	await expectChatEnd(history);
});

function commandEntry(id: string, lines: number): ChatEntry {
	return {
		id,
		type: "tool",
		content: "",
		toolName: "Run command",
		toolKind: "execute",
		toolHint: "go test ./...",
		toolArgs: JSON.stringify({ command: "go test ./..." }),
		toolResult: Array.from(
			{ length: lines },
			(_, i) => `Output line ${i} from tests`,
		).join("\n"),
	};
}

for (const count of [0, 250]) {
	test(`chat scroll: alternating streamed text and tool calls follow without input (${count} earlier turns)`, async ({
		page,
	}) => {
		const { history, fixture, channel, jump, finish } = await scrollingChat(
			page,
			count,
		);
		const sendPart = (part: object) =>
			fixture.send(channel, {
				type: "chat/responsePart",
				turnId: "current",
				part,
			});
		await expectChatEnd(history);
		for (let i = 0; i < 6; i++) {
			const id = `progress-${i}`;
			const preceding = history.locator(
				`[data-entry-id="${i ? `progress-${i - 1}` : "live"}"]`,
			);
			const paragraph = await preceding.elementHandle();
			for (let j = 0; j < 5; j++) {
				sendPart({
					kind: "toolCall",
					toolCall: fixture.tool(commandEntry(`check-${i}-${j}`, 3)),
				});
				await page.evaluate(() => new Promise(requestAnimationFrame));
			}
			await expect(
				history.getByRole("button", {
					name: "Ran 5 commands",
					expanded: false,
				}),
			).toHaveCount(i + 1);
			expect(await paragraph!.evaluate((el) => el.isConnected)).toBe(true);
			await expect(
				history.getByRole("button", { name: /Run command/ }),
			).toHaveCount(0);
			await expectChatEnd(history);
			sendPart({ kind: "markdown", id, content: `Results for batch ${i}. ` });
			for (let j = 0; j < 3; j++) {
				fixture.send(channel, {
					type: "chat/delta",
					turnId: "current",
					partId: id,
					content:
						"One more test passed. ".repeat(10) + `Batch ${i}, part ${j}.\n\n`,
				});
				await page.evaluate(() => new Promise(requestAnimationFrame));
			}
			await expect(history).toContainText(`Batch ${i}, part 2.`);
			await expectChatEnd(history);
			await expect(history.locator("[data-chat-working]")).toBeInViewport();
			await expect(jump).toBeHidden();
		}
		finish();
		await expect(history.locator("[data-chat-working]")).not.toBeAttached();
		await expect(
			history.getByRole("button", { name: "Ran 5 commands", expanded: false }),
		).toHaveCount(6);
		await expect(history).toContainText("Results for batch 0.");
		await expectChatEnd(history);
	});
}

test("chat scroll: a wheel gesture during continuous output can pause and resume a long turn", async ({
	page,
}) => {
	const { history, fixture, channel, jump, finish } = await scrollingChat(
		page,
		200,
		true,
		[
			{ type: "user", id: "current", content: "Run the test suite." },
			...Array.from({ length: 500 }, (_, i) => commandEntry(`run-${i}`, 1)),
			{ id: "live", type: "assistant", content: "Initial end." },
		],
	);
	await expectChatEnd(history);
	await history.hover();
	// Interleave real wheel input with a delta every frame. Waiting for a
	// quiet transcript before scrolling misses both event orderings.
	let n = 0;
	const stream = async (frames: number) => {
		for (let i = 0; i < frames; i++) {
			fixture.send(channel, {
				type: "chat/delta",
				turnId: "current",
				partId: "live",
				content: `\n\nProgress ${++n}.`,
			});
			await page.evaluate(() => new Promise(requestAnimationFrame));
		}
	};
	for (let i = 0; i < 3; i++) {
		await stream(3);
		await Promise.all([page.mouse.wheel(0, -12), stream(12)]);
		await expect(jump).toBeVisible();
		const reading = await history.evaluate((el) => el.scrollTop);
		await stream(3);
		await expect(history).toContainText(`Progress ${n}.`);
		expect(await history.evaluate((el) => el.scrollTop)).toBe(reading);
		await stream(3);
		await Promise.all([page.mouse.wheel(0, 5000), stream(10)]);
		await expect(history).toContainText(`Progress ${n}.`);
		await expectChatEnd(history);
		await expect(jump).toBeHidden();
	}
	finish();
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	await expectChatEnd(history);
});

test("chat scroll: an open tool group survives new calls and reports failures when closed", async ({
	page,
}) => {
	const { history, fixture, channel, jump, finish } = await scrollingChat(
		page,
		100,
	);
	const tool = (entry: ChatEntry) =>
		fixture.send(channel, {
			type: "chat/responsePart",
			turnId: "current",
			part: { kind: "toolCall", toolCall: fixture.tool(entry) },
		});
	tool({ ...commandEntry("build", 0), toolResult: undefined });
	const group = history.locator("[data-tool-group] > button").first();
	await expect(group).toHaveAttribute("aria-expanded", "false");
	await expect(group).toContainText("Running a command");
	await expectChatEnd(history);
	await group.click();
	const command = history
		.locator('[data-entry-id="build"]')
		.getByRole("button", { name: /Run command/ });
	await command.click();
	await expect(jump).toBeVisible();
	fixture.send(channel, {
		type: "chat/toolCallComplete",
		turnId: "current",
		toolCallId: "build",
		result: {
			success: false,
			pastTenseMessage: "Build failed",
			content: [{ type: "text", text: "Compiler error" }],
		},
	});
	await expect(command).toContainText("Failed");
	tool(commandEntry("retry", 2));
	await expect(group).toContainText("Ran 2 commands");
	await expect(group).toContainText("1 failed");
	await expect(command).toHaveAttribute("aria-expanded", "true");
	await expect(history).toContainText("Compiler error");
	await group.click();
	await expect(history).not.toContainText("Compiler error");
	await expect(group).toContainText("1 failed");
	await expectChatEnd(history);
	finish();
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	await expect(group).toContainText("1 failed");
	await group.click();
	await expect(history).toContainText("Compiler error");
});

for (const count of [4, 200]) {
	test(`chat scroll: inspect tool output, scroll manually and resume following (${count} earlier turns)`, async ({
		page,
	}) => {
		const { history, jump, append, finish } = await scrollingChat(
			page,
			count,
			true,
			[
				{ id: "current", type: "user", content: "Check the tests." },
				commandEntry("command", 1000),
				{ id: "live", type: "assistant", content: "Initial end." },
			],
		);
		await expectChatEnd(history);
		const command = history.locator('[data-entry-id="command"]');
		const group = history.getByRole("button", {
			name: "Ran a command",
			exact: true,
		});
		const groupTop = await group.evaluate(
			(el) => el.getBoundingClientRect().top,
		);
		await group.click();
		await expect(group).toHaveAttribute("aria-expanded", "true");
		expect(
			await group.evaluate((el) => el.getBoundingClientRect().top),
		).toBeCloseTo(groupTop, 0);
		const button = command.getByRole("button", { name: /Run command/ });
		const headerTop = () =>
			button.evaluate((b) => b.getBoundingClientRect().top);
		const initial = await headerTop();
		await button.click();
		await expect(jump).toBeVisible();
		await append("During inspection");
		expect(await headerTop()).toBeCloseTo(initial, 0);
		// Scroll down to the end of the preview, then use the nested scroller.
		await command.getByRole("button", { name: /Show all/ }).click();
		const output = command.locator("[data-virtual-output]");
		await expect(output).toBeInViewport();
		await output.hover();
		const top = () => history.evaluate((el) => el.scrollTop);
		const outerBefore = await top();
		await page.mouse.wheel(0, 325);
		await expect
			.poll(() => output.evaluate((el) => el.scrollTop))
			.toBeGreaterThan(0);
		expect(await top()).toBe(outerBefore);
		await history.hover({ position: { x: 10, y: 30 } });
		await page.mouse.wheel(0, -370);
		await expect.poll(top).toBeLessThan(outerBefore - 100);
		const reading = await top();
		await append("Reading earlier output");
		expect(await top()).toBe(reading);
		await expect(jump).toBeVisible();
		await page.mouse.wheel(0, 5000);
		await expectChatEnd(history);
		await append("Following again");
		await expectChatEnd(history);
		await expect(jump).toBeHidden();
		finish();
		await expect(history.locator("[data-streaming]")).toHaveCount(0);
		await expectChatEnd(history);
	});
}

test("chat scroll: a completed edit stays at the end when its summary replaces the working word", async ({
	page,
}) => {
	const reviews = Promise.withResolvers<void>();
	await page.route("**/reviews", async (route) => {
		await reviews.promise;
		await route.fulfill({
			json: [
				{
					id: "edit",
					inputId: "current",
					outcome: "complete",
					files: [{ path: "answer.go", added: 1, removed: 0 }],
					checks: [],
					validation: "not_run",
				},
			],
		});
	});
	const { history, jump, finish } = await scrollingChat(page, 0, true, [
		{ id: "current", type: "user", content: "Make a change." },
		commandEntry("command", 8),
		{
			id: "live",
			type: "assistant",
			content: "Initial end.\n\n" + "Testing the change.\n\n".repeat(190),
		},
	]);
	await expectChatEnd(history);
	const tool = history.locator('[data-entry-id="command"] button').first();
	await history
		.getByRole("button", { name: "Ran a command", exact: true })
		.click();
	await tool.click();
	await jump.click();
	await expectChatEnd(history);
	finish();
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	reviews.resolve();
	await expect(history.locator("[data-turn-review]")).toBeAttached();
	await expectChatEnd(history);
	await expect(tool).toHaveAttribute("aria-expanded", "true");
	await expect(jump).toBeHidden();
});

test("chat scroll: scrolling up inside an open tool leaves the chat following", async ({
	page,
}) => {
	const { history, jump, append } = await scrollingChat(page, 100, true, [
		{ id: "current", type: "user", content: "Inspect the test results." },
		commandEntry("command", 1000),
		{ id: "live", type: "assistant", content: "Initial end." },
	]);
	await expectChatEnd(history);
	const tool = history.locator('[data-entry-id="command"]');
	await history
		.getByRole("button", { name: "Ran a command", exact: true })
		.click();
	await tool.getByRole("button", { name: /Run command/ }).click();
	await tool.getByRole("button", { name: /Show all/ }).click();
	// The full output has its own capped viewport. Replacing the taller
	// preview may already have clamped the outer scroll to the end.
	await history.evaluate((el) => {
		el.scrollTop = el.scrollHeight;
	});
	await expectChatEnd(history);
	const output = tool.locator("[data-virtual-output]");
	await expect(output).toBeInViewport();
	await output.hover();
	const innerTop = () => output.evaluate((el) => el.scrollTop);
	await page.mouse.wheel(0, 300);
	await expect.poll(innerTop).toBeGreaterThan(200);
	await page.mouse.wheel(0, -150);
	await expect.poll(innerTop).toBeLessThan(200);
	await append("After scrolling tool output");
	await expectChatEnd(history);
	await expect(jump).toBeHidden();
});

test("chat scroll: inspecting a tool survives completion and leaving the virtual window", async ({
	page,
}) => {
	const { history, jump, finish, start } = await scrollingChat(
		page,
		160,
		true,
		[
			{ id: "current", type: "user", content: "A long test suite" },
			{ id: "progress", type: "assistant", content: "Working.\n\n".repeat(12) },
			commandEntry("command", 50),
			{ id: "live", type: "assistant", content: "Initial end." },
		],
	);
	await expectChatEnd(history);
	const tool = history.locator('[data-entry-id="command"]');
	await history
		.getByRole("button", { name: "Ran a command", exact: true })
		.click();
	const header = tool.getByRole("button", { name: /Run command/ });
	await header.click();
	await expect(jump).toBeVisible();
	await history.hover();
	const position = () => tool.evaluate((el) => el.getBoundingClientRect().top);
	const initial = await position();
	await page.mouse.wheel(0, 310);
	await expect.poll(position).toBeLessThan(initial - 250);
	const before = await position();
	finish();
	await expect(history.locator("[data-streaming]")).toHaveCount(0);
	await expect(header).toHaveAttribute("aria-expanded", "true");
	expect(Math.abs((await position()) - before)).toBeLessThanOrEqual(1);
	start("Try again", "later");
	await expect(history).toContainText("Try again");
	await history.evaluate((el) => {
		el.scrollTop = 0;
	});
	await expect(
		history.getByText("Question 0", { exact: true }),
	).toBeInViewport();
	await expect(tool).not.toBeAttached();
	await jump.click();
	await expectChatEnd(history);
	await expect(tool).toContainText("Output line 49");
});

test("chat scroll: one working word stays at the end through thinking, tools and streamed text", async ({
	page,
}) => {
	const { history, fixture, channel, start, reply, append, finish, jump } =
		await scrollingChat(page, 120, false);
	const indicator = history.locator("[data-chat-working]");
	await expect(indicator).not.toBeAttached();
	start("Work on this", "busy");
	await expect(indicator).toBeInViewport();
	const word = await indicator.locator(".text-shimmer").innerText();
	expect(SPINNER_VERBS).toContain(word.replace("…", ""));
	const expectWorking = async () => {
		await expectChatEnd(history);
		await expect(indicator).toHaveCount(1);
		await expect(indicator).toContainText(word);
		await expect(indicator).toContainText(/\d+s · esc to interrupt/);
		await expect(indicator).toBeInViewport();
	};
	await expectWorking();
	fixture.send(channel, {
		type: "chat/responsePart",
		turnId: "busy",
		part: { kind: "reasoning", id: "plan", content: "Considering options." },
	});
	const thinking = history.getByRole("button", { name: "Thinking" });
	await expect(thinking).toHaveAttribute("aria-expanded", "false");
	await expect(history).not.toContainText("Considering options.");
	await expectWorking();
	fixture.send(channel, {
		type: "chat/responsePart",
		turnId: "busy",
		part: { kind: "toolCall", toolCall: fixture.tool(commandEntry("tool", 2)) },
	});
	await expect(history).toContainText("Ran a command");
	await expectWorking();
	reply("Streaming the answer.");
	await expect(history).toContainText("Streaming the answer.");
	await expectWorking();
	await history.evaluate((el) => {
		el.scrollTop = 0;
	});
	await expect(jump).toBeVisible();
	await append("While away");
	await expect(indicator).not.toBeInViewport();
	await jump.click();
	await expectWorking();
	finish();
	await expect(indicator).not.toBeAttached();
	await expectChatEnd(history);
});

test("chat scroll: thoughts and tools between two messages share one row that never changes height", async ({
	page,
}) => {
	const { history, fixture, channel, start, reply, finish } =
		await scrollingChat(page, 95, false);
	const part = (part: object) =>
		fixture.send(channel, {
			type: "chat/responsePart",
			turnId: "build",
			part,
		});
	const think = (partId: string, change: object) =>
		fixture.send(channel, {
			type: "chat/reasoning",
			turnId: "build",
			partId,
			content: "",
			...change,
		});
	start("Build a shell", "build");
	part({ kind: "reasoning", id: "r0", content: "**Building rust-" });
	const group = history.locator("[data-tool-group]");
	const summary = group.getByRole("button").first();
	await expect(summary).toHaveText("Thinking");
	think("r0", { content: "shell head**\n\nStart with the parser." });
	await expect(summary).toHaveText("Building rust-shell head");
	await expect(summary).toHaveAttribute("aria-expanded", "false");
	const place = () =>
		group.evaluate((el) => {
			const { top, height } = el.getBoundingClientRect();
			return { top: Math.round(top), height: Math.round(height) };
		});
	await expectChatEnd(history);
	const before = await place();
	for (let i = 1; i <= 3; i++) {
		think(`r${i - 1}`, { duration: 2000 });
		// Blank text between two calls does not start another row.
		part({ kind: "markdown", id: `blank-${i}`, content: "\n" });
		part({
			kind: "toolCall",
			toolCall: fixture.tool(commandEntry(`run-${i}`, 3)),
		});
		await expect(summary).toContainText(
			i === 1 ? "Ran a command" : `Ran ${i} commands`,
		);
		await expect(summary).toContainText(`thought for ${2 * i}s`);
		expect(await place()).toEqual(before);
		part({
			kind: "reasoning",
			id: `r${i}`,
			content:
				`**Step ${i}${" with a long heading".repeat(12)}**\n\n` +
				"Run `cargo test` in **debug** mode. ".repeat(20),
		});
		await expect(summary).toContainText(`Step ${i}`);
		await expect(summary).not.toContainText("cargo test");
		expect(await place()).toEqual(before);
	}
	await expect(group).toHaveCount(1);
	await expectChatEnd(history);
	reply("The build passed.");
	await expect(history).toContainText("The build passed.");
	await expect(summary).toContainText("Ran 3 commands");
	finish();
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	await expectChatEnd(history);
	await summary.click();
	await expect(group.locator(".chat-thinking")).toHaveCount(4);
	await expect(group.locator('[data-entry-id="r0"]')).toContainText(
		"Start with the parser.",
	);
	await expect(group.locator('[data-entry-id="r1"] code').first()).toHaveText(
		"cargo test",
	);
	await expect(group.getByRole("button", { name: /^Run command/ })).toHaveCount(
		3,
	);
});

test("chat scroll: consecutive Codex headings share a status that keeps the latest title and stays open", async ({
	page,
}) => {
	const { history, fixture, channel, jump, finish } = await scrollingChat(
		page,
		100,
	);
	const thinking = (id: string, content: string, duration: number) =>
		fixture.send(channel, {
			type: "chat/responsePart",
			turnId: "current",
			part: { kind: "reasoning", id, content, duration },
		});
	thinking(
		"first",
		"**Updating the view**\n\n*Designing scroll sync*\n\n**Preserving viewport anchors**",
		14000,
	);
	const group = history.locator("[data-tool-group]");
	const summary = group.getByRole("button");
	await expect(summary).toHaveText("Preserving viewport anchors");
	await expect(summary).toHaveAttribute("aria-expanded", "false");
	thinking("next", "**Checking offsets**", 9000);
	await expect(summary).toHaveText("Checking offsets");
	await expect(group).toHaveCount(1);
	await expectChatEnd(history);
	await summary.click();
	await expect(summary).toHaveAttribute("aria-expanded", "true");
	await expect(group.locator(".chat-thinking p")).toHaveText([
		"Updating the view",
		"Designing scroll sync",
		"Preserving viewport anchors",
		"Checking offsets",
	]);
	await expect(jump).toBeVisible();
	await jump.click();
	finish();
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	await expect(summary).toHaveAttribute("aria-expanded", "true");
	await expect(summary).toContainText("23s");
	await expectChatEnd(history);
	await summary.click();
	await expect(group).not.toContainText("Designing scroll sync");
	await expect(summary).toContainText("Checking offsets");
});

test("chat scroll: a delayed send receipt respects a newer scroll gesture", async ({
	page,
}) => {
	const { history, input, fixture, jump, start, reply, append } =
		await scrollingChat(page, 145, false);
	await expectChatEnd(history);
	const receipt = Promise.withResolvers<void>();
	fixture.onCommand = async (command) => {
		if (command.type !== "send") return;
		start(command.text, command.id);
		await receipt.promise;
	};
	await input.fill("Check it again");
	await input.press("Enter");
	await expect(history).toContainText("Check it again");
	reply("First pass");
	await expect(history).toContainText("First pass");
	await expectChatEnd(history);
	await history.hover();
	await page.mouse.wheel(0, -360);
	await expect(jump).toBeVisible();
	const reading = await history.evaluate((el) => el.scrollTop);
	receipt.resolve();
	await expect(input).toHaveValue("");
	await append("Delivery confirmed");
	await expect(jump).toBeVisible();
	expect(await history.evaluate((el) => el.scrollTop)).toBeCloseTo(reading, 0);
	await jump.click();
	await expectChatEnd(history);
});

test("chat settings: change text and code live, remember values, and restore the defaults", async ({
	page,
}) => {
	await page.emulateMedia({ colorScheme: "dark" });
	const { history, input } = await scrollingChat(page, 1, true, [
		{ id: "current", type: "user", content: "Show the compiler flags" },
		{
			id: "live",
			type: "assistant",
			content: "Initial end. Use `go test`.\n\n```sh\ngo test ./...\n```",
		},
	]);
	const dialog = page.getByRole("dialog", { name: "Settings" });
	const prose = history.locator('[data-entry-id="live"] p').first();
	const bubble = history.locator(".chat-user-message").last();
	const code = history.locator('[data-entry-id="live"] code');
	await expect(code).toHaveCount(2);
	const checkFonts = async (textSize: number, codeSize: number) => {
		for (const element of [prose, bubble, input])
			await expect(element).toHaveCSS("font-size", textSize + "px");
		for (const element of [code.first(), code.last()])
			await expect(element).toHaveCSS("font-size", codeSize + "px");
	};
	await checkFonts(15, 13);
	await input.focus();
	await page.keyboard.press("Control+,");
	await expect(
		dialog.getByRole("button", { name: "Close settings" }),
	).toBeFocused();
	await dialog.getByLabel("Theme", { exact: true }).selectOption("light");
	await dialog.getByLabel("Chat font size").selectOption("18");
	await dialog.getByLabel("Code font size").selectOption("16");
	await dialog.getByLabel("Code font", { exact: true }).fill("Courier New");
	await expect(dialog.locator("pre")).toHaveCSS("font-size", "16px");
	await expect(dialog.locator("pre")).toHaveCSS("font-family", /Courier New/);
	await expect(dialog.locator(".chat-prose")).toHaveCSS("font-size", "18px");
	await page.keyboard.press("Escape");
	await expect(input).toBeFocused();
	await checkFonts(18, 16);
	await expect(code.last()).toHaveCSS("font-family", /Courier New/);
	await page.reload();
	await checkFonts(18, 16);
	await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
	await page
		.getByRole("button", { name: "Show sessions", exact: true })
		.hover();
	await page.getByRole("button", { name: "Settings", exact: true }).click();
	await dialog.getByRole("button", { name: "Restore defaults" }).click();
	await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
	await dialog.getByRole("button", { name: "Close settings" }).click();
	await checkFonts(15, 13);
	await expect(code.last()).not.toHaveCSS("font-family", /Courier New/);
});

test("chat settings: resizing and disabling virtualization preserve the visible entry while reading", async ({
	page,
}) => {
	const { history, input, jump, reply, append } = await scrollingChat(
		page,
		250,
		false,
	);
	await expectChatEnd(history);
	await history.evaluate((el) => {
		el.scrollTop = el.scrollHeight / 2;
	});
	await expect(jump).toBeVisible();
	const check = await rememberReadingPosition(history);
	const dialog = page.getByRole("dialog", { name: "Settings" });
	await page.keyboard.press("ControlOrMeta+,");
	await dialog.getByLabel("Chat font size").selectOption("18");
	await check();
	const virtualize = dialog.getByRole("switch", {
		name: "Virtualize long chats",
	});
	await virtualize.click();
	await expect(history.locator("[data-entry-id]")).toHaveCount(500);
	await check();
	await virtualize.click();
	await expect(history.locator("[data-virtual-transcript]")).toBeAttached();
	await check();
	await dialog
		.getByRole("switch", { name: "Scroll to the bottom on send" })
		.click();
	await page.keyboard.press("Escape");
	await input.fill("Please keep my place");
	await input.press("Enter");
	await expect(history).toContainText("Please keep my place");
	reply("Done.");
	await append("Still reading");
	await check();
	await jump.click();
	await expectChatEnd(history);
	await append("Caught up");
	await expectChatEnd(history);
});

test("chat settings: a new native window shows local totals without a chat switcher", async ({
	page,
}) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "macos" } });
	});
	await page.route("**/api/usage", (route) => route.fulfill({ status: 404 }));
	await page.route("**/app/usage", (route) =>
		route.fulfill({
			json: [
				{
					date: dayKey(new Date()),
					model: "Window model",
					requests: 3,
					errors: 0,
					input_tokens: 250,
					output_tokens: 10,
				},
			],
		}),
	);
	await page.goto("/wingman");
	await expect(page.getByPlaceholder("Message Wingman…")).toBeEnabled();
	await page.keyboard.press("ControlOrMeta+,");
	const dialog = page.getByRole("dialog", { name: "Settings" });
	await dialog.getByRole("button", { name: "Usage", exact: true }).click();
	await expect(dialog).toContainText("260 tokens, 3 requests");
	await expect(dialog).toContainText("Window model");
	await expect(dialog.getByLabel("Usage source")).toHaveCount(0);
	await expect(dialog).toContainText("all apps using the Wingman gateway");
});

test("chat settings: a failed Usage module leaves the draft and live chat intact", async ({
	page,
}) => {
	await page.route("**/assets/UsagePanel.js", (route) =>
		route.fulfill({
			contentType: "text/html",
			body: "<!doctype html><title>Old UI</title>",
		}),
	);
	const { input, append } = await scrollingChat(page, 0);
	await input.fill("Keep this draft");
	await page.keyboard.press("ControlOrMeta+,");
	const dialog = page.getByRole("dialog", { name: "Settings" });
	await dialog.getByRole("button", { name: "Usage", exact: true }).click();
	await expect(dialog.getByRole("alert")).toContainText("Couldn’t open Usage");
	await dialog.getByRole("button", { name: "Appearance" }).click();
	await expect(dialog.getByLabel("Chat font size")).toBeVisible();
	await dialog.getByRole("button", { name: "Close settings" }).click();
	await expect(input).toHaveValue("Keep this draft");
	await append("Still streaming");
});

test("chat settings: add, edit and remove an MCP server without a restart", async ({
	page,
}) => {
	await scrollingChat(page, 0);
	await page.keyboard.press("ControlOrMeta+,");
	const dialog = page.getByRole("dialog", { name: "Settings" });
	await dialog.getByRole("button", { name: "MCP", exact: true }).click();
	await dialog.getByRole("button", { name: "Add server" }).click();
	await dialog.getByLabel("Name", { exact: true }).fill("e2e-local");
	await dialog.getByLabel("Type").selectOption("stdio");
	await dialog
		.getByRole("textbox", { name: "Command" })
		.fill("wingman-missing-command");
	await dialog.getByLabel("Arguments, one per line").fill("--root\nmy files");
	await dialog
		.getByRole("button", { name: "Add environment variable" })
		.click();
	await dialog.getByLabel("Environment variable name").fill("TOKEN");
	await dialog.getByLabel("Environment variable value").fill("hidden-value");
	await dialog.getByRole("button", { name: "Add server" }).click();

	const row = dialog.getByRole("listitem", { name: "e2e-local" });
	await expect(row).toContainText("Failed");
	await expect(row).toContainText("wingman-missing-command --root my files");
	const listed = await page.evaluate(async () => document.body.innerHTML);
	expect(listed).not.toContain("hidden-value");

	await row.getByRole("button", { name: "Edit e2e-local" }).click();
	await expect(dialog.getByLabel("Environment variable value")).toHaveAttribute(
		"placeholder",
		/Saved/,
	);
	await page.keyboard.press("Escape");
	await expect(
		row.getByRole("button", { name: "Edit e2e-local" }),
	).toBeFocused();
	await row.getByRole("button", { name: "Edit e2e-local" }).click();
	await dialog
		.getByRole("textbox", { name: "Command" })
		.fill("wingman-other-command");
	await dialog.getByRole("button", { name: "Save" }).click();
	await expect(row).toContainText("wingman-other-command");

	await row.getByRole("switch").click();
	await expect(row).toContainText("Off");
	await expect(row.getByRole("switch")).not.toBeChecked();
	await row.getByRole("switch").click();
	await expect(row).toContainText("Failed");

	await row.getByRole("button", { name: "Remove e2e-local" }).click();
	await row.getByRole("button", { name: "Remove server" }).click();
	await expect(row).toHaveCount(0);
});

test("chat settings: separate Desktop requests from dated chat usage, including cached tokens", async ({
	page,
}) => {
	const date = new Date();
	const today = dayKey(date);
	const desktop = {
		date: today,
		model: "Desktop model",
		requests: 3,
		errors: 1,
		input_tokens: 270,
		output_tokens: 42,
		cached_tokens: 150,
	};
	await page.route("**/api/usage", (route) =>
		route.fulfill({
			json: [
				desktop,
				{ ...desktop, date: dayKey(addDays(date, -30)), requests: 7 },
			],
		}),
	);
	const { fixture, channel } = await scrollingChat(page, 0);
	fixture.send(channel, {
		type: "chat/usage",
		turnId: "current",
		usage: {
			model: "Chat model",
			inputTokens: 128,
			outputTokens: 12,
			cacheReadTokens: 32,
		},
	});
	await page.keyboard.press("ControlOrMeta+,");
	const dialog = page.getByRole("dialog", { name: "Settings" });
	await dialog.getByRole("button", { name: "Usage", exact: true }).click();
	const source = dialog.getByLabel("Usage source");
	await expect(source).toHaveValue("desktop");
	await expect(source.locator("option")).toHaveText(["Total", "Chat"]);
	await expect(dialog).toContainText("624 tokens, 10 requests");
	const recent = dialog.locator("dl").first();
	await expect(recent.locator("dd")).toHaveText(["3", "1", "270", "42"]);
	await expect(dialog).toContainText("150 cached input tokens");
	await expect(dialog).toContainText("Desktop model");
	await expect(
		dialog.locator('[aria-label^="Daily tokens per model"]'),
	).toBeVisible();
	await expect(dialog.locator("dl").last().locator("dd")).toHaveText([
		"128",
		"32",
		"12",
	]);
	await source.selectOption({ label: "Chat" });
	await expect(dialog).toContainText("140 tokens, 1 turn");
	await expect(recent.locator("dd")).toHaveText(["1", "0", "128", "12"]);
	await expect(dialog).toContainText("32 cached input tokens");
	await expect(dialog).toContainText("Chat model");
	await expect(dialog).not.toContainText("Desktop model");
});

test.describe("phone", () => {
	test.use({
		viewport: { width: 320, height: 650 },
		hasTouch: true,
		isMobile: true,
	});
	test("the activity label stays visible beside a duration and failures at large text sizes", async ({
		page,
	}) => {
		await page.addInitScript(() =>
			localStorage.setItem(
				"wingman.chat",
				JSON.stringify({ chatFontSize: 20 }),
			),
		);
		const { history, fixture, channel } = await scrollingChat(page, 1);
		const part = (part: object) =>
			fixture.send(channel, {
				type: "chat/responsePart",
				turnId: "current",
				part,
			});
		part({
			kind: "reasoning",
			id: "plan",
			content: "Checking the tests.",
			duration: 754000,
		});
		for (const id of ["build", "retry"])
			part({
				kind: "toolCall",
				toolCall: {
					...fixture.tool(commandEntry(id, 1)),
					success: id === "retry",
				},
			});
		const summary = history.locator("[data-tool-group] > button");
		await expect(summary).toHaveAccessibleName(
			/Ran 2 commands.*thought for 12m 34s.*1 failed/,
		);
		await expect(summary.getByTitle("Ran 2 commands")).toBeVisible();
	});

	test("chat scroll: workspace navigation preserves a reader and catches up when following", async ({
		page,
	}) => {
		const { history, input, jump, fixture, channel, append } =
			await scrollingChat(page, 160);
		await expect(input).toHaveCSS("font-size", "16px");
		await expectChatEnd(history);
		const updateInWorkspace = async (marker: string) => {
			await page.getByRole("button", { name: "Open workspace" }).tap();
			await expect(input).toBeHidden();
			fixture.send(channel, {
				type: "chat/delta",
				turnId: "current",
				partId: "live",
				content: "\n\n" + "More text.\n\n".repeat(20) + marker,
			});
			await page.getByRole("button", { name: "Back to session" }).tap();
			await expect(history).toContainText(marker);
		};
		await updateInWorkspace("Sent while hidden");
		await expectChatEnd(history);
		await history.evaluate((el) => {
			el.scrollTop = 0;
		});
		await expect(
			history.getByText("Question 0", { exact: true }),
		).toBeInViewport();
		await expect(jump).toBeVisible();
		await updateInWorkspace("Sent while paused");
		await expect(
			history.getByText("Question 0", { exact: true }),
		).toBeInViewport();
		await jump.tap();
		await append("Resumed on a phone");
		await expectChatEnd(history);
	});

	test("chat settings: narrow navigation, missing Desktop data and file viewer preferences", async ({
		page,
	}) => {
		await scrollingChat(page, 1, false);
		const open = async () => {
			await page.getByRole("button", { name: "Show sessions" }).tap();
			await page.getByRole("button", { name: "Settings", exact: true }).tap();
		};
		await open();
		const dialog = page.getByRole("dialog", { name: "Settings" });
		const panel = dialog.getByRole("region");
		const fits = async () =>
			expect(
				await panel.evaluate((el) => el.scrollWidth - el.clientWidth),
			).toBe(0);
		await fits();
		const response = page.waitForResponse(
			(r) => new URL(r.url()).pathname === "/api/usage",
		);
		await dialog.getByRole("button", { name: "Usage", exact: true }).tap();
		expect(await (await response).json()).toEqual([]);
		await expect(dialog.getByLabel("Usage source")).toHaveValue("chat");
		await expect(dialog).toContainText("1 turn since");
		await fits();
		await dialog.getByLabel("Usage source").selectOption({ label: "Total" });
		await expect(dialog).toContainText(
			"No requests recorded by the gateway yet.",
		);
		await fits();
		await dialog.getByRole("button", { name: "Code", exact: true }).tap();
		await fits();
		await dialog.getByLabel("Tab size").selectOption("8");
		await dialog.getByRole("switch", { name: "Word wrap" }).tap();
		await page.reload();
		await open();
		await dialog.getByRole("button", { name: "Code", exact: true }).tap();
		await expect(dialog.getByLabel("Tab size")).toHaveValue("8");
		await expect(
			dialog.getByRole("switch", { name: "Word wrap" }),
		).not.toBeChecked();
	});
});

test("a turn refused for a login offers the agent's sign-ins", async ({
	page,
}) => {
	const { fixture, channel } = await scrollingChat(page, 1);
	fixture.send(channel, {
		type: "chat/error",
		turnId: "current",
		duration: 1,
		part: {
			kind: "error",
			error: {
				errorType: "auth_required",
				message: "Codex needs you to log in",
				_meta: { "wingman.login": [{ id: "chatgpt", name: "ChatGPT" }] },
			},
		},
	});
	const requests: unknown[] = [];
	let finish = () => {};
	await page.route("**/api/workspace/agents/login", async (route) => {
		requests.push(route.request().postDataJSON());
		await new Promise<void>((resolve) => (finish = resolve));
		await route.fulfill({ json: {} }).catch(() => {});
	});
	const signIn = page.getByRole("button", { name: "Sign in with ChatGPT" });
	await expect(page.getByText("Codex needs you to log in")).toHaveCount(0);
	await expect(signIn).toBeVisible();
	if (process.env.E2E_SHOT)
		await page.screenshot({ path: process.env.E2E_SHOT + ".failed.png" });
	await signIn.click();
	await expect(
		page.getByText("Finish signing in in your browser"),
	).toBeVisible();
	await page.getByRole("button", { name: "Cancel", exact: true }).click();
	await expect(signIn).toBeVisible();
	finish();

	await signIn.click();
	await expect.poll(() => requests.length).toBe(2);
	finish();
	await expect(page.getByText(/Send your message again\.$/)).toBeVisible();
	expect(requests[1]).toEqual({ agent: "wingman", method: "chatgpt" });
	if (process.env.E2E_SHOT)
		await page.screenshot({ path: process.env.E2E_SHOT });
});

test("a signed-out agent offers its sign-ins before a message", async ({
	page,
}) => {
	let signedOut = false;
	await page.route("**/api/workspace/agents/login*", async (route) => {
		if (route.request().method() === "POST") signedOut = false;
		await route.fulfill({
			json: signedOut ? [{ id: "chatgpt", name: "ChatGPT" }] : [],
		});
	});
	const { input } = await scrollingChat(page, 1, false);
	const notice = page.getByText("You are signed out of");
	await expect(notice).toHaveCount(0);

	signedOut = true;
	await page.reload();
	await expect(notice).toBeVisible();
	await expect(input).toBeEnabled();
	if (process.env.E2E_SHOT)
		await page.screenshot({ path: process.env.E2E_SHOT + ".notice.png" });
	await page.getByRole("button", { name: "Dismiss sign-in" }).click();
	await expect(notice).toHaveCount(0);
	await page.reload();
	await page.getByRole("button", { name: "Sign in with ChatGPT" }).click();
	await expect(notice).toHaveCount(0);
});
