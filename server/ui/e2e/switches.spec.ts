import { expect, test } from "@playwright/test";

test("features that are turned off are not offered", async ({ page }) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "macos" } });
	});
	await page.route("**/app/workspaces/new", (route) =>
		route.fulfill({ json: { path: process.env.E2E_SESSION_FOLDER } }),
	);
	await page.route("**/app/workspaces", (route) => route.fulfill({ json: [] }));
	await page.goto("/");
	const harness = page.getByRole("button", { name: /^Harness: / });
	await expect(harness).toHaveAccessibleName("Harness: Wingman");

	await page.keyboard.press("ControlOrMeta+,");
	const settings = page.getByRole("dialog", { name: "Settings" });
	await expect(settings.getByRole("button", { name: "MCP" })).toBeVisible();
	await expect(settings.getByRole("button", { name: "Devices" })).toHaveCount(
		0,
	);
	await page.keyboard.press("Escape");
	await expect(settings).toHaveCount(0);

	await page.keyboard.press("ControlOrMeta+k");
	await page.keyboard.type("New ");
	await expect(page.getByText("New Terminal", { exact: true })).toBeVisible();
	await expect(page.getByText("New Browser", { exact: true })).toHaveCount(0);
	await page.keyboard.press("Escape");

	// Its shortcut opens nothing either.
	await page.keyboard.press("Control+Alt+b");
	await expect(page.getByRole("tab", { name: "Browser" })).toHaveCount(0);
});
