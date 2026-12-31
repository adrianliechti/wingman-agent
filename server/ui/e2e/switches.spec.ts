import { expect, test } from "@playwright/test";

test("browser off: it and the devices are not offered", async ({ page }) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "macos" } });
	});
	await page.route("**/app/workspaces/new", (route) =>
		route.fulfill({ json: { path: process.env.E2E_SESSION_FOLDER } }),
	);
	await page.route("**/app/workspaces", (route) => route.fulfill({ json: [] }));
	await page.goto("/");
	const harness = page.getByRole("button", { name: /^Harness: / });
	await expect(harness).toHaveAccessibleName("Harness: Wingman · Agent");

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

test("browser view: the tab says that agents only read it", async ({
	page,
}) => {
	await page.goto("/");
	await expect(
		page.getByRole("button", { name: "Harness: Wingman" }),
	).toBeVisible();
	await page.keyboard.press("Control+Alt+b");
	const panel = page.getByRole("tabpanel", { name: "Browser" });
	await expect(panel.getByText("Type a URL to open a site.")).toBeVisible();
	await expect(panel.getByText("View only")).toBeVisible();
	if (process.env.E2E_SHOTS)
		await page.screenshot({ path: `${process.env.E2E_SHOTS}/view.png` });
});
