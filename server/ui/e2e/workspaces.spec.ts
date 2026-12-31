import { readFile } from "node:fs/promises";
import { test, expect } from "@playwright/test";

test.beforeEach(async ({ page }) => {
	page.setDefaultTimeout(7000);
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "macos" } });
	});
	await page.goto("/");
	await expect(page.getByPlaceholder("Message Wingman…")).toBeVisible();
});

test("live terminal settings, Find and toggle keep the same shell", async ({
	page,
}) => {
	const button = (name: string) =>
		page.getByRole("button", { name, exact: true });
	await page.keyboard.press("Meta+j");
	const pane = page.locator("[data-terminal]:visible");
	await expect(pane.locator("textarea")).toBeFocused();
	await page.keyboard.type("echo forecast");
	await page.keyboard.press("Enter");
	await expect(pane.locator("pre")).toContainText("forecast");
	await page.setViewportSize({ width: 480, height: 520 });
	await button("Back to chat").click();
	await expect(page.getByPlaceholder("Message Wingman…")).toBeInViewport();
	await button("Open workspace").click();
	await expect(pane.locator("textarea")).toBeFocused();
	await expect(pane.locator("pre")).toContainText("forecast");
	await page.setViewportSize({ width: 1280, height: 800 });
	await button("Terminal settings").click();
	await page.getByRole("menuitem", { name: "Cursor style" }).click();
	await page.getByRole("menuitemradio", { name: "Underline" }).click();
	await page.getByRole("menuitemcheckbox", { name: "Blink cursor" }).click();
	await page.getByRole("menuitem", { name: "Scrollback" }).click();
	await page.getByRole("menuitemradio", { name: "5,000 lines" }).click();
	await page.getByRole("menuitem", { name: "Find in terminal" }).click();
	const find = page.getByRole("textbox", { name: "Find in terminal" });
	await expect(find).toBeFocused();
	await page.keyboard.type("forecast");
	await expect(page.getByRole("search").getByRole("status")).toHaveText(
		/of [1-9]/,
	);
	await find.press("Escape");
	await page.keyboard.press("Meta+j");
	await expect(pane).toBeHidden();
	await page.keyboard.press("Meta+j");
	await expect(pane.locator("pre")).toContainText("forecast");
	await expect(page.locator('[data-center-tab^="terminal:"]')).toHaveCount(1);
	await button("Terminal settings").click();
	await page.getByRole("menuitem", { name: "Cursor style" }).click();
	await expect(
		page.getByRole("menuitemradio", { name: "Underline" }),
	).toBeChecked();
	await page.keyboard.press("Escape");
	await page.keyboard.press("Escape");
	await pane.click();
	await page.keyboard.type("exit");
	await page.keyboard.press("Enter");
	await expect(pane).toHaveCount(0);
});

test("Scout scales input and saves the current viewport, including after switching tabs", async ({
	page,
}) => {
	const button = (name: string) =>
		page.getByRole("button", { name, exact: true });
	await page.keyboard.press("Meta+Shift+b");
	const address = page.getByRole("textbox", { name: "Browser address" });
	await address.fill(process.env.E2E_LOCAL_SITE!);
	await address.press("Enter");
	const frame = page.locator("[data-browser-viewport] img");
	await expect(frame).toHaveAttribute("alt", "Forecast");
	await expect(page.getByRole("tab", { name: /^Forecast/ })).toBeVisible();
	await button("Browser settings").click();
	const mute = page.getByRole("menuitemcheckbox", { name: "Mute tab" });
	await mute.click();
	await expect(mute).toBeChecked();
	await page.getByRole("menuitem", { name: "Viewport" }).click();
	await page.getByRole("menuitemradio", { name: /Mobile/ }).click();
	const pixels = () =>
		frame.evaluate((img) => [
			(img as HTMLImageElement).naturalWidth,
			(img as HTMLImageElement).naturalHeight,
		]);
	await expect.poll(pixels).toEqual([375, 812]);
	await page.setViewportSize({ width: 480, height: 520 });
	await button("Back to chat").waitFor();
	await frame.hover();
	await page.mouse.wheel(0, -600);
	await button("Back to chat").click();
	await button("Open workspace").click();
	await expect(frame).toBeInViewport();
	await expect.poll(pixels).toEqual([375, 812]);
	await page.setViewportSize({ width: 1280, height: 800 });
	await frame.click({ position: { x: 24, y: 18 } });
	await expect(frame).toHaveAttribute("alt", "Details");
	await page.keyboard.press("Meta+Shift+d");
	await expect(
		page.getByRole("tab", { name: /^Changes/, selected: true }),
	).toBeVisible();
	await page.getByRole("tab", { name: /^Details/ }).click();
	await expect.poll(pixels).toEqual([375, 812]);
	await button("Browser settings").click();
	await expect(mute).toBeChecked();
	const pending = page.waitForEvent("download");
	await page.getByRole("menuitem", { name: "Save screenshot" }).click();
	const shot = await pending;
	expect(shot.suggestedFilename()).toBe("browser-screenshot.jpg");
	const bytes = await readFile((await shot.path())!);
	expect(bytes.subarray(0, 2)).toEqual(Buffer.from([0xff, 0xd8]));
	await button("Browser settings").click();
	await page.getByRole("menuitem", { name: "Viewport" }).click();
	await page.getByRole("menuitemradio", { name: /Responsive/ }).click();
	await expect.poll(pixels).not.toEqual([375, 812]);
});
