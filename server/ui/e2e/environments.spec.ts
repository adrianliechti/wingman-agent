import { expect, test, type Page } from "@playwright/test";

const shot = async (page: Page, name: string) => {
	const dir = process.env.E2E_SHOTS;
	if (dir) await page.screenshot({ path: `${dir}/${name}.png` });
};

test.beforeEach(async ({ page }) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "macos" } });
	});
	// The native app makes the folders of sessions on this computer.
	const folders = [
		process.env.E2E_SESSION_FOLDER,
		process.env.E2E_SESSION_FOLDER_AGAIN,
	];
	await page.route("**/app/workspaces/new", (route) =>
		route.fulfill({ json: { path: folders.shift() } }),
	);
	await page.route("**/app/workspaces", (route) => route.fulfill({ json: [] }));
});

test("joins another computer and works there", async ({ page }) => {
	await page.goto("/");
	const harness = page.getByRole("button", { name: /^Harness: / });
	await expect(harness).toHaveAccessibleName("Harness: Wingman");

	// Join in Settings.
	await page.keyboard.press("ControlOrMeta+,");
	const settings = page.getByRole("dialog", { name: "Settings" });
	await settings.getByRole("button", { name: "Environments" }).click();
	await settings.getByLabel("Relay").fill(process.env.E2E_RELAY!);
	const password = settings.getByRole("textbox", { name: "Password" });
	await settings.getByRole("button", { name: "Generate" }).click();
	await expect(password).toHaveValue(/^[a-z2-7]{4}(-[a-z2-7]{4}){5}$/);
	await shot(page, "join");
	await password.fill("wrong");
	await settings.getByLabel("Name of this computer").fill("office");
	await settings.getByRole("button", { name: "Join" }).click();
	await expect(settings.getByRole("alert")).toBeVisible();
	await password.fill(process.env.E2E_PASSWORD!);
	await settings.getByRole("button", { name: "Join" }).click();
	const list = settings.getByRole("list", { name: "Your environments" });
	await expect(list.getByRole("listitem")).toHaveCount(2);
	await expect(list).toContainText("office · this computer");
	await expect(list).toContainText("home");
	await expect(list.getByText("Online", { exact: true })).toHaveCount(2);
	await shot(page, "settings");
	await settings.getByRole("button", { name: "Close settings" }).click();

	// Choose an agent that runs at home.
	await harness.click();
	await page
		.getByRole("menuitemradio", { name: "Wingman on home", exact: true })
		.hover();
	await shot(page, "picker");
	await page
		.getByRole("menuitemradio", { name: "Wingman on home", exact: true })
		.click();
	await expect(harness).toHaveAccessibleName("Harness: Wingman on home");

	// Its folders are at home as well.
	await page
		.getByRole("button", { name: "Folder: Open a folder on home" })
		.or(page.getByRole("button", { name: "Open a folder on home" }))
		.click();
	await page.getByRole("menuitem", { name: "Open folder…" }).click();
	const chooser = page.getByRole("dialog", { name: "Open a folder on home" });
	const path = chooser.getByLabel("Folder path");
	await expect(path).not.toHaveValue("");
	await path.fill(process.env.E2E_REMOTE_FOLDER!);
	await chooser.getByRole("button", { name: "Go", exact: true }).click();
	await chooser.getByRole("button", { name: "garden" }).click();
	await expect(path).toHaveValue(/garden$/);
	await expect(chooser.getByText("No folders in here")).toBeVisible();
	await shot(page, "folder");
	await chooser.getByRole("button", { name: "Open", exact: true }).click();
	await expect(
		page.getByRole("button", { name: "Folder: garden on home" }),
	).toBeVisible();

	await page
		.getByRole("textbox", { name: /Message/ })
		.fill("work on the other computer");
	await page.keyboard.press("Enter");
	await expect(page.locator("main")).toContainText("Working at home");
	await expect(page).toHaveURL(/project=device%3A/);
	await shot(page, "chat");

	// The window comes back to the same session.
	await page.reload();
	await expect(page.locator("main")).toContainText("Working at home");
	await expect(harness).toHaveAccessibleName("Harness: Wingman on home");

	// The session list is the one at home.
	await page.getByRole("button", { name: "Show sessions" }).click();
	await expect(page.getByText("Sessions on home")).toBeVisible();
	await expect(page.locator("[data-sessions-panel]")).toContainText("garden");
	await shot(page, "sessions");

	await harness.click();
	await page
		.getByRole("menuitemradio", { name: "Wingman on this computer" })
		.click();
	await expect(harness).toHaveAccessibleName("Harness: Wingman");
	await expect(page.getByText("Sessions on home")).toHaveCount(0);
	await expect(page.locator("main")).not.toContainText("Working at home");

	// Leaving forgets the others.
	await page.keyboard.press("ControlOrMeta+,");
	await settings.getByRole("button", { name: "Environments" }).click();
	await settings
		.getByRole("button", { name: "Leave with this computer" })
		.click();
	await settings.getByRole("button", { name: "Leave", exact: true }).click();
	await expect(settings.getByLabel("Relay")).toBeVisible();
});
