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

test("joins another device and works there", async ({ page }) => {
	await page.goto("/");
	const harness = page.getByRole("button", { name: /^Harness: / });
	await expect(harness).toHaveAccessibleName("Harness: Wingman · Agent");

	// Join in Settings.
	await page.keyboard.press("ControlOrMeta+,");
	const settings = page.getByRole("dialog", { name: "Settings" });
	await settings.getByRole("button", { name: "Devices" }).click();
	await settings.getByLabel("Relay").fill(process.env.E2E_RELAY!);
	const password = settings.getByRole("textbox", { name: "Password" });
	await settings.getByRole("button", { name: "Generate" }).click();
	await expect(password).toHaveValue(/^[a-z2-7]{4}(-[a-z2-7]{4}){5}$/);
	await shot(page, "join");
	await password.fill("wrong");
	await settings.getByLabel("Name of this device").fill("office");
	await settings.getByRole("button", { name: "Join" }).click();
	await expect(settings.getByRole("alert")).toBeVisible();
	await password.fill(process.env.E2E_PASSWORD!);
	await settings.getByRole("button", { name: "Join" }).click();
	const list = settings.getByRole("list", { name: "Your devices" });
	await expect(list.getByRole("listitem")).toHaveCount(2);
	await expect(list).toContainText("office · this device");
	await expect(list).toContainText("home");
	await expect(list.getByText("Online", { exact: true })).toHaveCount(2);
	await shot(page, "settings");
	await settings.getByRole("button", { name: "Close settings" }).click();

	// Other devices open their agents beside the menu; those that are offline are left out.
	await page.route("**/api/devices", async (route) => {
		const response = await route.fetch();
		const body = await response.json();
		const agents = ["wingman", "claude", "codex", "pi"].map((id) => ({
			id,
			name: id[0].toUpperCase() + id.slice(1),
		}));
		for (const name of ["attic", "garage", "studio"])
			body.devices.push({
				id: name,
				name,
				kind: "computer",
				online: name !== "garage",
				agents: name === "garage" ? [] : agents,
			});
		await route.fulfill({ response, json: body });
	});
	await harness.click();
	const menu = page.getByRole("menu", { name: "Harness", exact: true });
	const others = menu.getByRole("group", { name: "Other devices" });
	await expect(others.getByRole("menuitem")).toHaveText([
		"home",
		"attic",
		"studio",
	]);
	await others.getByRole("menuitem", { name: "attic" }).hover();
	const attic = page.getByRole("menu", { name: "Harness on attic" });
	await expect(attic.getByRole("menuitemradio")).toHaveCount(4);
	await expect(menu.getByText("Unattended", { exact: true })).toBeInViewport();
	await shot(page, "picker");
	await menu.getByRole("menuitemradio").first().hover();
	await expect(attic).toHaveCount(0);

	// The keyboard goes there and back.
	const home = others.getByRole("menuitem", { name: "home" });
	const atHome = page.getByRole("menuitemradio", {
		name: "Wingman on home",
		exact: true,
	});
	await home.focus();
	await page.keyboard.press("ArrowRight");
	await expect(atHome).toBeFocused();
	await page.keyboard.press("ArrowLeft");
	await expect(home).toBeFocused();
	await expect(atHome).toHaveCount(0);

	// Choose an agent that runs at home.
	await home.click();
	await atHome.click();
	await expect(menu).toHaveCount(0);
	await page.unroute("**/api/devices");
	await expect(harness).toHaveAccessibleName(
		"Harness: Wingman · Agent on home",
	);

	// The isolated preview server listens on the other device's loopback.
	await page
		.getByRole("button", { name: "Open workspace", exact: true })
		.click();
	const views = page.getByRole("group", { name: "Open a workspace view" });
	await expect(views.getByRole("button", { name: "Files" })).toBeVisible();
	await expect(views.getByRole("button", { name: "Design" })).toHaveCount(0);
	await page
		.getByRole("button", { name: "Hide workspace", exact: true })
		.click();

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
	await expect(harness).toHaveAccessibleName(
		"Harness: Wingman · Agent on home",
	);

	// The session list is the one at home.
	await expect(
		page.getByRole("button", { name: "Hide sessions" }),
	).toBeVisible();
	await expect(page.getByText("Sessions on home")).toBeVisible();
	await expect(page.locator("[data-sessions-panel]")).toContainText("garden");
	await shot(page, "sessions");

	await harness.click();
	await menu
		.getByRole("group", { name: "Devices", exact: true })
		.getByRole("menuitem", { name: "This device" })
		.click();
	await shot(page, "picker-remote");
	await page
		.getByRole("menuitemradio", { name: "Wingman on this device" })
		.click();
	await expect(harness).toHaveAccessibleName("Harness: Wingman · Agent");
	await expect(page.getByText("Sessions on home")).toHaveCount(0);
	await expect(page.locator("main")).not.toContainText("Working at home");

	// Leaving forgets the others.
	await page.keyboard.press("ControlOrMeta+,");
	await settings.getByRole("button", { name: "Devices" }).click();
	await settings
		.getByRole("button", { name: "Leave with this device" })
		.click();
	await settings.getByRole("button", { name: "Leave", exact: true }).click();
	await expect(settings.getByLabel("Relay")).toBeVisible();
});
