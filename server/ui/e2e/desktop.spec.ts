import type { ChatState } from "@microsoft/agent-host-protocol";
import { expect, test } from "@playwright/test";

const agent = process.env.E2E_DESKTOP_AGENT!;
test(`${agent} handles a correction during a desktop turn with queued work`, async ({
	page,
	request,
}) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "macos" } });
	});
	await page.goto("/");
	await page.getByRole("button", { name: "Harness: Wingman" }).click();
	await page.getByRole("menuitemradio", { name: agent, exact: true }).click();
	const input = page
		.getByPlaceholder(`Message ${agent}…`)
		.filter({ visible: true });
	// The composer is visible while the new agent is still opening its chat.
	const harness = page.getByRole("button", { name: `Harness: ${agent}` });
	await expect(harness).toBeVisible();
	await expect(harness).not.toHaveAttribute("aria-busy", "true", {
		timeout: 15_000,
	});
	const history = page.getByRole("region", { name: "Chat history" });
	const send = async (text: string, key = "Enter") => {
		await input.fill(text);
		await expect(
			page.getByRole("button", {
				name: /^(Send \(Enter\)|Steer current turn)/,
			}),
		).toBeEnabled();
		await input.press(key);
		await expect(input).toHaveValue("");
	};

	const first = "Start the summary.";
	const followUp = "Translate it next.";
	const correction = "Use bullet points.";
	await send(first);
	await expect(history).toContainText("Writing the summary.");
	await send(followUp, "Alt+Enter");
	await expect(page.getByTitle("Edit queued message")).toBeVisible();
	await send(correction);
	const steers = agent.startsWith("Codex");
	if (!steers) {
		await expect(page.getByTitle("Edit queued message")).toHaveCount(2);
		await expect(history.locator(".chat-user-message")).toHaveText([first]);
		const release = await request.post(process.env.E2E_RELEASE_URL!);
		expect(release.ok()).toBeTruthy();
	}
	await expect(history).toContainText("Used bullet points.");
	await expect(history).toContainText("Translation complete.");
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	const messages = steers
		? [first, correction, followUp]
		: [first, followUp, correction];
	const bubbles = history.locator(".chat-user-message");
	await expect(bubbles).toHaveText(messages);
	// The initial turn can already be running when the browser subscribes.
	// Count the host's completed turns in the fresh subscription instead.
	let completed: string[] = [];
	page.on("websocket", (socket) => {
		socket.on("framereceived", ({ payload }) => {
			if (typeof payload !== "string" || !payload.includes('"turns"')) return;
			const state: ChatState | undefined =
				JSON.parse(payload).result?.snapshot?.state;
			if (state?.turns?.length) {
				completed = state.turns.map((turn) => turn.message.text);
			}
		});
	});
	await page.reload();
	await expect(history).toContainText("Used bullet points.");
	await expect(bubbles).toHaveText(messages);
	expect(completed).toEqual(steers ? [first, followUp] : messages);

	const chat = new URL(page.url());
	const origin = process.env.E2E_RESTART_URL!;
	await page.goto("about:blank");
	const opened = await request.post(`${origin}/app/workspaces/open`, {
		data: { path: chat.searchParams.get("project") },
	});
	expect(opened.ok()).toBeTruthy();
	await page.goto(origin + chat.pathname + chat.search);
	await expect(history).toContainText("Used bullet points.");
	await expect(history).toContainText("Translation complete.");
	await expect(bubbles).toHaveText(messages);
});
