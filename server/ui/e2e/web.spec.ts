import { execFileSync } from "node:child_process";
import {
	mkdir,
	mkdtemp,
	readdir,
	readFile,
	realpath,
	unlink,
	writeFile,
} from "node:fs/promises";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";

import AxeBuilder from "@axe-core/playwright";
import {
	expect,
	test as base,
	type BrowserContext,
	type Locator,
	type Page,
	type Route,
} from "@playwright/test";

import { readArtboard } from "../src/state/designSource.ts";
import { canonicalChatURI, emptySession } from "../src/state/sessionStore.ts";
import type {
	ChatEntry,
	PendingPrompt,
	PendingTurnInput,
} from "../src/types/session.ts";
import { loseFirstInputReceipt } from "./ahpFaults.ts";
import { ahpFixture, mockResource, waitResource } from "./ahpFixture.ts";
import { earlierTurns, expectChatEnd } from "./chatFixture.ts";
import { readSavedFile } from "./fileFixture.ts";
import { mockGit } from "./gitFixture.ts";
import { mockWorkspace } from "./workspaceFixture.ts";

// These tests share one Go host, even in separate browser contexts.
const test = base.extend<{ settingsPage: Page }>({
	settingsPage: async ({ page }, run) => {
		await run(page);
		const reset = await page.request.patch("/api/settings", {
			headers: { "X-Wingman-Instance": process.env.E2E_INSTANCE! },
			data: { sessions: null },
		});
		expect(reset.ok()).toBe(true);
	},
});

test.use({
	extraHTTPHeaders: { "X-Wingman-Instance": process.env.E2E_INSTANCE ?? "" },
	// Chromium's synthetic microphone plays a tone, so voice input records real samples.
	launchOptions: {
		args: [
			"--use-fake-ui-for-media-stream",
			"--use-fake-device-for-media-stream",
		],
	},
});

// Playwright's WebKit does not understand Chromium's fake device flags.
// Feed the same capture and AudioWorklet paths without using a real microphone.
async function prepareMicrophone(page: Page) {
	if (page.context().browser()?.browserType().name() !== "webkit") return;
	await page.addInitScript(() => {
		async function getUserMedia() {
			const context = new AudioContext();
			const tone = context.createOscillator();
			const destination = context.createMediaStreamDestination();
			tone.connect(destination);
			tone.start();
			await context.resume();
			return destination.stream;
		}
		Object.defineProperty(navigator, "mediaDevices", {
			value: { getUserMedia },
		});
	});
}

async function allowClipboard(context: BrowserContext) {
	// WebKit allows writing on click and only exposes clipboard-read.
	await context.grantPermissions(
		context.browser()?.browserType().name() === "webkit"
			? ["clipboard-read"]
			: ["clipboard-read", "clipboard-write"],
	);
}

async function mockSavedSessions(
	page: Page,
	sessions: { id: string; title: string; updated_at: string }[],
	loaded: string[] = [],
	backend = "wingman",
	entries: ChatEntry[] = [],
	phase: "idle" | "tool_running" = "idle",
) {
	const fixture = await ahpFixture(page);
	const priorLoad = fixture.onLoad;
	fixture.onLoad = (session) => {
		priorLoad(session);
		if (session.backend === backend && !loaded.includes(session.id))
			loaded.push(session.id);
	};
	fixture.backends.add(backend);
	for (const session of sessions) fixture.add(backend, session, entries, phase);
	return fixture;
}

function sessionRow(page: Page, id: string) {
	return page
		.locator(
			`[data-session-id=${JSON.stringify(canonicalChatURI("wingman", id))}]`,
		)
		.filter({ visible: true });
}

test("draft skill picker uses the workspace catalogue and keeps qualified names", async ({
	page,
}) => {
	const requests: string[] = [];
	await page.route("**/api/workspace/skills", (route) => {
		requests.push(route.request().url());
		return route.fulfill({
			json: [
				{
					name: "shared",
					description: "Project workflow",
					input_hint: "[topic]",
				},
				{
					name: "reports:shared",
					description: "Plugin workflow",
					input_hint: "[topic]",
				},
			],
		});
	});
	const input = await composer(page);
	await input.fill("/sha");
	const picker = page.getByRole("listbox", { name: "Commands and skills" });
	await expect(picker.getByRole("option")).toHaveCount(2);
	await picker.getByRole("option", { name: /\/reports:shared/ }).click();
	await expect(input).toHaveValue("/reports:shared ");
	await expect.poll(() => requests.length).toBeGreaterThan(0);
	for (const url of requests) expect(new URL(url).search).toBe("");
});

test("session command picker preserves completion metadata through reload and send", async ({
	page,
}) => {
	const id = "command-picker";
	const fixture = await mockSavedSessions(page, [
		{ id, title: "Commands", updated_at: "2026-01-01T00:00:00Z" },
	]);
	const attachment = {
		type: "simple",
		label: "/reports:shared",
		displayKind: "skill",
		_meta: {
			command: "reports:shared",
			isSkill: true,
			description: "Plugin workflow",
			argumentHint: "[topic]",
			opaque: { keep: [1, 2] },
		},
	};
	const sent: any[] = [];
	const channels: string[] = [];
	fixture.onCompletions = (params, session) => {
		channels.push(params.channel);
		expect(session.id).toBe(id);
		return [
			{ insertText: "/reports:shared", rangeStart: 0, rangeEnd: 1, attachment },
			{
				insertText: "/native",
				rangeStart: 0,
				rangeEnd: 1,
				attachment: {
					type: "simple",
					label: "/native",
					displayKind: "command",
					_meta: { command: "native", description: "Backend command" },
				},
			},
		];
	};
	fixture.onCommand = async (command) => {
		sent.push(command);
	};
	await page.goto(`/wingman/${id}`);
	let input = page
		.getByPlaceholder("Message Wingman…")
		.filter({ visible: true });
	await input.fill("/rep");
	let picker = page.getByRole("listbox", { name: "Commands and skills" });
	await picker.getByRole("option", { name: /\/reports:shared/ }).click();
	await expect(input).toHaveValue("/reports:shared ");
	await input.press("End");
	await page.keyboard.insertText("topic");
	await page.reload();
	input = page.getByPlaceholder("Message Wingman…").filter({ visible: true });
	await expect(input).toHaveValue("/reports:shared topic");
	await page.getByRole("button", { name: "Send (Enter)", exact: true }).click();
	await expect
		.poll(() => sent.filter((command) => command.type === "send").length)
		.toBe(1);
	expect(sent.find((command) => command.type === "send")).toMatchObject({
		text: "/reports:shared topic",
		attachments: [attachment],
	});
	await expect(input).toHaveValue("");
	await input.fill("/nat");
	picker = page.getByRole("listbox", { name: "Commands and skills" });
	await picker.getByRole("option", { name: /\/native/ }).click();
	await expect
		.poll(() => sent.filter((command) => command.type === "send").length)
		.toBe(2);
	expect(sent.filter((command) => command.type === "send")[1]).toMatchObject({
		text: "/native",
		attachments: [{ label: "/native", _meta: { command: "native" } }],
	});
	expect(channels.every((channel) => channel.startsWith("ahp-chat:"))).toBe(
		true,
	);
});

const pixelPNG =
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/l9sAAAAASUVORK5CYII=";

test("Codex replies show workspace screenshots and open local HTML galleries", async ({
	page,
}) => {
	const folder = "build/console-preview";
	const root = (
		await (await page.request.get("/api/workspace")).json()
	).path.replaceAll("\\", "/");
	const absolute = `${root}/${folder}`;
	await mkdir(workspacePath(folder), { recursive: true });
	const png = await readFile("public/wingman.png");
	await writeFile(workspacePath(`${folder}/ready screen.png`), png);
	await writeFile(
		workspacePath(`${folder}/index.html`),
		`<img src="ready%20screen.png" alt="Ready"><button onclick="this.textContent='Opened'">Next</button>`,
	);
	const rawRequests: string[] = [];
	page.on("request", (request) => {
		if (new URL(request.url()).pathname.includes("/console-preview/"))
			rawRequests.push(request.url());
	});
	const fixture = await ahpFixture(page);
	fixture.add(
		"codex",
		{ id: "gallery", title: "Gallery", updated_at: new Date().toISOString() },
		[
			...earlierTurns(100),
			{ id: "ask", type: "user", content: "Show me the console." },
			{
				id: "answer",
				type: "assistant",
				content: [
					`![Boot screen](${encodeURI(absolute)}/ready%20screen.png)`,
					"[![Console](./pixel.png)](theme-preview.html)",
					`[**View all screenshots**](${encodeURI(absolute)}/index.html)`,
					"[Documentation](https://example.com/guide#ready)",
				].join("\n\n"),
			},
		],
	);
	await page.goto("/codex/gallery");
	const history = page.getByLabel("Chat history");
	const image = history.getByRole("img", { name: "Boot screen" });
	const gallery = history.getByRole("link", { name: "View all screenshots" });
	const width = png.readUInt32BE(16);
	for (let pass = 0; pass < 2; pass++) {
		if (pass) await page.reload();
		await expect(image).toHaveJSProperty("naturalWidth", width);
		const src = new URL(
			await image.evaluate((img: HTMLImageElement) => img.src),
		);
		expect(src.pathname).toBe("/content");
		expect(src.searchParams.get("path")).toBe(`${folder}/ready screen.png`);
		expect(src.searchParams.get("instance")).toBe(process.env.E2E_INSTANCE);
		await expectChatEnd(history);
	}
	await image.click();
	const viewer = page.getByRole("dialog", { name: "Boot screen" });
	await expect(viewer.locator("img")).toHaveJSProperty("naturalWidth", width);
	await page.keyboard.press("Escape");
	await expect(viewer).toBeHidden();
	await expect(
		history.getByRole("link", { name: "Documentation" }),
	).toHaveAttribute("href", "https://example.com/guide#ready");
	await expect(gallery).toHaveAttribute("href", /^\/preview\?path=/);
	const sessionURL = page.url();
	await gallery.click();
	const frame = page.frameLocator(
		`iframe[title="Preview of ${folder}/index.html"]`,
	);
	await expect(frame.getByRole("img")).toHaveJSProperty("naturalWidth", width);
	await frame.getByRole("button", { name: "Next" }).click();
	await expect(frame.getByRole("button", { name: "Opened" })).toBeVisible();
	await expect(page).toHaveURL(sessionURL);
	await history.getByRole("img", { name: "Console" }).click();
	await expect(page.getByTitle("Preview of theme-preview.html")).toBeVisible();
	await expect(viewer).toBeHidden();
	expect(rawRequests).toEqual([]);
});

test("temporary screenshots and file links work in live and restored replies", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("show the temporary screenshot");
	await input.press("Enter");
	const history = page.getByLabel("Chat history");
	const image = history.getByRole("img", { name: "Sidebar" });
	const link = history.getByRole("link", { name: "Open full size" });
	for (let pass = 0; pass < 2; pass++) {
		if (pass) await page.reload();
		await expect(image).toHaveJSProperty("naturalWidth", 1);
		const source = new URL(
			await image.evaluate((el: HTMLImageElement) => el.src),
		);
		expect(source.pathname).toMatch(/^\/api\/v2\/chats\/.*\/image$/);
		expect(source.searchParams.get("instance")).toBe(process.env.E2E_INSTANCE);
		expect(source.searchParams.get("src")).toContain("session screenshot.png");
		for (const target of [image, link]) {
			await target.click();
			const viewer = page.locator("[data-image-viewer]");
			await expect(viewer.locator("img")).toHaveJSProperty("naturalWidth", 1);
			await page.keyboard.press("Escape");
			await expect(viewer).toBeHidden();
		}
	}
});

test("Markdown files resolve their own images, source lines and downloads within the workspace", async ({
	page,
}) => {
	const dir = "build/markdown";
	await mkdir(workspacePath(dir), { recursive: true });
	await writeFile(
		workspacePath(`${dir}/screen.png`),
		await readFile(workspacePath("pixel.png")),
	);
	await writeFile(
		workspacePath(`${dir}/bundle.bin`),
		Buffer.from([0, 1, 2, 3]),
	);
	await writeFile(
		workspacePath(`${dir}/guide.md`),
		[
			"![Screen](screen.png)",
			"![Missing](missing.png)",
			"![Outside](../../../outside.png)",
			"[Invalid](../../../outside.html)",
			"[Bundle](bundle.bin)",
			"[Source](../../readme-preview.md#L3)",
		].join("\n\n"),
	);
	const requests: string[] = [];
	page.on("request", (req) => {
		if (req.url().includes("outside.")) requests.push(req.url());
	});
	const fixture = await ahpFixture(page);
	fixture.add(
		"codex",
		{ id: "guide", title: "Guide", updated_at: new Date().toISOString() },
		[
			{ id: "ask", type: "user", content: "Show me the guide." },
			{
				id: "answer",
				type: "assistant",
				content: `[Read the guide](./${dir}/guide.md)`,
			},
		],
	);
	await page.goto("/codex/guide");
	const link = page.getByRole("link", { name: "Read the guide" });
	await link.click();
	const doc = page.getByRole("article", { name: `Preview of ${dir}/guide.md` });
	await expect(doc.getByRole("img", { name: "Screen" })).toHaveJSProperty(
		"naturalWidth",
		1,
	);
	await expect(doc).toContainText("Missing (unavailable)");
	await expect(doc).toContainText("Outside (unavailable)");
	await expect(doc.getByRole("link", { name: "Invalid" })).toHaveCount(0);
	expect(requests).toEqual([]);
	await doc.getByRole("link", { name: "Source" }).click();
	await expect(
		page.locator('[data-source-view="readme-preview.md"] [data-line="3"]'),
	).toHaveClass(/border-info/);
	await link.click();
	await doc.getByRole("link", { name: "Bundle" }).click();
	const download = page.waitForEvent("download");
	await page.getByRole("link", { name: "Download file" }).click();
	expect((await download).suggestedFilename()).toBe("bundle.bin");
});

test("restores Codex screenshots from typed attachments and legacy inline links", async ({
	page,
}) => {
	// Use a full-size PNG so leaking its data URL would add pages of text.
	const png = await readFile("public/wingman.png");
	const width = png.readUInt32BE(16); // Width in the PNG header
	const image = `data:image/png;base64,${png.toString("base64")}`;
	const link = `[@image](${image})`;
	await mockSavedSessions(
		page,
		[
			{
				id: "screenshots",
				title: "Screenshots",
				updated_at: "2026-10-17T00:00:00Z",
			},
		],
		[],
		"codex",
		[
			...earlierTurns(100),
			{ id: "typed", type: "user", content: "New host", images: [image] },
			{ id: "legacy", type: "user", content: `Check${link} this` },
			{ id: "only", type: "user", content: link },
			{ id: "last", type: "assistant", content: "I see it." },
		],
	);
	await page.goto("/codex/screenshots");
	const history = page.getByLabel("Chat history");
	for (let i = 0; i < 2; i++) {
		if (i) await page.reload();
		for (const [id, text] of [
			["typed", "New host"],
			["legacy", "Check this"],
			["only", ""],
		]) {
			const bubble = history.locator(
				`[data-entry-id="user:${id}"] .chat-user-message`,
			);
			await expect(bubble).toHaveText(text);
			await expect(bubble.locator("img")).toHaveJSProperty(
				"naturalWidth",
				width,
			);
		}
		await expectChatEnd(history);
		expect(
			await history.evaluate((el) => el.scrollWidth - el.clientWidth),
		).toBe(0);
		await history.locator('[data-entry-id="user:only"] img').click();
		const viewer = page.getByRole("dialog", { name: "attachment" });
		await expect(viewer.locator("img")).toHaveAttribute("src", image);
		await page.keyboard.press("Escape");
		await expect(viewer).toBeHidden();
	}
});

test("renders read and fetch image attachments in restored transcripts", async ({
	page,
}) => {
	const image = `data:image/png;base64,${pixelPNG}`;
	const entries: ChatEntry[] = [
		{
			id: "user",
			type: "user",
			content: "Inspect these images",
			images: [image],
		},
		{
			id: "read",
			type: "tool",
			content: "",
			toolName: "Read file",
			toolKind: "read",
			toolResult: "[image attached below]",
		},
		{ id: "read-image", type: "assistant", content: "", images: [image] },
		{
			id: "fetch",
			type: "tool",
			content: "",
			toolName: "Open page",
			toolKind: "fetch",
			toolResult: "[image attached below]",
		},
		{ id: "fetch-image", type: "assistant", content: "", images: [image] },
	];
	await mockSavedSessions(
		page,
		[
			{
				id: "images",
				title: "Image tools",
				updated_at: "2026-10-17T00:00:00Z",
			},
		],
		[],
		"wingman",
		entries,
	);
	await page.goto("/wingman/images");
	// The tool images are visible between collapsed tool groups.
	for (const name of ["Read a file", "Fetched a page"])
		await expect(
			page.getByRole("button", { name, exact: true, expanded: false }),
		).toBeVisible();
	for (const id of ["user", "read-image", "fetch-image"]) {
		const preview = page.locator(
			`[data-entry-id="${id === "user" ? "user:user" : id}"] img`,
		);
		await expect(preview).toBeVisible();
		await expect(preview).toHaveAttribute("src", image);
		await expect
			.poll(() =>
				preview.evaluate((element: HTMLImageElement) => element.naturalWidth),
			)
			.toBe(1);
	}

	// Data URLs cannot open in a new window, so the image opens in the app.
	await page.locator('[data-entry-id="read-image"] img').click();
	const viewer = page.getByRole("dialog", { name: "attachment" });
	await expect(viewer.locator("img")).toHaveAttribute("src", image);
	expect(page.context().pages()).toHaveLength(1);
	await page.keyboard.press("Escape");
	await expect(viewer).toBeHidden();
});
async function expectSession(page: Page, id: string) {
	await expect
		.poll(() =>
			decodeURIComponent(new URL(page.url()).pathname.split("/")[2] ?? ""),
		)
		.toBe(canonicalChatURI("wingman", id));
	await expect(
		page.getByRole("region", { name: "Session", exact: true }),
	).toBeVisible();
}

function controlURL(): string {
	const url = process.env.E2E_CONTROL_URL;
	if (!url) throw new Error("E2E_CONTROL_URL is required");
	return url;
}

function workspacePath(path: string): string {
	const workspace = process.env.E2E_WORKSPACE;
	if (!workspace) throw new Error("E2E_WORKSPACE is required");
	return join(workspace, path);
}

async function composer(page: Page) {
	await page.goto("/");
	const input = page
		.getByPlaceholder("Message Wingman…")
		.filter({ visible: true });
	await expect(input).toBeVisible();
	return input;
}

function workspacePanel(page: Page) {
	return page.getByRole("region", { name: "Workspace", exact: true });
}
async function openWorkspace(page: Page) {
	if (!(await workspacePanel(page).isVisible()))
		await page
			.getByRole("button", { name: "Open workspace", exact: true })
			.click();
	await expect(workspacePanel(page)).toBeVisible();
}
async function openWorkspaceMenuViews(page: Page) {
	await openWorkspace(page);
	await page
		.getByRole("button", { name: "Add workspace view", exact: true })
		.click();
	const menu = page.getByRole("menu", { name: "Workspace views", exact: true });
	await expect(menu).toBeVisible();
	return menu;
}
async function openView(page: Page, name: string) {
	await openWorkspace(page);
	const launcher = page.getByRole("group", { name: "Open a workspace view" });
	if (await launcher.isVisible())
		await launcher.getByRole("button", { name, exact: true }).click();
	else
		await (
			await openWorkspaceMenuViews(page)
		)
			.getByRole("menuitem", { name, exact: true })
			.click();
}
async function openFiles(page: Page) {
	await openView(page, "Files");
	await expect(
		page.getByRole("tree", { name: "Workspace files" }),
	).toBeVisible();
}
async function openNewTerminal(page: Page) {
	await openView(page, "Terminal");
}
async function openNewChat(page: Page) {
	await page.getByRole("button", { name: "New session", exact: true }).click();
}

async function mockACPBackend(
	page: Page,
	backend = "codex",
	entries: ChatEntry[] = [],
) {
	await page.route(new RegExp(`/api/v2/backends/${backend}/`), (route) =>
		route.fulfill({ json: [] }),
	);
	const fixture = await ahpFixture(page);
	fixture.backends.add(backend);
	const control = {
		creations: [] as { id: string }[],
		commands: [] as {
			type: string;
			model?: string;
			mode?: string;
			text?: string;
		}[],
		beforeCreate: async (_params: any) => {},
		beforeCommand: async (_command: any) => {},
	};
	const settings = {
		...emptySession("").settings,
		models: [
			{ id: `${backend}-test`, name: "Test model" },
			{ id: `${backend}-other`, name: "Other model" },
		],
		model: `${backend}-test`,
		modes: [
			{ id: "agent", name: "Agent" },
			{ id: "plan", name: "Plan" },
		],
		mode: "agent",
		efforts: ["default"],
		effort: "default",
	};
	if (entries.length) {
		const saved = fixture.add(
			backend,
			{
				id: "new-session",
				title: "Session",
				updated_at: "2026-01-01T00:00:00Z",
			},
			entries,
		);
		saved.settings = settings;
	}
	fixture.onCreate = async (params) => {
		await control.beforeCreate(params);
		control.creations.push({ id: params.channel });
		const session = fixture.add(
			backend,
			{
				id: "new-session",
				title: "Session",
				updated_at: "2026-01-01T00:00:00Z",
			},
			entries,
		);
		session.settings = settings;
		return session;
	};
	fixture.onCommand = async (command) => {
		await control.beforeCommand(command);
		control.commands.push(command);
	};
	return control;
}

function sessionsPanel(page: Page) {
	return page
		.locator("[data-sessions-panel]")
		.getByRole("navigation", { name: "Sessions", exact: true });
}

/** Opens the window's session list, which a window remembers open. */
async function openSessions(page: Page) {
	const toggle = page.getByRole("button", { name: /^(Show|Hide) sessions$/ });
	await expect(toggle).toBeVisible();
	if ((await toggle.getAttribute("aria-pressed")) !== "true")
		await toggle.click();
	await expect(sessionsPanel(page)).toBeVisible();
}

async function openWorkspaceMenu(page: Page) {
	await page
		.getByRole("tree", { name: "Workspace files" })
		.dispatchEvent("contextmenu", { clientX: 32, clientY: 32 });
	const menu = page.getByRole("menu", { name: "Workspace actions" });
	await expect(menu).toBeVisible();
	return menu;
}

async function expectFloatingInViewport(
	page: Page,
	element: Locator,
	padding = 8,
) {
	const viewport = page.viewportSize();
	expect(viewport).not.toBeNull();
	await expect(async () => {
		const box = await element.boundingBox();
		expect(box).not.toBeNull();
		expect(box!.x).toBeGreaterThanOrEqual(padding - 1);
		expect(box!.y).toBeGreaterThanOrEqual(padding - 1);
		expect(box!.x + box!.width).toBeLessThanOrEqual(
			viewport!.width - padding + 1,
		);
		expect(box!.y + box!.height).toBeLessThanOrEqual(
			viewport!.height - padding + 1,
		);
	}).toPass();
	expect(
		await element.evaluate(
			(node) => !document.getElementById("root")?.contains(node),
		),
	).toBe(true);
}

async function expectFloatingNotScrollable(element: Locator) {
	expect(
		await element.evaluate((node) => {
			const style = getComputedStyle(node);
			return {
				overflowX: style.overflowX,
				overflowY: style.overflowY,
				fitsX: node.scrollWidth <= node.clientWidth,
				fitsY: node.scrollHeight <= node.clientHeight,
			};
		}),
	).toEqual({
		overflowX: "visible",
		overflowY: "visible",
		fitsX: true,
		fitsY: true,
	});
}

test("focuses the composer surface without outlining its textarea", async ({
	page,
}) => {
	await page.emulateMedia({ colorScheme: "dark" });
	const input = await composer(page);
	await input.click();
	await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
	await expect
		.poll(() =>
			input.evaluate(
				(element) =>
					getComputedStyle(element.closest("[data-composer-surface]")!)
						.borderColor,
			),
		)
		.toBe("rgb(73, 73, 73)");
	const styles = await input.evaluate((element) => {
		const textarea = getComputedStyle(element);
		const surface = getComputedStyle(
			element.closest("[data-composer-surface]")!,
		);
		return {
			textareaBorder: textarea.borderWidth,
			textareaFieldSizing: textarea.getPropertyValue("field-sizing"),
			textareaOutline: textarea.outlineStyle,
			textareaShadow: textarea.boxShadow,
			surfaceBorder: surface.borderWidth,
			surfaceBorderColor: surface.borderColor,
			surfaceBackground: surface.backgroundColor,
			surfaceOutline: surface.outlineStyle,
			surfaceShadow: surface.boxShadow,
		};
	});
	expect(styles).toEqual({
		textareaBorder: "0px",
		textareaFieldSizing: "content",
		textareaOutline: "none",
		textareaShadow: "none",
		surfaceBorder: "1px",
		surfaceBorderColor: "rgb(73, 73, 73)",
		surfaceBackground: "rgb(47, 47, 47)",
		surfaceOutline: "none",
		surfaceShadow: "none",
	});
});

test("reveals scrollbars only for direct user scrolling", async ({ page }) => {
	await mockSavedSessions(
		page,
		[
			{
				id: "short",
				title: "Short session",
				updated_at: new Date().toISOString(),
			},
		],
		[],
		"wingman",
		[
			{ id: "q", type: "user", content: "Hello" },
			{ id: "a", type: "assistant", content: "Ready." },
		],
	);
	await page.goto("/wingman/short");
	await expect(page.getByText("Ready.", { exact: true })).toBeVisible();
	const history = page.locator("[data-chat-history]").filter({ visible: true });
	expect(
		await history.evaluate(
			(element) => element.scrollHeight <= element.clientHeight + 1,
		),
	).toBe(true);
	await history.evaluate((element) => {
		const filler = document.createElement("div");
		filler.style.height = "2000px";
		filler.dataset.scrollTestFiller = "true";
		element.append(filler);
		element.scrollTop = 100;
	});
	await expect(history).not.toHaveClass(/scrollbar-active/);
	await history.dispatchEvent("wheel", { deltaY: 20 });
	await expect(history).toHaveClass(/scrollbar-active/);
	await expect(history).not.toHaveClass(/scrollbar-active/, { timeout: 2_000 });
});

test("keeps diagram source and their follow-up answer visible in a finished turn", async ({
	page,
}) => {
	const id = "multipart-answer";
	await mockSavedSessions(
		page,
		[{ id, title: "Diagram examples", updated_at: "2026-01-01T00:00:00Z" }],
		[],
		"wingman",
		[
			{ id: "question", type: "user", content: "Show two diagram examples" },
			{ id: "thinking", type: "reasoning", content: "Choosing examples" },
			{
				id: "flowchart-answer",
				type: "assistant",
				content: "```mermaid\nflowchart LR\n  Source --> Preview\n```",
			},
			{
				id: "sequence-answer",
				type: "assistant",
				content:
					"```mermaid\nsequenceDiagram\n  User->>App: Open preview\n  App-->>User: Diagram\n```",
			},
			{
				id: "summary-answer",
				type: "assistant",
				content: "The flowchart and sequence diagram are shown above.",
			},
		],
	);
	await composer(page);
	await openSessions(page);
	await sessionRow(page, id).click();
	for (const entryId of ["flowchart-answer", "sequence-answer"]) {
		const diagram = page.locator(
			`[data-entry-id="${entryId}"] [data-language="mermaid"] code`,
		);
		await expect(diagram).toBeVisible();
	}
	await expect(page.locator('[data-entry-id="summary-answer"]')).toContainText(
		"The flowchart and sequence diagram are shown above.",
	);
	const thinking = page.locator('[data-entry-id="thinking"]');
	await expect(thinking).toHaveCount(0);
	await page
		.locator("[data-tool-group]")
		.getByRole("button", { name: "Thought", exact: true })
		.click();
	await expect(thinking).toContainText("Choosing examples");
});

for (const count of [1, 120]) {
	test(`preserves the visible reply, progress and an open thought when a turn finishes (${count} earlier turns)`, async ({
		page,
	}) => {
		const id = "scroll-snapshot";

		const entries: ChatEntry[] = [
			...earlierTurns(count),
			{ id: "current-user", type: "user", content: "Current question" },
			{
				id: "working-reply",
				type: "assistant",
				content: "Working through the details.\n\n".repeat(30),
			},
			{
				id: "working-tool",
				type: "tool",
				content: "",
				toolName: "Read file",
				toolKind: "read",
				toolResult: "done",
			},
			{
				id: "working-thought",
				type: "reasoning",
				content: "Inspecting results.\n\n".repeat(20),
			},
			{
				id: "visible-reply",
				type: "assistant",
				content: "Final response anchor.\n\n".repeat(30),
			},
		];
		const fixture = await ahpFixture(page);
		fixture.add(
			"wingman",
			{ id, title: "Scroll snapshot", updated_at: "2026-01-01T00:00:00Z" },
			entries,
			"streaming",
		);
		await page.goto(`/wingman/${id}`);
		const history = page
			.locator("[data-chat-history]")
			.filter({ visible: true });
		const reply = page.locator('[data-entry-id="visible-reply"]');
		const working = page.locator('[data-entry-id="working-reply"]');
		await expect(working).toBeAttached();
		await expectChatEnd(history);
		await expect(history).not.toContainText("Inspecting results.");
		await history.getByRole("button", { name: /^Read a file/ }).click();
		await expect(history).toContainText("Inspecting results.");
		await history.evaluate((container) => {
			const reply = container.querySelector('[data-entry-id="visible-reply"]')!;
			container.scrollTop +=
				reply.getBoundingClientRect().top -
				container.getBoundingClientRect().top -
				96;
		});
		const before = await reply.evaluate(
			(element) => element.getBoundingClientRect().top,
		);
		fixture.send(canonicalChatURI("wingman", id), {
			type: "chat/turnComplete",
			turnId: "current-user",
			duration: 1,
		});
		await expect(history.locator("[data-chat-working]")).not.toBeAttached();
		await expect(history).toContainText("Inspecting results.");
		await expect(working).toBeAttached();
		await expect
			.poll(async () =>
				Math.abs(
					(await reply.evaluate(
						(element) => element.getBoundingClientRect().top,
					)) - before,
				),
			)
			.toBeLessThan(2);
	});
}

test("keeps the active tab visible as the tab strip fills", async ({
	page,
}) => {
	await composer(page);
	const tabs = page
		.getByRole("tablist", { name: "Workspace tabs" })
		.getByRole("tab");
	const initialCount = await tabs.count();
	for (let index = 0; index < 6; index++) {
		await openNewTerminal(page);
		await expect(tabs).toHaveCount(initialCount + index + 1);
		// The host supplies the shell title when the terminal is ready.
		// Until then the workspace ignores a second launch.
		await expect(tabs.last()).not.toHaveAttribute("title", "Terminal");
	}

	await expect
		.poll(async () => {
			const tabStrip = page.getByRole("tablist", { name: "Workspace tabs" });
			const strip = await tabStrip.boundingBox();
			const active = await tabStrip
				.locator('[role="tab"][aria-selected="true"]')
				.boundingBox();
			if (!strip || !active) return false;
			return (
				active.x >= strip.x - 1 &&
				active.x + active.width <= strip.x + strip.width + 1
			);
		})
		.toBe(true);

	const terminalTabs = page.locator('[data-center-tab^="terminal:"]');
	for (let remaining = await terminalTabs.count(); remaining > 0; remaining--) {
		await terminalTabs.first().click();
		await terminalTabs.first().press("Delete");
		await expect(terminalTabs).toHaveCount(remaining - 1);
	}
});

test("the session is always present and workspace tabs close independently", async ({
	page,
}) => {
	const input = await composer(page);
	const newSession = page.getByRole("button", {
		name: "New session",
		exact: true,
	});
	await expect(newSession).toHaveCount(0);
	await input.fill("Preserve this draft");
	await expect(page.locator("[data-session-title]")).toHaveCount(0);
	await expect(newSession).toBeVisible();
	await expect(page.getByRole("tablist")).toHaveCount(0);
	await openFiles(page);
	await page.getByRole("treeitem", { name: /editable\.txt/ }).click();
	const tabs = page.getByRole("tablist", { name: "Workspace tabs" });
	const file = tabs.getByRole("tab", { name: /^editable\.txt/ });
	await expect(file).toBeVisible();
	await expect(input).toBeVisible();
	const viewer = page.locator("[data-source-view]").first();
	await expect(viewer).toBeVisible();
	expect((await viewer.boundingBox())!.x).toBeGreaterThan(
		(await input.boundingBox())!.x,
	);
	await expect(tabs.getByRole("tab")).toHaveCount(1);
	await openView(page, "Changes");
	await expect(tabs.getByRole("tab")).toHaveCount(2);
	await file.click({ button: "right" });
	await page
		.getByRole("menuitem", { name: "Close Others", exact: true })
		.click();
	await expect(tabs.getByRole("tab")).toHaveCount(1);
	await file.press("Delete");
	await expect(tabs).toHaveCount(0);
	await expect(workspacePanel(page)).toBeHidden();
	await expect(input).toHaveValue("Preserve this draft");
});
test("reuses and promotes preview tabs while browsing files", async ({
	page,
}) => {
	await composer(page);
	const tabs = page
		.getByRole("tablist", { name: "Workspace tabs" })
		.locator('[role="tab"][data-center-tab^="file:"]');
	const initialTabs = await tabs.count();
	await openFiles(page);
	const editableFile = page.getByRole("treeitem", { name: /editable\.txt/ });
	const completionFile = page.getByRole("treeitem", { name: /completion\.go/ });
	const themeFile = page.getByRole("treeitem", { name: /theme-preview\.html/ });
	const editableTab = page.locator('[data-center-tab="file:editable.txt"]');
	const completionTab = page.locator('[data-center-tab="file:completion.go"]');
	const themeTab = page.locator('[data-center-tab="file:theme-preview.html"]');

	await editableFile.click();
	await expect(editableTab).toHaveAttribute("data-tab-preview", "true");
	await expect(tabs).toHaveCount(initialTabs + 1);

	await completionFile.click();
	await expect(editableTab).toHaveCount(0);
	await expect(completionTab).toHaveAttribute("data-tab-preview", "true");
	await expect(tabs).toHaveCount(initialTabs + 1);

	const viewer = page.locator("[data-source-view]");
	await expect(viewer).toBeVisible();
	await completionTab.dblclick();
	await expect(completionTab).not.toHaveAttribute("data-tab-preview", "true");

	await themeFile.click();
	await expect(themeTab).toHaveAttribute("data-tab-preview", "true");
	await expect(tabs).toHaveCount(initialTabs + 2);
	await editableFile.click();
	await expect(themeTab).toHaveCount(0);
	await expect(editableTab).toHaveAttribute("data-tab-preview", "true");
	await expect(tabs).toHaveCount(initialTabs + 2);

	await editableFile.dblclick();
	await expect(editableTab).not.toHaveAttribute("data-tab-preview", "true");
	await themeFile.click();
	await expect(themeTab).toHaveAttribute("data-tab-preview", "true");
	await themeTab.click({ button: "right" });
	await page
		.getByRole("menu", { name: "Tab actions" })
		.getByRole("menuitem", { name: "Keep Open" })
		.click();
	await expect(themeTab).not.toHaveAttribute("data-tab-preview", "true");
});

test("switches a single session from the list while keeping the workspace", async ({
	page,
}) => {
	const savedSessions = [
		{
			id: "preview-session-one",
			title: "Preview session one",
			updated_at: "2026-08-14T10:00:00Z",
		},
		{
			id: "preview-session-two",
			title: "Preview session two",
			updated_at: "2026-08-14T09:00:00Z",
		},
		{
			id: "preview-session-three",
			title: "Preview session three",
			updated_at: "2026-08-14T08:00:00Z",
		},
	];
	const loadRequests: string[] = [];
	await mockSavedSessions(page, savedSessions, loadRequests);

	const input = await composer(page);
	await openSessions(page);
	const searchButton = page.getByRole("button", { name: "Search sessions" });
	await searchButton.click();
	const dialog = page.getByRole("dialog", { name: "Search" });
	const search = dialog.getByRole("combobox", { name: "Search" });
	await expect(search).toBeFocused();
	await expect(dialog.getByRole("tab", { name: "Sessions" })).toHaveAttribute(
		"aria-selected",
		"true",
	);
	await search.fill("session two");
	await expect(
		dialog.getByRole("option", { name: /Preview session two/ }),
	).toBeVisible();
	await expect(
		dialog.getByRole("option", { name: /Preview session one/ }),
	).toHaveCount(0);
	await search.fill("");
	await expect(dialog.getByRole("option")).toHaveCount(3);
	await search.press("Escape");
	await expect(search).toHaveCount(0);
	await expect(searchButton).toBeFocused();
	await input.fill("An unsent draft");
	await openFiles(page);
	await page.getByRole("treeitem", { name: "editable.txt" }).click();
	for (const saved of savedSessions) {
		await sessionRow(page, saved.id).click();
		await expectSession(page, saved.id);
		await expect(page.locator("[data-session-title]")).toHaveText(saved.title);
		await expect(page.locator("[data-chat-composer]")).toHaveCount(1);
		await expect(
			page.getByRole("tab", { name: /^editable\.txt/ }),
		).toHaveAttribute("aria-selected", "true");
		await expect(input).toHaveValue("");
		await input.fill(saved.title + " draft");
	}
	await expect.poll(() => loadRequests.length).toBe(3);
	await sessionRow(page, savedSessions[0].id).click();
	await expect(input).toHaveValue("Preview session one draft");
	await page.getByRole("button", { name: "An unsent draft" }).click();
	await expect(input).toHaveValue("An unsent draft");
	await expect(page.locator("[data-session-title]")).toHaveCount(0);
	await expect(page.getByRole("tab")).toHaveCount(1);
});
test("session history follows visits and drafts in this window without adding browser entries", async ({
	page,
}) => {
	await mockSavedSessions(
		page,
		["one", "two", "three"].map((id, index) => ({
			id,
			title: "Session " + id,
			updated_at: new Date(2026, 7, 14, 11, 58 - index).toISOString(),
		})),
	);
	const input = await composer(page);
	const back = page.getByRole("button", { name: "Back to previous session" });
	const forward = page.getByRole("button", { name: "Forward to next session" });
	await expect(back).toBeDisabled();
	await expect(forward).toBeDisabled();
	const entries = await page.evaluate(() => window.history.length);
	await input.fill("Unsent at startup");
	await openSessions(page);
	for (const id of ["two", "one", "three", "three"]) {
		await sessionRow(page, id).click();
		await expectSession(page, id);
	}
	await expect(forward).toBeDisabled();
	await page.getByRole("button", { name: "Hide sessions" }).click();
	await back.click();
	await expectSession(page, "one");
	await back.click();
	await expectSession(page, "two");
	await back.click();
	await expect(input).toHaveValue("Unsent at startup");
	await expect(back).toBeDisabled();
	await forward.click();
	await expectSession(page, "two");
	await forward.click();
	await expectSession(page, "one");
	await expect(forward).toBeEnabled();
	// A new choice from the hover preview replaces the forward branch.
	await page.getByRole("button", { name: "Show sessions" }).hover();
	await expect(page.locator("[data-session-title]")).toHaveText("Session one");
	await expect(page.locator("[data-session-title]")).toBeVisible();
	await sessionRow(page, "two").click();
	await expectSession(page, "two");
	await expect(forward).toBeDisabled();
	await expect(sessionsPanel(page)).toBeHidden();
	await back.click();
	await expectSession(page, "one");
	await forward.click();
	await expectSession(page, "two");
	expect(await page.evaluate(() => window.history.length)).toBe(entries);
	await page.reload();
	await expectSession(page, "two");
	await expect(back).toBeDisabled();
	await expect(forward).toBeDisabled();
});

test("a slow session switch keeps the current chat and a later choice wins", async ({
	page,
}) => {
	const fixture = await ahpFixture(page);
	const gate = Promise.withResolvers<void>();
	for (const id of ["current", "slow", "fast"]) {
		fixture.add(
			"wingman",
			{
				id,
				title: "Session " + id,
				updated_at: new Date().toISOString(),
			},
			[{ type: "user", id: id + "-first", content: "Message in " + id }],
		);
	}
	fixture.beforeChat = async (session) => {
		if (session.id === "slow") await gate.promise;
	};
	const input = await composer(page);
	await openSessions(page);
	await sessionRow(page, "current").click();
	await expect(
		page.getByText("Message in current", { exact: true }),
	).toBeVisible();
	await input.fill("Unsent while switching");
	const bounds = await input.boundingBox();
	try {
		await sessionRow(page, "slow").click();
		await expect(
			sessionRow(page, "slow").locator('[aria-busy="true"]'),
		).toBeVisible();
		await expect(
			page.getByText("Message in current", { exact: true }),
		).toBeVisible();
		await expect(input).toHaveValue("Unsent while switching");
		expect(await input.boundingBox()).toEqual(bounds);
		await expectSession(page, "current");
		await sessionRow(page, "fast").click();
		await expect(
			page.getByText("Message in fast", { exact: true }),
		).toBeVisible();
		await expect(input).toHaveValue("");
	} finally {
		gate.resolve();
	}
	await expectSession(page, "fast");
	const back = page.getByRole("button", { name: "Back to previous session" });
	await back.click();
	await expectSession(page, "current");
	await expect(back).toBeDisabled();
	await expect(input).toHaveValue("Unsent while switching");
});

test("search dialog arrow keys remain stable while scrolling under the pointer", async ({
	page,
}) => {
	// Keep the list fixed while moving through it. A late batch of real
	// sessions would insert rows ahead of the action under the pointer.
	await mockSavedSessions(
		page,
		Array.from({ length: 5 }, (_, i) => ({
			id: `recent-${i}`,
			title: `Recent chat ${i}`,
			updated_at: `2026-08-14T10:00:0${i}Z`,
		})),
	);
	await composer(page);
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	const input = palette.getByRole("combobox", { name: "Search" });
	const options = palette.getByRole("option");
	await expect(options.filter({ hasText: "Recent chat" })).toHaveCount(5);
	await expect(options.nth(15)).toBeAttached();
	await options.nth(3).hover();
	await expect(options.nth(3)).toHaveAttribute("aria-selected", "true");
	for (let index = 4; index <= 15; index++) {
		await input.press("ArrowDown");
		await expect(options.nth(index)).toHaveAttribute("aria-selected", "true");
	}
	for (let index = 14; index >= 0; index--) {
		await input.press("ArrowUp");
		await expect(options.nth(index)).toHaveAttribute("aria-selected", "true");
	}
	await input.fill("no-match-for-this-query");
	await expect(options).toHaveCount(0);
	await input.press("ArrowDown");
	await input.fill("new chat");
	await expect(options.first()).toHaveAttribute("aria-selected", "true");
});

test("the search dialog waits for file results matching its current query", async ({
	page,
}) => {
	await writeFile(workspacePath("review-palette-alpha.txt"), "alpha\n");
	await writeFile(workspacePath("review-palette-beta.txt"), "beta\n");
	await composer(page);
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	const input = palette.getByRole("combobox", { name: "Search" });
	await input.fill("review-palette-alpha");
	await expect(
		palette.getByRole("option", { name: /review-palette-alpha/ }),
	).toBeVisible();
	await page.clock.install();
	await page.clock.pauseAt(new Date(Date.now() + 1000));
	await input.fill("review-palette-beta");
	await input.press("Enter");
	await expect(palette).toBeVisible();
	await expect(
		page.getByRole("tab", { name: /review-palette-alpha/ }),
	).toHaveCount(0);
	await page.clock.resume();
	await palette.getByRole("option", { name: /review-palette-beta/ }).click();
	await expect(
		page.getByRole("tab", { name: /review-palette-beta/ }),
	).toBeVisible();
});

test("prompt history arrows preserve drafts, selection, and multiline editing", async ({
	page,
}) => {
	await mockSavedSessions(
		page,
		[
			{
				id: "history-arrows",
				title: "History arrows",
				updated_at: "2026-09-08T10:00:00Z",
			},
		],
		[],
		"wingman",
		[
			{ id: "first", type: "user", content: "first prompt" },
			{ id: "second", type: "user", content: "second prompt" },
		],
	);
	const input = await composer(page);
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	await palette
		.getByRole("combobox", { name: "Search" })
		.fill("History arrows");
	await palette.getByRole("option", { name: "History arrows" }).click();
	await expect(page.getByText("second prompt", { exact: true })).toBeVisible();
	await input.fill("unfinished draft");
	await input.press("Shift+ArrowUp");
	await expect(input).toHaveValue("unfinished draft");
	await input.evaluate((node: HTMLTextAreaElement) =>
		node.setSelectionRange(0, node.value.length),
	);
	await input.press("ArrowUp");
	await expect(input).toHaveValue("unfinished draft");
	await input.evaluate((node: HTMLTextAreaElement) =>
		node.setSelectionRange(node.value.length, node.value.length),
	);
	await input.press("ArrowUp");
	await expect(input).toHaveValue("second prompt");
	await input.press("ArrowUp");
	await expect(input).toHaveValue("first prompt");
	await input.press("ArrowUp");
	await expect(input).toHaveValue("first prompt");
	await input.press("ArrowDown");
	await expect(input).toHaveValue("second prompt");
	await input.press("ArrowDown");
	await expect(input).toHaveValue("unfinished draft");
	await input.fill("line one\nline two");
	await input.press("ArrowUp");
	await expect(input).toHaveValue("line one\nline two");
	await input.dispatchEvent("keydown", { key: "ArrowUp", isComposing: true });
	await expect(input).toHaveValue("line one\nline two");
	await input.fill("edited recall");
	await input.press("ArrowDown");
	await expect(input).toHaveValue("edited recall");
	const wrapped = "a wrapped prompt ".repeat(40);
	await input.fill(wrapped);
	await input.press("ArrowUp");
	await expect(input).toHaveValue(wrapped);
});

test("composition keys do not submit prompts or run palette commands", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("未確定の入力");
	await input.dispatchEvent("keydown", { key: "Enter", isComposing: true });
	await expect(input).toHaveValue("未確定の入力");
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	const search = palette.getByRole("combobox", { name: "Search" });
	await search.fill("New session");
	await expect(palette.getByRole("option").first()).toBeVisible();
	await search.dispatchEvent("keydown", { key: "Enter", isComposing: true });
	await expect(palette).toBeVisible();
	await search.press("Escape");
	await expect(input).toHaveValue("未確定の入力");
});

test("composer harness selector preserves drafts when switching before the first message", async ({
	page,
}) => {
	const backend = await mockACPBackend(page);
	const input = await composer(page);
	await input.fill("Keep this draft across harnesses");
	await input.evaluate((element) =>
		element.setAttribute("data-original-composer", "yes"),
	);
	const composers = page.locator("[data-chat-composer]");
	const picker = page.locator("[data-composer-harness] button");
	await expect(picker).toHaveAccessibleName("Harness: Wingman");
	await picker.click();
	const menu = page.getByRole("menu", { name: "Harness", exact: true });
	await expect(
		menu.getByRole("menuitemradio", { name: "Wingman", exact: true }),
	).toHaveAttribute("aria-checked", "true");
	await page.screenshot({
		path: test.info().outputPath("composer-harness-picker.png"),
	});
	await menu
		.getByRole("menuitemradio", { name: "Wingman", exact: true })
		.click();
	await expect(composers).toHaveCount(1);
	expect(backend.creations).toHaveLength(0);
	await picker.click();
	await expect(
		menu.getByRole("menuitemradio", { name: "Wingman", exact: true }),
	).toBeFocused();
	await page.keyboard.press("Home");
	await page.keyboard.press("ArrowDown");
	await expect(
		menu.getByRole("menuitemradio", { name: "Codex", exact: true }),
	).toBeFocused();
	await page.keyboard.press("Enter");
	await expect(
		page.getByTitle("codex-test · default").filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByPlaceholder("Message Codex…").filter({ visible: true }),
	).toHaveValue("Keep this draft across harnesses");
	for (const name of ["Wingman", "Codex"]) {
		await picker.click();
		await menu.getByRole("menuitemradio", { name, exact: true }).click();
		const currentInput = page.getByPlaceholder(`Message ${name}…`);
		await expect(currentInput).toHaveValue("Keep this draft across harnesses");
		await expect(currentInput).toHaveAttribute("data-original-composer", "yes");
		await expect(composers).toHaveCount(1);
		await expect(picker).toHaveAccessibleName(`Harness: ${name}`);
	}
	await expect(
		page.getByTitle("codex-test · default").filter({ visible: true }),
	).toBeVisible();
	expect(backend.creations).toHaveLength(1);
	expect(backend.commands).toEqual([]);
	const harness = await page.locator("[data-composer-harness]").boundingBox();
	const folder = await page.locator(".composer-project").boundingBox();
	await expect(page.locator("[data-composer-mode]")).toHaveCount(0);
	const model = await page.locator("[data-composer-model]").boundingBox();
	expect(harness!.x + harness!.width).toBeLessThanOrEqual(folder!.x);
	expect(folder!.x + folder!.width).toBeLessThanOrEqual(model!.x);
});

test("composer harness switching preserves existing conversations and their drafts", async ({
	page,
}) => {
	await mockACPBackend(page, "codex", [
		{ id: "question", type: "user", content: "Keep this conversation" },
		{ id: "answer", type: "assistant", content: "The existing answer" },
	]);
	await page.goto("/codex/new-session");
	const input = page
		.getByPlaceholder("Message Codex…")
		.filter({ visible: true });
	await expect(
		page.getByText("The existing answer", { exact: true }),
	).toBeVisible();
	await input.fill("An unsent follow-up");
	const originalURL = page.url();
	await page
		.getByRole("button", { name: "Harness: Codex", exact: true })
		.click();
	const menu = page.getByRole("menu", { name: "Harness", exact: true });
	await expect(
		menu.getByText("Switching harness opens a new session."),
	).toBeVisible();
	await menu.getByRole("menuitemradio", { name: "Codex", exact: true }).click();
	await expect(page).toHaveURL(originalURL);
	await page
		.getByRole("button", { name: "Harness: Codex", exact: true })
		.click();
	await menu
		.getByRole("menuitemradio", { name: "Wingman", exact: true })
		.click();
	await expect(
		page.getByPlaceholder("Message Wingman…").filter({ visible: true }),
	).toHaveValue("");
	await expect(page.locator("[data-chat-composer]")).toHaveCount(1);
	await page.keyboard.press("Control+k");
	await page
		.getByRole("option", { name: /Recover draft: An unsent follow-up/ })
		.click();
	await expect(page).toHaveURL(originalURL);
	await expect(input).toHaveValue("An unsent follow-up");
	await expect(
		page.getByText("The existing answer", { exact: true }),
	).toBeVisible();
	await expect(
		page.getByRole("button", { name: "Harness: Codex", exact: true }),
	).toBeVisible();
});

test("Windows File menu groups session, folder and native window commands", async ({
	page,
}) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "windows" } });
		window.addEventListener("shell:command", (event) => {
			document.documentElement.dataset.command = (event as CustomEvent).detail;
		});
	});
	await page.route("**/app/workspaces/new", (route) =>
		route.fulfill({ json: { path: workspacePath(".") } }),
	);
	await page.route("**/app/window", (route) => route.fulfill({ status: 204 }));
	await page.route("**/app/folder", (route) =>
		route.fulfill({ json: { path: "" } }),
	);
	const input = await composer(page);
	await page.evaluate(() => {
		document.documentElement.dataset.windowChrome = "windows-overlay";
	});
	await openSessions(page);
	const toggle = page.getByRole("button", { name: "File menu" });
	const menu = page.getByRole("menu", { name: "File", exact: true });
	const choose = async (name: string) => {
		await toggle.click();
		await menu.getByRole("menuitem", { name, exact: true }).click();
		await expect(menu).toBeHidden();
	};
	await input.fill("Keep this draft");
	await toggle.click();
	await expect(
		menu.locator('[role="menuitem"], [role="separator"]'),
	).toHaveText([
		"New SessionCtrl+N",
		"New WindowCtrl+Shift+N",
		"",
		"Open Folder…Ctrl+O",
		"Settings…Ctrl+,",
		"",
		"Close WindowCtrl+Shift+W",
		"Close All",
	]);
	await menu.getByRole("menuitem", { name: "New Session" }).click();
	await expect(input).toHaveValue("");
	await expect(
		sessionsPanel(page).getByRole("button", { name: "Keep this draft" }),
	).toBeVisible();
	await Promise.all([
		page.waitForRequest("**/app/window"),
		choose("New Window"),
	]);
	await Promise.all([
		page.waitForRequest("**/app/folder"),
		choose("Open Folder…"),
	]);
	await choose("Settings…");
	const settings = page.getByRole("dialog", { name: "Settings" });
	await expect(settings).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(settings).toBeHidden();
	const root = page.locator("html");
	await choose("Close Window");
	await expect(root).toHaveAttribute("data-command", "close-window");
	await choose("Close All");
	await expect(root).toHaveAttribute("data-command", "close-all");
	await input.fill("Another draft");
	await input.press("Control+n");
	await expect(input).toHaveValue("");
	await Promise.all([
		page.waitForRequest("**/app/window"),
		input.press("Control+Shift+n"),
	]);
	await Promise.all([
		page.waitForRequest("**/app/folder"),
		input.press("Control+o"),
	]);
	await input.press("Control+Shift+w");
	await expect(root).toHaveAttribute("data-command", "close-window");
});

test("Windows caption leaves room for tabs when the workspace divider moves", async ({
	page,
}) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", {
			value: {
				platform: "windows",
				titleBar: {
					overlay: true,
					height: 44,
					insets: { left: 0, right: 138 },
					maximized: false,
				},
			},
		});
	});
	await page.route("**/app/workspaces/new", (route) =>
		route.fulfill({ json: { path: workspacePath(".") } }),
	);
	await page.setViewportSize({ width: 1405, height: 800 });
	await composer(page);
	await page.evaluate(() => {
		const root = document.documentElement;
		root.dataset.windowChrome = "windows-overlay";
		root.style.setProperty("--shell-titlebar-inset-right", "138px");
		root.style.setProperty("--shell-titlebar-height", "44px");
	});
	await page.keyboard.press("Control+Shift+d");
	const toolbar = page.locator("[data-titlebar-workspace]");
	await expect(toolbar).toBeVisible();
	const rows = page.locator("[data-stacked-toolbar]");
	await expect(rows).toHaveCount(0);
	const divider = page.getByRole("separator", { name: "Resize workspace" });
	const box = (await divider.boundingBox())!;
	await page.mouse.move(box.x + box.width / 2, box.y + 60);
	await page.mouse.down();
	await page.mouse.move(1115, box.y + 60, { steps: 10 });
	await page.mouse.up();
	await expect(rows).toHaveCount(1);
	await expect
		.poll(async () => (await toolbar.boundingBox())!.width)
		.toBeGreaterThanOrEqual(279);
	await expect(
		page.getByRole("button", { name: "Add workspace view" }),
	).toBeInViewport();
	await expect(
		page.getByRole("button", { name: "Hide workspace" }),
	).toBeInViewport();
	await page.getByRole("button", { name: "Enter fullscreen" }).click();
	await expect(rows).toHaveCount(0);
});

test.describe("desktop windows", () => {
	// The window chooses its project and receives its own instance from the host.
	test.use({ extraHTTPHeaders: {} });
	test.beforeEach(async ({ page }) => {
		await page.addInitScript(() => {
			Object.defineProperty(window, "shell", { value: { platform: "macos" } });
		});
	});

	async function openDesktopProject(
		page: Page,
		prepare?: (path: string) => Promise<void>,
	) {
		const path = await realpath(await mkdtemp(workspacePath("desktop-")));
		await prepare?.(path);
		await page.route("**/app/workspaces/new", (route) =>
			route.fulfill({ json: { path } }),
		);
		await page.route("**/app/workspaces", (route) =>
			route.fulfill({ json: [path] }),
		);
		const input = await composer(page);
		return { path, input };
	}

	function fixtureGit(path: string, ...args: string[]) {
		return execFileSync(
			"git",
			[
				"-c",
				"core.hooksPath=/dev/null",
				"-c",
				"commit.gpgsign=false",
				"-c",
				"user.name=Test",
				"-c",
				"user.email=test@example.invalid",
				...args,
			],
			{ cwd: path, encoding: "utf8" },
		).trim();
	}
	async function branchFixture(path: string) {
		const git = (...args: string[]) => fixtureGit(path, ...args);
		git("init", "-qb", "main");
		await writeFile(join(path, "version.txt"), "first\n");
		git("add", "version.txt");
		git("commit", "-qm", "First");
		git("branch", "release/one");
		await writeFile(join(path, "version.txt"), "second\n");
		git("commit", "-qam", "Second");
	}
	async function enableWorktree(page: Page) {
		await page.getByRole("button", { name: /^Branch ·/ }).click();
		const toggle = page.getByRole("menuitemcheckbox", { name: "Worktree" });
		await toggle.click();
		await expect(toggle).toBeChecked();
		await page.keyboard.press("Escape");
		await expect(toggle).toBeHidden();
	}

	test("running tasks stay in the workspace and leave the chat unobstructed", async ({
		page,
	}) => {
		const { input } = await openDesktopProject(page);
		await page.route(/\/api\/v2\/chats\/[^/]+\/tasks$/, (route) =>
			route.fulfill({
				json: [
					{
						id: "review",
						description: "Review the forecast",
						agent_type: "code-reviewer",
						status: "running",
						elapsed_seconds: 3,
						seq: 1,
					},
				],
			}),
		);
		await input.fill("desktop forecast review");
		await input.press("Enter");
		const history = page.getByRole("region", { name: "Chat history" });
		await expect(history).toContainText("The heron flies at dawn.");
		const agents = page.getByRole("button", { name: "Show agents" });
		await expect(agents).toBeVisible();
		await expect(history.getByText("Review the forecast")).toHaveCount(0);
		await expect(history.getByText(/^Background tasks ·/)).toHaveCount(0);
		await expect(
			page.getByRole("button", { name: "Session activity" }),
		).toHaveCount(0);
		await input.fill("Keep this draft");
		for (const width of [1280, 560]) {
			await page.setViewportSize({ width, height: 720 });
			await input.press("Meta+Shift+a");
			await expect(
				page.getByRole("complementary", { name: "Session activity" }),
			).toHaveCount(0);
			await expect(input).toHaveValue("Keep this draft");
		}
		await agents.click();
		await expect(
			page.getByRole("tab", { name: "Background tasks" }),
		).toBeVisible();
		await expect(page.getByTitle("Review the forecast")).toBeVisible();
		await expect(history.getByText("Review the forecast")).toHaveCount(0);
	});

	test("the harness comes before folder and branch and only shows a non-default mode", async ({
		page,
	}) => {
		await openDesktopProject(page, branchFixture);
		const controls = page.locator("[data-composer-settings]");
		const harness = controls.getByRole("button", { name: /^Harness:/ });
		await expect(harness).toHaveText("Wingman");
		await expect(harness.locator("img")).toHaveCSS("height", "14px");
		const folder = controls.getByRole("button", { name: /^Folder:/ });
		const branch = controls.getByRole("button", { name: "Branch · main" });
		await expect(branch).toBeVisible();
		for (const width of [1280, 400]) {
			await page.setViewportSize({ width, height: 720 });
			const [agentBox, folderBox, branchBox] = await Promise.all(
				[harness, folder, branch].map((control) => control.boundingBox()),
			);
			expect(agentBox!.x + agentBox!.width).toBeLessThanOrEqual(folderBox!.x);
			expect(folderBox!.x + folderBox!.width).toBeLessThanOrEqual(branchBox!.x);
		}
		await page.setViewportSize({ width: 1280, height: 720 });
		await harness.click();
		const mode = (name: string) =>
			page.getByRole("menuitemradio", { name, exact: true });
		await mode("Plan").click();
		await expect(harness).toHaveText("Wingman Plan");
		await harness.click();
		await mode("Agent").click();
		await expect(harness).toHaveText("Wingman");
	});

	test("a fresh chat switches the folder before sending, then keeps only review and copy actions", async ({
		page,
	}) => {
		const { input, path } = await openDesktopProject(page, branchFixture);
		const branch = page.getByRole("button", {
			name: "Branch · main",
			exact: true,
		});
		const copy = page.getByRole("menuitem", { name: "Copy branch name" });
		const menu = page.getByRole("menu", { name: "Branch and worktree" });
		const changes = menu.getByRole("menuitem", { name: /View changes/ });
		const worktrees = menu.getByRole("menuitem", {
			name: "Worktrees",
			exact: true,
		});
		await input.fill("desktop forecast review");
		await branch.click();
		await expect(
			page.getByRole("menuitemcheckbox", { name: "Worktree" }),
		).toBeVisible();
		await expect(menu).not.toContainText("Local checkout");
		await expect(menu.getByRole("menuitem", { name: /^Branch/ })).toBeVisible();
		await expect(copy).toHaveCount(0);
		await expect(changes).toHaveCount(0);
		await expect(worktrees).toHaveCount(0);
		await expect(menu.getByRole("separator")).toHaveCount(0);
		await menu.getByRole("menuitem", { name: /^Branch/ }).click();
		await menu.getByRole("menuitemradio", { name: "release/one" }).click();
		const release = page.getByRole("button", { name: "Branch · release/one" });
		await expect(release).toBeVisible();
		expect(fixtureGit(path, "branch", "--show-current")).toBe("release/one");
		await expect(input).toHaveValue("desktop forecast review");

		await input.press("Enter");
		await expect(page.locator("main")).toContainText(
			"The heron flies at dawn.",
		);
		await release.click();
		await expect(copy).toBeVisible();
		await expect(changes).toBeVisible();
		await expect(worktrees).toBeVisible();
		await expect(menu.getByRole("menuitem")).toHaveCount(3);
		await expect(menu.getByRole("menuitemcheckbox")).toHaveCount(0);
		await expect(menu).not.toContainText(/Switch branch|Draft request/);
	});

	test("desktop worktree keeps voice for an empty draft and connects only in the chosen checkout", async ({
		page,
	}) => {
		await prepareMicrophone(page);
		const { path, input } = await openDesktopProject(page, async (dir) => {
			await branchFixture(dir);
			await writeFile(join(dir, "local.txt"), "original only");
		});
		const voice = page.getByRole("button", {
			name: "Start voice conversation",
			exact: true,
		});
		const send = page.getByRole("button", {
			name: "Send (Enter)",
			exact: true,
		});
		const toggle = page.getByRole("menuitemcheckbox", { name: "Worktree" });
		const menu = page.getByRole("menu", { name: "Branch and worktree" });
		const initial = fixtureGit(path, "worktree", "list", "--porcelain");
		const calls: (string | null)[] = [];
		page.on("websocket", (socket) => {
			const url = new URL(socket.url());
			if (url.pathname.endsWith("/conversation"))
				calls.push(url.searchParams.get("instance"));
		});
		await expect(voice).toBeEnabled();
		await page.getByRole("button", { name: "Branch · main" }).click();
		await toggle.click();
		await expect(voice).toBeEnabled();
		await toggle.click();
		await expect(voice).toBeEnabled();
		await toggle.click();
		await menu.getByLabel("Worktree name").fill("bad/name");
		await expect(voice).toBeDisabled();
		await expect(send).toHaveCount(0);
		await menu.getByLabel("Worktree name").fill("voice-task");
		await menu.getByRole("menuitem", { name: /Start from/ }).click();
		await menu.getByRole("menuitemradio", { name: "release/one" }).click();
		await page.reload();
		await expect(
			page.getByRole("button", {
				name: /New worktree · wingman\/voice-task from release\/one/,
			}),
		).toBeVisible();
		const streams = await page.evaluateHandle(() => {
			const microphones: MediaStream[] = [];
			const devices = navigator.mediaDevices;
			const open = devices.getUserMedia.bind(devices);
			devices.getUserMedia = async (constraints) => {
				const stream = await open(constraints);
				microphones.push(stream);
				return stream;
			};
			return microphones;
		});
		await expect(voice).toBeEnabled();
		await input.fill("A typed prompt");
		await expect(send).toBeEnabled();
		await expect(voice).toHaveCount(0);
		await input.fill("");
		await expect(voice).toBeEnabled();
		expect(fixtureGit(path, "worktree", "list", "--porcelain")).toBe(initial);
		expect(await streams.evaluate((items) => items.length)).toBe(0);
		const creating = page.waitForResponse("**/api/workspace/worktrees/create");
		await voice.click();
		const { instanceId, path: linked } = await (await creating).json();
		await expect(page.locator("main")).toContainText(
			"Voice coding task complete.",
		);
		expect(new URL(page.url()).searchParams.get("project")).toBe(linked);
		expect(calls).toEqual([instanceId]);
		expect(fixtureGit(linked, "branch", "--show-current")).toBe(
			"wingman/voice-task",
		);
		expect(await readFile(join(linked, "version.txt"), "utf8")).toBe("first\n");
		expect(await readdir(linked)).not.toContain("local.txt");
		expect(await readFile(join(path, "local.txt"), "utf8")).toBe(
			"original only",
		);
		expect(fixtureGit(path, "branch", "--show-current")).toBe("main");
		await expect(
			page.getByRole("button", { name: "End voice conversation", exact: true }),
		).toBeVisible();
		await expect(input).toBeFocused();
		await page.keyboard.press("Escape");
		await expect(voice).toBeEnabled();
		expect(
			await streams.evaluate((items) => items.map((stream) => stream.active)),
		).toEqual([false]);
		await page.getByRole("button", { name: /^Worktree · voice-task/ }).click();
		await page
			.getByRole("menuitem", { name: "Original workspace", exact: true })
			.click();
		await expect(
			page.getByRole("button", { name: "Branch · main" }),
		).toBeVisible();
		await expect(voice).toBeEnabled();
	});

	test("desktop worktree voice waits for microphone permission before creating a checkout", async ({
		page,
	}) => {
		await prepareMicrophone(page);
		const { path } = await openDesktopProject(page, branchFixture);
		const initial = fixtureGit(path, "worktree", "list", "--porcelain");
		await page.evaluate(() => {
			navigator.mediaDevices.getUserMedia = async () => {
				throw new DOMException("Microphone access denied", "NotAllowedError");
			};
		});
		await enableWorktree(page);
		const voice = page.getByRole("button", {
			name: "Start voice conversation",
			exact: true,
		});
		await voice.click();
		await expect(page.getByText("Microphone access denied")).toBeVisible();
		await expect(voice).toBeEnabled();
		await expect(
			page.getByRole("button", { name: /^New worktree ·/ }),
		).toBeEnabled();
		expect(new URL(page.url()).searchParams.get("project")).toBe(path);
		expect(fixtureGit(path, "worktree", "list", "--porcelain")).toBe(initial);
	});

	test("desktop worktree voice can be canceled during checkout without connecting in the original folder", async ({
		page,
	}) => {
		await prepareMicrophone(page);
		const { path } = await openDesktopProject(page, branchFixture);
		const voice = page.getByRole("button", {
			name: "Start voice conversation",
			exact: true,
		});
		const initial = fixtureGit(path, "worktree", "list", "--porcelain");
		const calls: string[] = [];
		page.on("websocket", (socket) => {
			if (new URL(socket.url()).pathname.endsWith("/conversation"))
				calls.push(socket.url());
		});
		await enableWorktree(page);
		const create = Promise.withResolvers<Route>();
		await page.route("**/api/workspace/worktrees/create", create.resolve);
		await voice.click();
		const request = await create.promise;
		await page
			.getByRole("button", { name: "End voice conversation", exact: true })
			.click();
		await request.abort();
		await expect(voice).toBeEnabled();
		await expect(
			page.getByRole("button", { name: /^New worktree ·/ }),
		).toBeEnabled();
		await expect(page.getByText("Could not start in a worktree")).toHaveCount(
			0,
		);
		expect(new URL(page.url()).searchParams.get("project")).toBe(path);
		expect(fixtureGit(path, "worktree", "list", "--porcelain")).toBe(initial);
		expect(calls).toEqual([]);
	});

	test("desktop worktree starts on send, returns to inline review and keeps local edits", async ({
		page,
	}) => {
		const { path, input } = await openDesktopProject(page, async (path) => {
			await branchFixture(path);
			await writeFile(join(path, "local-only.txt"), "local edits\n");
		});
		const initial = fixtureGit(path, "worktree", "list", "--porcelain");
		const menu = page.getByRole("menu", { name: "Branch and worktree" });
		const toggle = page.getByRole("menuitemcheckbox", { name: "Worktree" });
		await input.fill("desktop forecast review");
		await enableWorktree(page);
		const picker = page.getByRole("button", { name: /^New worktree ·/ });
		await picker.click();
		await expect(toggle).toBeChecked();
		await expect(menu.getByRole("menuitem")).toHaveCount(1);
		await expect(menu.getByRole("separator")).toHaveCount(0);
		await toggle.click();
		await expect(toggle).not.toBeChecked();
		await expect(input).toHaveValue("desktop forecast review");
		await menu.getByRole("menuitem", { name: /Branch/ }).click();
		await expect(
			menu.getByRole("menuitemradio", { name: "release/one" }),
		).toBeDisabled();
		await menu.getByLabel("Back to branch and worktree").click();
		await toggle.click();
		await menu.getByLabel("Worktree name").fill("isolate-weather");
		await menu.getByRole("menuitem", { name: /Start from/ }).click();
		await menu.getByLabel("Search branches").fill("release");
		await menu.getByRole("menuitemradio", { name: "release/one" }).click();
		await expect(picker).toHaveAccessibleName(
			/isolate-weather from release\/one/,
		);
		expect(fixtureGit(path, "worktree", "list", "--porcelain")).toBe(initial);
		await page.reload();
		await expect(picker).toHaveAccessibleName(
			/isolate-weather from release\/one/,
		);
		await expect(input).toHaveValue("desktop forecast review");
		// The local draft can return before the host reconnects after reload.
		await expect(
			page.getByRole("button", { name: "Send (Enter)", exact: true }),
		).toBeEnabled();
		await input.press("Enter");
		await expect(page.locator("main")).toContainText(
			"The heron flies at dawn.",
		);
		await expect(
			page
				.locator("main")
				.getByText("desktop forecast review", { exact: true }),
		).toHaveCount(1);
		const linked = new URL(page.url()).searchParams.get("project")!;
		expect(linked).not.toBe(path);
		expect(fixtureGit(linked, "branch", "--show-current")).toBe(
			"wingman/isolate-weather",
		);
		expect(await readFile(join(linked, "version.txt"), "utf8")).toBe("first\n");
		expect(await readdir(linked)).not.toContain("local-only.txt");
		await writeFile(join(linked, "weather.md"), "From the isolated session\n");
		fixtureGit(linked, "add", "weather.md");
		fixtureGit(linked, "commit", "-qm", "Save one edit");
		await writeFile(join(linked, "midweek.txt"), "Rain\n");
		await page.getByRole("button", { name: "Open workspace" }).click();
		await page.getByRole("button", { name: "Changes", exact: true }).click();
		const scope = page.getByRole("button", { name: /^Change scope:/ });
		await expect(scope).toHaveAccessibleName(
			/release\/one → wingman\/isolate-weather/,
		);
		await expect(page.locator('[data-compare-file="weather.md"]')).toHaveCount(
			1,
		);
		await expect(page.locator('[data-compare-file="midweek.txt"]')).toHaveCount(
			1,
		);
		await page.setViewportSize({ width: 560, height: 520 });
		await expect(scope.getByText("All vs release/one")).toBeVisible();
		await expect(scope).toHaveAccessibleName(
			/release\/one → wingman\/isolate-weather/,
		);
		await page.setViewportSize({ width: 1200, height: 800 });
		await expect(scope.getByText("All vs release/one")).toBeHidden();
		await scope.click();
		await page
			.getByRole("menuitemradio", { name: "Uncommitted changes" })
			.click();
		await expect(page.locator('[data-compare-file="weather.md"]')).toHaveCount(
			0,
		);
		await expect(page.locator('[data-compare-file="midweek.txt"]')).toHaveCount(
			1,
		);
		await scope.click();
		await page.getByRole("menuitem", { name: /Compare against/ }).click();
		await page
			.getByRole("menu", { name: "Compare against" })
			.getByRole("menuitemradio", { name: "main" })
			.click();
		await expect(scope).toHaveAccessibleName(/main → wingman\/isolate-weather/);
		await expect(page.locator('[data-compare-file="weather.md"]')).toHaveCount(
			1,
		);
		const start = fixtureGit(path, "rev-parse", "release/one");
		fixtureGit(path, "branch", "-d", "release/one");
		await page.reload();
		await page.getByRole("button", { name: "Open workspace" }).click();
		await page.getByRole("button", { name: "Changes", exact: true }).click();
		await expect(scope).toHaveAccessibleName(
			new RegExp(start.slice(0, 8) + " →"),
		);
		await expect(page.locator('[data-compare-file="weather.md"]')).toHaveCount(
			1,
		);
		await page
			.getByRole("button", { name: /^Worktree · isolate-weather/ })
			.click();
		await expect(menu).toContainText("Worktree · isolate-weather");
		await menu
			.getByRole("menuitem", { name: "Review in original workspace" })
			.click();
		const panel = page.getByRole("region", { name: "Worktrees" });
		await expect(
			panel.getByRole("checkbox", { name: "Apply weather.md" }),
		).toBeChecked();
		const midweek = panel.getByRole("checkbox", { name: "Apply midweek.txt" });
		const all = panel.getByRole("checkbox", {
			name: "Select all available files",
		});
		await expect(all).toBeChecked();
		await expect(all).toHaveCSS("appearance", "none");
		await expect(midweek).toHaveCSS("appearance", "none");
		await midweek.focus();
		await midweek.press("Space");
		await expect(midweek).not.toBeChecked();
		await expect(all).toBeChecked({ indeterminate: true });
		await page.setViewportSize({ width: 400, height: 320 });
		await expect(all).toBeInViewport({ ratio: 1 });
		await expect(midweek).toBeInViewport({ ratio: 1 });
		await expect(
			panel.getByRole("button", { name: "Apply 1 file" }),
		).toBeInViewport({ ratio: 1 });
		await expect(input).toHaveValue("");
		expect(new URL(page.url()).searchParams.get("project")).toBe(path);
		await panel.getByRole("button", { name: "Apply 1 file" }).click();
		await expect(panel.getByRole("status")).toContainText("Applied 1 file");
		expect(await readFile(join(path, "weather.md"), "utf8")).toBe(
			"From the isolated session\n",
		);
		expect(await readdir(path)).not.toContain("midweek.txt");
		expect(await readFile(join(linked, "midweek.txt"), "utf8")).toBe("Rain\n");
		expect(await readFile(join(path, "local-only.txt"), "utf8")).toBe(
			"local edits\n",
		);
		expect(await readFile(join(path, "version.txt"), "utf8")).toBe("second\n");
		expect(fixtureGit(path, "branch", "--show-current")).toBe("main");
	});

	test("desktop worktree creation refuses a retained branch and keeps the draft for retry", async ({
		page,
	}) => {
		const { path, input } = await openDesktopProject(page, async (path) => {
			await branchFixture(path);
			fixtureGit(path, "branch", "wingman/reserved");
			fixtureGit(path, "switch", "-q", "release/one");
		});
		await input.fill("desktop forecast review");
		await expect(
			page.getByRole("button", { name: "Branch · release/one" }),
		).toBeVisible();
		await enableWorktree(page);
		const picker = page.getByRole("button", { name: /^New worktree ·/ });
		await picker.click();
		const name = page.getByLabel("Worktree name");
		await name.click();
		await name.fill("reserved");
		await expect(picker).toHaveAccessibleName(
			/wingman\/reserved from release\/one/,
		);
		await name.press("Enter");
		await expect(picker).toHaveAttribute("aria-expanded", "false");
		await input.press("Enter");
		await expect(
			page.getByText(/branch wingman\/reserved already exists/),
		).toBeVisible();
		await expect(input).toHaveValue("desktop forecast review");
		expect(new URL(page.url()).searchParams.get("project")).toBe(path);
		await picker.click();
		await name.click();
		await name.fill("retry-weather");
		await expect(picker).toHaveAccessibleName(
			/wingman\/retry-weather from release\/one/,
		);
		await name.press("Enter");
		await expect(picker).toHaveAttribute("aria-expanded", "false");
		await input.press("Enter");
		await expect(page.locator("main")).toContainText(
			"The heron flies at dawn.",
		);
		await expect(page).toHaveURL(/retry-weather/);
		const linked = new URL(page.url()).searchParams.get("project")!;
		expect(await readFile(join(linked, "version.txt"), "utf8")).toBe("first\n");
	});

	test("desktop worktree holds an unsent draft until its file is available in that checkout", async ({
		page,
	}) => {
		const name = "draft-only.txt";
		const { path, input } = await openDesktopProject(page, async (dir) => {
			await branchFixture(dir);
			await writeFile(join(dir, name), "original workspace only\n");
		});
		await input.fill("desktop forecast review");
		await page.keyboard.press("Meta+Shift+d");
		await page
			.getByRole("button", { name: "More actions for " + name })
			.click();
		await page.getByRole("menuitem", { name: "Attach as context" }).click();
		await enableWorktree(page);
		await input.press("Enter");
		const problem = page.getByRole("alert").filter({ hasText: name });
		await expect(problem).toContainText("missing from this worktree");
		const linked = new URL(page.url()).searchParams.get("project")!;
		expect(linked).not.toBe(path);
		expect(await readdir(linked)).not.toContain(name);
		await expect(input).toHaveValue("desktop forecast review");
		await expect(
			page.getByRole("group", { name: "Start a session" }),
		).toHaveCount(0);
		await page.getByRole("button", { name: /^Worktree ·/ }).click();
		await expect(
			page.getByRole("menuitem", { name: "Original workspace", exact: true }),
		).toBeVisible();
		await page.keyboard.press("Escape");
		await input.press("Enter");
		await expect(problem).toBeVisible();
		await expect(page.locator(".chat-user-message")).toHaveCount(0);
		await expect(
			page.locator("[data-composer-surface]").getByTitle(name),
		).toBeVisible();
		await writeFile(join(linked, name), "worktree version\n");
		await input.press("Enter");
		await expect(page.locator("main")).toContainText(
			"The heron flies at dawn.",
		);
		await expect(page.locator(".chat-user-message")).toHaveCount(1);
		await expect(problem).toHaveCount(0);
		await expect(input).toHaveValue("");
		expect(await readFile(join(path, name), "utf8")).toBe(
			"original workspace only\n",
		);
	});

	test("desktop worktree used by a Search command leaves just the unsent text in the original folder", async ({
		page,
	}) => {
		await page.route("**/api/workspace/skills", (route) =>
			route.fulfill({
				json: [{ name: "forecast", description: "Review the forecast" }],
			}),
		);
		const { input } = await openDesktopProject(page, branchFixture);
		await input.fill("A separate unsent draft");
		await enableWorktree(page);
		await page.keyboard.press("Meta+k");
		await page.getByRole("combobox", { name: "Search" }).fill("/forecast");
		await page.getByRole("option", { name: /\/forecast/ }).click();
		await expect(page.locator("main")).toContainText("/forecast");
		await page.getByRole("button", { name: /^Worktree · task-/ }).click();
		await page
			.getByRole("menuitem", { name: "Original workspace", exact: true })
			.click();
		await expect(input).toHaveValue("A separate unsent draft");
		await expect(
			page.getByRole("button", { name: "Branch · main" }),
		).toBeVisible();
	});

	test("desktop worktree retry recovers a lost creation reply in the same checkout", async ({
		page,
	}) => {
		const { path, input } = await openDesktopProject(page, branchFixture);
		await input.fill("desktop forecast review");
		await enableWorktree(page);
		let linked = "";
		await page.route(
			"**/api/workspace/worktrees/create",
			async (route) => {
				const response = await route.fetch();
				expect(response.status()).toBe(200);
				linked = (await response.json()).path;
				await route.fulfill({ status: 503, body: "The reply was lost" });
			},
			{ times: 1 },
		);
		await input.press("Enter");
		await expect(page.getByText("The reply was lost")).toBeVisible();
		await expect(input).toHaveValue("desktop forecast review");
		expect(new URL(page.url()).searchParams.get("project")).toBe(path);
		const created = fixtureGit(path, "worktree", "list", "--porcelain");
		expect(created).toContain(linked);
		await input.press("Enter");
		await expect(
			page
				.locator("main")
				.getByText("The heron flies at dawn.", { exact: true }),
		).toHaveCount(1);
		expect(new URL(page.url()).searchParams.get("project")).toBe(linked);
		expect(fixtureGit(path, "worktree", "list", "--porcelain")).toBe(created);
		await expect(input).toHaveValue("");
	});

	test("desktop width boundaries preserve the draft, sidebar preference and workspace tabs", async ({
		page,
	}) => {
		const { input } = await openDesktopProject(page);
		const button = (name: string) =>
			page.getByRole("button", { name, exact: true });
		const size = async (
			width: number,
			sidebar: boolean,
			chat: boolean,
			height = 600,
		) => {
			await page.setViewportSize({ width, height });
			await expect(
				button(sidebar ? "Hide sessions" : "Show sessions"),
			).toBeVisible();
			if (chat) await expect(input).toBeInViewport();
			else await expect(input).not.toBeInViewport();
			await expect
				.poll(() =>
					page.evaluate(() => {
						const selectors = [
							".view-toolbar",
							"[data-composer-settings]",
							"[data-window-titlebar]",
							"[data-titlebar-workspace]",
						];
						return [
							...document.querySelectorAll<HTMLElement>(selectors.join(",")),
						]
							.filter(
								(el) => el.clientWidth && el.scrollWidth > el.clientWidth + 1,
							)
							.map((el) => el.className);
					}),
				)
				.toEqual([]);
		};
		await input.fill("Keep this draft");
		await size(701, true, true);
		await size(700, false, true);
		await button("Show sessions").click();
		const preview = page.locator("[data-sessions-preview]");
		await expect(preview).toBeVisible();
		await page.keyboard.press("Escape");
		await expect(preview).toBeHidden();
		await size(1200, true, true);
		await button("Open workspace").click();
		await size(841, true, true);
		await size(840, false, true);
		await size(560, false, true, 520);
		await expect(workspacePanel(page)).toHaveCSS("width", "280px");
		await button("Changes").click();
		for (const name of ["Files", "Background tasks"]) {
			await button("Add workspace view").click();
			await page.getByRole("menuitem", { name, exact: true }).click();
		}
		// Opening short named tabs used to feed the overflow button width
		// back into the decision to show it. Exercise both sides repeatedly.
		await size(1405, true, true);
		await expect(button("Hidden workspace tabs")).toBeHidden();
		await expect(page.locator("[data-center-tab]")).toHaveCount(3);
		const selected = page.getByRole("tab", { selected: true });
		// WebKit rounds a fractional tab edge to a device pixel.
		await expect(selected).toBeInViewport({ ratio: 0.99 });
		await expect(selected.locator("[data-tab-close]")).toBeVisible();
		await expect
			.poll(() =>
				page
					.locator("[data-tab-label] > span")
					.evaluateAll((labels) =>
						labels.every((label) => label.scrollWidth <= label.clientWidth + 1),
					),
			)
			.toBe(true);
		await size(840, false, true);
		await expect(button("Hidden workspace tabs")).toBeVisible();
		await size(560, false, true, 520);
		await expect(selected).toBeInViewport({ ratio: 0.99 });
		await button("Hidden workspace tabs").click();
		await page.getByRole("menuitem", { name: "Changes", exact: true }).click();
		await expect(
			page.getByRole("tab", { name: "Changes", selected: true }),
		).toBeVisible();
		await size(559, false, false, 520);
		await page.mouse.move(220, 230);
		await page.mouse.wheel(0, -650);
		await expect(input).toBeInViewport();
		await expect(input).toHaveValue("Keep this draft");
		await button("Open workspace").click();
		await expect(input).not.toBeInViewport();
		await size(441, false, false, 420);
		await expect(page.locator("[data-stacked-toolbar]")).toHaveCount(0);
		await size(440, false, false, 420);
		await expect(page.locator("[data-stacked-toolbar]")).toHaveCount(1);
		await size(400, false, false, 320);
		await expect(workspacePanel(page)).toHaveCSS("width", "400px");
		await size(560, false, true, 520);
		await size(841, true, true);
		await expect(input).toHaveValue("Keep this draft");
		// A remounted divider must still know which panel its keys control.
		await size(1200, true, true);
		const divider = page.getByRole("separator", {
			name: "Resize Session List",
		});
		const sidebar = page.locator('[data-layout-panel="sessions"]');
		await expect(divider).toHaveAttribute("aria-controls", "sessions-panel");
		await expect(divider).toHaveAttribute("aria-valuenow", /\d/);
		await divider.press("ArrowRight");
		await expect(sidebar).toHaveCSS("width", "300px");
		await size(900, false, true);
		await size(901, true, true);
		await expect(sidebar).toHaveCSS("width", "300px");
		await button("Hide sessions").click();
		await size(700, false, true);
		await size(1200, false, true);
		await button("Hide workspace").click();
		await expect(input).toHaveValue("Keep this draft");
	});

	test("desktop changes align, find, attach and adapt to a narrow review", async ({
		page,
	}) => {
		const { input } = await openDesktopProject(page, async (path) => {
			const git = (...args: string[]) => fixtureGit(path, ...args);
			git("init", "--quiet");
			const unchanged = "Unchanged\n".repeat(12);
			const file = join(path, "weather.txt");
			await writeFile(file, unchanged + "wind 15\n");
			await writeFile(join(path, "unit.txt"), "mph\n");
			git("add", "weather.txt", "unit.txt");
			git("commit", "-qm", "Weather");
			await writeFile(file, unchanged + "wind 10\n");
			await writeFile(join(path, "unit.txt"), "   mph\n");
		});
		const button = (name: string) =>
			page.getByRole("button", { name, exact: true });
		await input.fill("Check the forecast");
		await button("Open workspace").click();
		await button("Changes").click();
		const weather = page.locator('[data-code-rows="weather.txt"]');
		await expect(weather).toBeVisible();
		await input.focus();
		await page.keyboard.press("Meta+f");
		const find = page.getByRole("textbox", { name: "Find in changes" });
		await expect(find).toBeFocused();
		await find.press("Escape");
		await input.focus();
		await page.keyboard.press("Meta+Shift+y");
		await expect(button("Hide change list")).toBeVisible();
		await page.keyboard.press("Meta+Shift+y");
		await expect(button("Show change list")).toBeVisible();
		await button("More actions").click();
		await page.getByRole("menuitemcheckbox", { name: "Side by side" }).click();
		await page
			.getByRole("menuitemcheckbox", { name: "Hide whitespace changes" })
			.click();
		await page.getByRole("menuitem", { name: "Find in changes" }).click();
		await expect(page.getByText("Only whitespace changes")).toBeVisible();
		await expect(find).toBeFocused();
		await find.fill("wind");
		await expect(
			weather.locator("[data-diff-side=left] mark[data-current]"),
		).toHaveText("wind");
		await find.press("Enter");
		await expect(
			weather.locator("[data-diff-side=right] mark[data-current]"),
		).toHaveText("wind");
		await find.press("Escape");
		await button("More actions for weather.txt").click();
		await page.getByRole("menuitem", { name: "Show whole file" }).click();
		await expect(weather.locator("[data-split-row]")).toHaveCount(13);
		await expect(button("Stage changes in weather.txt")).toBeVisible();
		await page.setViewportSize({ width: 560, height: 520 });
		await expect(weather.locator("[data-diff-side]")).toHaveCount(0);
		await expect(weather.locator("[data-code-row]")).toHaveCount(14);
		await input.focus();
		await page.keyboard.press("Meta+Shift+y");
		await expect(
			page.locator('[data-change-content][aria-current="true"]'),
		).toBeFocused();
		await page.keyboard.press("Escape");
		await expect(button("Show change list")).toBeFocused();
		await button("Show change list").click();
		await expect(
			page.getByRole("complementary", { name: "Changed files" }),
		).toBeVisible();
		await button("weather.txt").click();
		await expect(button("Dismiss change list")).toBeHidden();
		await page.setViewportSize({ width: 1280, height: 800 });
		await expect(weather.locator("[data-diff-side]")).toHaveCount(26);
		await expect(button("Open weather.txt in Files")).toBeVisible();
		await button("More actions for weather.txt").click();
		await page.getByRole("menuitem", { name: "Attach as context" }).click();
		await expect(input).toHaveValue("Check the forecast");
		await expect(
			page
				.locator("[data-composer-surface]")
				.getByText("weather.txt", { exact: true }),
		).toBeVisible();
	});

	test("desktop sidebar keeps New and Search while workspace tools stay accessible", async ({
		page,
	}) => {
		await openDesktopProject(page);
		const sidebar = sessionsPanel(page);
		const shortcuts = sidebar.getByRole("group", { name: "Session shortcuts" });
		await expect(shortcuts.getByRole("button")).toHaveText(["New", "Search"]);
		await openView(page, "Background tasks");
		const tasks = page.getByRole("tab", { name: "Background tasks" });
		await expect(tasks).toHaveAttribute("aria-selected", "true");

		await page
			.getByRole("button", { name: "Add context", exact: true })
			.click();
		await page.getByRole("menuitem", { name: "Integrations" }).click();
		await expect(
			page.getByRole("heading", { name: "MCP servers" }),
		).toBeVisible();
		await page.getByRole("button", { name: "Close settings" }).click();

		await sidebar.getByRole("button", { name: "Search sessions" }).click();
		await page.getByRole("tab", { name: "Actions" }).click();
		await page.getByRole("combobox", { name: "Search" }).fill("Open Design");
		await page.getByRole("option", { name: /Open Design/ }).click();
		await expect(
			page.getByRole("button", { name: "Slides", exact: true }),
		).toBeVisible();
		const views = await openWorkspaceMenuViews(page);
		await views.getByRole("menuitem", { name: "Background tasks" }).click();
		await expect(tasks).toHaveAttribute("aria-selected", "true");
	});

	test("project folder references keep the draft in a clean composer", async ({
		page,
	}) => {
		const { path, input } = await openDesktopProject(page);
		const button = (name: string) =>
			page.getByRole("button", { name, exact: true });
		await expect(button("Hide sessions")).toBeVisible();
		await expect(
			page.getByRole("group", { name: "Start a session" }),
		).toHaveCount(0);
		await expect(button("Project instructions")).toHaveCount(0);
		await mkdir(join(path, "sketches"));
		await input.fill("Review the layout");
		await button("Add context").click();
		await expect(
			page.getByRole("menuitem", { name: "Project instructions" }),
		).toHaveCount(0);
		await page.getByRole("menuitem", { name: "Permission mode" }).hover();
		await expect(
			page.getByRole("menu", { name: "Permission mode" }),
		).toBeVisible();
		await page.getByRole("menuitem", { name: "Add project folder" }).click();
		await page.getByRole("menuitem", { name: "sketches" }).click();
		await page.getByRole("menuitem", { name: "Attach this folder" }).click();
		await expect(input).toHaveValue("Review the layout");
		await expect(page.getByText("sketches", { exact: true })).toBeVisible();
	});

	test("session actions, prompt reuse and a fork from a reply", async ({
		page,
	}) => {
		const { input } = await openDesktopProject(page);
		const button = (name: string) =>
			page.getByRole("button", { name, exact: true });
		await input.fill("desktop forecast review");
		await input.press("Enter");
		await expect(page.locator("main")).toContainText(
			"The heron flies at dawn.",
		);
		await button("Session actions").click();
		await page.getByRole("menuitem", { name: "Rename session" }).click();
		await page.getByLabel("Session name").fill("Heron watching");
		await button("Rename").click();
		await expect(page.locator("[data-session-title]")).toHaveText(
			"Heron watching",
		);
		await button("Session actions").click();
		const menu = page.getByRole("menu", { name: "Actions for Heron watching" });
		await expect(
			menu.getByRole("menuitem", { name: "Delete", exact: true }),
		).toBeVisible();
		await expect(
			menu.getByRole("menuitem", { name: /pin session|copy session id/i }),
		).toHaveCount(0);
		await page.keyboard.press("Escape");
		await sessionsPanel(page)
			.getByText("Heron watching", { exact: true })
			.click({ button: "right" });
		await expect(
			menu.getByRole("menuitem", { name: "Delete", exact: true }),
		).toBeVisible();
		await expect(
			menu.getByRole("menuitem", { name: /pin session|copy session id/i }),
		).toHaveCount(0);
		await page.keyboard.press("Escape");
		await input.fill("What about today?");
		await page.locator(".chat-user-message").hover();
		await button("Reuse prompt in composer").click();
		await expect(input).toHaveValue(
			/What about today\?[\s\S]+desktop forecast review/,
		);
		await input.fill("");
		await button("Quote reply in composer").click();
		await expect(input).toHaveValue(/> The heron flies at dawn\./);
		const actions = page.getByRole("group", { name: "Reply actions" });
		await expect(actions.getByRole("button")).toHaveCount(3);
		await expect(button("Copy reply")).toBeVisible();
		await page.setViewportSize({ width: 400, height: 320 });
		await expect(actions).toBeInViewport();
		await page.setViewportSize({ width: 1280, height: 800 });
		await page.reload();
		await expect(button("Fork from here")).toBeVisible();
		await expect(button("Session chapters")).toHaveCount(0);
		await input.fill("chat context question");
		await input.press("Enter");
		await expect(button("Fork from here")).toHaveCount(2);
		await button("Fork from here").first().click();
		await expect(page.locator("[data-session-title]")).toContainText("Fork");
		await expect(page.locator(".chat-user-message:visible")).toHaveCount(1);
		await button("Session actions").click();
		await expect(
			page.getByRole("menuitem", { name: "Delete", exact: true }),
		).toBeVisible();
		await expect(
			page.getByRole("menuitem", { name: /copy fork id/i }),
		).toHaveCount(0);
	});

	test("the canvas inspector still drafts a design system request", async ({
		page,
	}) => {
		const { input, path } = await openDesktopProject(page);
		const button = (name: string) =>
			page.getByRole("button", { name, exact: true });
		await openView(page, "Design");
		await button("Desktop").click();
		const composer = page.locator("[data-chat-composer]");
		await expect(composer.getByText("designs/untitled")).toBeVisible();
		await input.fill("Keep the existing brand colors.");
		await button("Controls and properties").click();
		await button("Create from this project").click();
		await expect(input).toHaveValue(
			"Keep the existing brand colors.\nCreate a design system from this project.",
		);
		await expect(composer.getByText("designs/design-system")).toBeVisible();
		await expect(composer.getByText("designs/untitled")).toHaveCount(0);
		expect(await readdir(path)).not.toContain("DESIGN.md");
	});

	test("slide editing, navigation, presenter and a downloadable deck without notes", async ({
		page,
	}) => {
		const { path } = await openDesktopProject(page);
		const button = (name: string) =>
			page.getByRole("button", { name, exact: true });
		const view = async (name: string) => {
			await button("View").click();
			await page.getByRole("menuitemcheckbox", { name }).click();
		};
		await openView(page, "Design");
		await expect(button("Refresh designs")).toBeEnabled();
		await expect(button("Create a design system")).toHaveCount(0);
		await expect(
			page.getByRole("heading", { name: "In this project" }),
		).toHaveCount(0);
		await button("Slides").click();
		await expect(button("Widescreen")).toHaveText("Widescreen");
		await expect(button("Classic")).toHaveText("Classic");
		await button("Widescreen").click();
		const first = page.locator('[data-artboard="01-slide"]');
		const second = page.locator('[data-artboard="02-slide"]');
		await expect(first).toBeVisible();
		const heading = first
			.locator("iframe")
			.last()
			.contentFrame()
			.getByRole("heading");
		await expect(heading).toBeVisible();
		const headingBox = (await heading.boundingBox())!;
		await page.mouse.click(
			headingBox.x + headingBox.width / 2,
			headingBox.y + headingBox.height / 2,
		);
		await expect(button("Edit text")).toBeVisible();
		await page.setViewportSize({ width: 560, height: 520 });
		await expect(button("Edit text")).toBeInViewport({ ratio: 1 });
		await expect(button("Align right")).toBeInViewport({ ratio: 1 });
		await expect(button("Export")).toBeInViewport({ ratio: 1 });
		await page.keyboard.press("Escape");
		await page.setViewportSize({ width: 1405, height: 850 });
		await button("Add slide").click();
		await expect(second).toBeVisible();
		await expect(first).toHaveCount(0);
		await view("Speaker notes");
		const speaker = page.getByRole("textbox", { name: "Speaker notes" });
		const note = 'Ask about "cirrus" & rain.';
		await speaker.fill(note);
		await button("Previous slide").click();
		await expect(speaker).toHaveValue("");
		await button("Next slide").click();
		await expect(speaker).toHaveValue(note);
		await button("Save notes").click();
		await expect(button("Save notes")).toHaveCount(0);
		const file = join(path, "designs", "slides", "02-slide.html");
		expect(await readFile(file, "utf8")).toContain("speaker-notes");
		await button("Close speaker notes").click();
		await button("Show slide thumbnails").hover();
		const thumbnails = page.getByRole("navigation", {
			name: "Slide thumbnails",
		});
		await thumbnails.getByRole("button", { name: "Slide 1, Slide 1" }).click();
		await expect(first).toBeVisible();
		await view("Slide thumbnails");
		await expect(thumbnails.getByRole("button")).toHaveCount(2);
		await button("View").click();
		await page.getByRole("menuitemradio", { name: "Grid" }).click();
		await expect(first).toBeVisible();
		await expect(second).toBeVisible();
		await thumbnails.getByRole("button", { name: "Slide 2, Slide 2" }).click();
		await view("Slide thumbnails");
		await button("Shapes").click();
		await page.getByRole("menuitemradio", { name: "Ellipse" }).click();
		const surface = second.locator("[data-design-surface]");
		const box = (await surface.boundingBox())!;
		await page.mouse.move(box.x + box.width * 0.65, box.y + box.height * 0.26);
		await page.mouse.down();
		await page.mouse.move(box.x + box.width * 0.91, box.y + box.height * 0.74, {
			steps: 12,
		});
		await page.mouse.up();
		await expect
			.poll(() => readFile(file, "utf8"))
			.toContain("border-radius: 50%");
		await button("Insert table").click();
		await expect.poll(() => readFile(file, "utf8")).toContain("<table");
		await button("Presentation options").click();
		await page.getByRole("menuitemcheckbox", { name: "Speaker notes" }).click();
		await button("Present").click();
		await expect(
			page.getByRole("complementary", { name: "Speaker notes" }),
		).toHaveText(note);
		await button("Speaker notes").click();
		await expect(
			page.getByRole("complementary", { name: "Speaker notes" }),
		).toHaveCount(0);
		await page.keyboard.press("Home");
		await expect(page.getByText("1 / 2", { exact: true })).toBeVisible();
		await page.keyboard.press("Escape");
		await button("Export").click();
		const pending = page.waitForEvent("download");
		await page.getByRole("menuitem", { name: /Download slide deck/ }).click();
		const deck = await pending;
		expect(deck.suggestedFilename()).toBe("slides.html");
		const html = await readFile((await deck.path())!, "utf8");
		expect(html).not.toContain("cirrus");
		const viewer = await page.context().newPage();
		await viewer.setContent(html);
		await expect(viewer.locator("iframe[aria-current]")).toHaveCount(1);
		await expect(viewer.locator("#position")).toHaveText("1 / 2");
		await viewer.keyboard.press("ArrowRight");
		await expect(viewer.locator("#position")).toHaveText("2 / 2");
		await viewer.close();
	});

	test("audience window follows the presenter without opening a project or exposing notes", async ({
		page,
	}) => {
		await openDesktopProject(page);
		const button = (name: string) =>
			page.getByRole("button", { name, exact: true });
		const views = await openWorkspaceMenuViews(page);
		await views.getByRole("menuitem", { name: "Design", exact: true }).click();
		await button("Slides").click();
		await button("Widescreen").click();
		await button("Add slide").click();
		await expect(page.locator('[data-artboard="02-slide"]')).toBeVisible();
		await button("View").click();
		await page.getByRole("menuitemcheckbox", { name: "Speaker notes" }).click();
		await page
			.getByRole("textbox", { name: "Speaker notes" })
			.fill("Private introduction");
		await button("Save notes").click();
		await expect(button("Save notes")).toHaveCount(0);
		await button("Close speaker notes").click();
		const audience = await page.context().newPage();
		let opened = false;
		audience.on("request", (request) => {
			if (request.url().includes("/app/workspaces")) opened = true;
		});
		await audience.addInitScript(() =>
			Object.defineProperty(window, "shell", { value: { platform: "macos" } }),
		);
		await page.route("**/app/window?presentation=*", async (route) => {
			const url = new URL(route.request().url());
			url.pathname = "/";
			url.searchParams.set("window", "2");
			await route.fulfill({ status: 204 });
			await audience.goto(url.toString());
		});
		await button("Presentation options").click();
		await page.getByRole("menuitemcheckbox", { name: "Speaker notes" }).click();
		await button("Presentation options").click();
		await page.getByRole("menuitem", { name: "New window" }).click();
		const notes = page.getByRole("complementary", { name: "Speaker notes" });
		await expect(notes).toHaveText("Private introduction");
		const screen = audience.locator('iframe[title="Audience slide"]');
		await expect(screen).toBeVisible();
		await expect(screen).not.toHaveAttribute(
			"srcdoc",
			/Private introduction|speaker-notes/,
		);
		const previous = await screen.getAttribute("srcdoc");
		await audience.keyboard.press("Home");
		await expect(page.getByText("1 / 2", { exact: true })).toBeVisible();
		await expect.poll(() => screen.getAttribute("srcdoc")).not.toBe(previous);
		await button("Next slide").click();
		await expect(notes).toHaveText("Private introduction");
		await expect(screen).toHaveAttribute("srcdoc", previous!);
		expect(opened).toBe(false);
		await page.keyboard.press("Escape");
		await expect(audience.getByText("Presentation ended")).toBeVisible();
		await audience.close();
	});

	for (const colorScheme of ["dark", "light"] as const) {
		test(`the ${colorScheme} startup background matches the session before the host is ready`, async ({
			page,
		}) => {
			await page.emulateMedia({ colorScheme });
			const color =
				colorScheme === "dark" ? "rgb(25, 25, 25)" : "rgb(255, 255, 255)";
			const gate = Promise.withResolvers<void>();
			await page.route("**/app/workspaces/new", async (route) => {
				await gate.promise;
				await route.fulfill({ json: { path: workspacePath(".") } });
			});
			try {
				await page.goto("/");
				await expect(page.locator("main")).toHaveCount(0);
				await expect(page.locator("html")).toHaveCSS("background-color", color);
				await expect(page.locator("body")).toHaveCSS("background-color", color);
			} finally {
				gate.resolve();
			}
			await expect(page.locator("main")).toHaveCSS("background-color", color);
		});
	}

	test("a new window opens the composer directly and reloads the same session folder", async ({
		page,
	}) => {
		const original = await realpath(workspacePath("."));
		const other = await realpath(process.env.E2E_OTHER_PROJECT ?? "");
		let opened = 0;
		await page.route("**/app/workspaces/new", (route) => {
			expect(route.request().method()).toBe("POST");
			opened++;
			return route.fulfill({ json: { path: original } });
		});
		await page.route(/\/api\/workspace\?project=/, async (route) => {
			if (
				new URL(route.request().url()).searchParams.get("project") !== original
			)
				return route.continue();
			const scope = await (await route.fetch()).json();
			await route.fulfill({
				json: { ...scope, sessionFolder: true, name: "Session files" },
			});
		});
		let recent = ["/old/folder", other];
		await page.route("**/app/workspaces", (route) =>
			route.fulfill({ json: recent }),
		);
		await page.route("**/app/workspaces/remove", (route) => {
			const { path } = route.request().postDataJSON();
			recent = recent.filter((dir) => dir !== path);
			return route.fulfill({ json: recent });
		});
		await page.route("**/app/folder", (route) =>
			route.fulfill({ json: { path: "" } }),
		);
		await page.route("**/app/workspaces/open", (route) =>
			route.fulfill({ status: 204 }),
		);

		await page.goto("/?window=2");
		const picker = page.getByRole("button", {
			name: "Open a folder",
			exact: true,
		});
		await expect(picker).toBeVisible();
		await expect(
			page.getByRole("group", { name: "Start a session" }),
		).toHaveCount(0);
		await expect(page.getByPlaceholder("Message Wingman…")).toBeVisible();
		await expect(
			page.getByText(/Files are saved with this session/),
		).toHaveCount(0);
		expect(new URL(page.url()).searchParams.get("project")).toBe(original);
		const greeting = page.getByRole("heading", {
			name: "What’s up next?",
		});
		const position = await greeting.boundingBox();
		await page.reload();
		await expect(picker).toBeVisible();
		expect(opened).toBe(1);
		expect(
			await page.evaluate(() => sessionStorage.getItem("wingman.window")),
		).toBe("2");
		await picker.click();
		const menu = page.getByRole("menu", { name: "Chat folder" });
		await expect(
			menu.getByText(/Files are saved with this session/),
		).toBeVisible();
		await menu
			.getByRole("menuitem", { name: "Remove folder from recent folders" })
			.click();
		await expect(
			menu.getByRole("menuitemradio", { name: "folder", exact: true }),
		).toHaveCount(0);
		await menu.getByRole("menuitem", { name: "Open folder…" }).click();
		await expect(picker).toBeVisible();
		expect(new URL(page.url()).searchParams.get("project")).toBe(original);

		await picker.click();
		const open = page.waitForRequest("**/app/workspaces/open");
		await menu.getByRole("menuitemradio", { name: "fleet-other" }).click();
		expect((await open).postDataJSON()).toEqual({ path: other });
		const folder = page.getByRole("button", { name: "Folder: fleet-other" });
		await expect(folder).toBeVisible();
		expect(new URL(page.url()).searchParams.get("project")).toBe(other);
		expect(await greeting.boundingBox()).toEqual(position);
		expect(opened).toBe(1);

		await folder.click();
		await menu.getByRole("menuitem", { name: "Start from scratch" }).click();
		await expect(picker).toBeVisible();
		expect(opened).toBe(2);
	});

	test("session files follow the conversation across windows and are removed on deletion", async ({
		page,
	}) => {
		const folders: string[] = JSON.parse(process.env.E2E_SESSION_FOLDERS!);
		let opened = 0;
		await page.route("**/app/workspaces/new", (route) =>
			route.fulfill({ json: { path: folders[opened++] } }),
		);
		const input = await composer(page);
		const file = join(folders[0], "saved-with-session.txt");
		await input.fill("create saved-with-session.txt");
		await input.press("Enter");
		const result = page.getByText("Created the requested file", {
			exact: true,
		});
		await expect(result).toBeVisible();
		await expect(
			page.getByRole("button", { name: /Changed 1 file.*\+1/ }),
		).toBeVisible();
		await expect(
			page.getByRole("button", { name: "Browse files in Session files" }),
		).toBeVisible();
		await page.evaluate(() => {
			window.dispatchEvent(
				new CustomEvent("shell:command", { detail: "new-session" }),
			);
		});
		await expect
			.poll(() => new URL(page.url()).searchParams.get("project"))
			.toBe(folders[1]);
		await expect(
			page.getByRole("button", { name: "Open a folder", exact: true }),
		).toBeVisible();
		await openSessions(page);
		const row = sessionsPanel(page)
			.locator("[data-session-id]")
			.filter({
				hasText: /saved-with-session|Created the requested file/i,
			});
		await expect(row).toHaveCount(1);
		await row.click();
		await expect(result).toBeVisible();
		expect(new URL(page.url()).searchParams.get("project")).toBe(
			pathToFileURL(folders[0]).href,
		);
		await page.getByRole("button", { name: /Changed 1 file.*\+1/ }).click();
		await expect(
			page
				.getByRole("region", { name: "Turn changes" })
				.locator('[data-diff-line="add"]'),
		).toContainText("created by the browser e2e test");
		await page
			.getByRole("button", { name: "Browse files in Session files" })
			.click();
		await expect(
			page.getByRole("treeitem", { name: "saved-with-session.txt" }),
		).toBeVisible();
		expect(await readFile(file, "utf8")).toBe(
			"created by the browser e2e test\n",
		);
		await openSessions(page);
		await row.click({ button: "right" });
		await page.getByRole("menuitem", { name: "Delete", exact: true }).click();
		const dialog = page.getByRole("dialog", { name: "Delete session?" });
		await expect(dialog).toContainText(
			"session files will be permanently deleted",
		);
		await dialog.getByRole("button", { name: "Delete", exact: true }).click();
		await expect
			.poll(() => new URL(page.url()).searchParams.get("project"))
			.toBe(folders[2]);
		await expect(
			page.getByRole("button", { name: "Open a folder", exact: true }),
		).toBeVisible();
		await expect(realpath(folders[0])).rejects.toMatchObject({
			code: "ENOENT",
		});
		await expect(realpath(folders[1])).resolves.toBe(folders[1]);
		await openSessions(page);
		await expect(row).toHaveCount(0);
		expect(opened).toBe(3);
	});

	test("a failed desktop launch can be retried", async ({ page }) => {
		const path = await realpath(workspacePath("."));
		let attempts = 0;
		await page.route("**/app/workspaces/new", (route) =>
			++attempts === 1
				? route.fulfill({ status: 500, body: "Host did not start" })
				: route.fulfill({ json: { path } }),
		);
		await page.goto("/");
		await expect(page.getByRole("alert")).toContainText("Host did not start");
		await page.getByRole("button", { name: "Try again" }).click();
		await expect(page.getByPlaceholder("Message Wingman…")).toBeVisible();
		expect(attempts).toBe(2);
	});

	test("the composer keeps an existing chat in its folder", async ({
		page,
	}) => {
		await mockSavedSessions(
			page,
			[
				{
					id: "folder-locked",
					title: "Folder locked",
					updated_at: new Date().toISOString(),
				},
			],
			[],
			"wingman",
			[{ id: "prompt", type: "user", content: "Stay in this project" }],
		);
		await page.goto("/wingman/folder-locked");
		await expect(
			page.getByText("Stay in this project", { exact: true }),
		).toBeVisible();
		await expect(
			page.getByRole("button", { name: /^Folder:|^Open a folder$/ }),
		).toHaveCount(0);
		await page.getByRole("button", { name: /^Workspace folder: / }).click();
		await page.getByRole("menuitem", { name: "Browse files" }).click();
		await expect(
			page.getByRole("tree", { name: "Workspace files" }),
		).toBeVisible();
	});
});

test("switching agents keeps the empty composer centered while the agent starts", async ({
	page,
}) => {
	const backend = await mockACPBackend(page);
	const gate = Promise.withResolvers<void>();
	backend.beforeCreate = () => gate.promise;
	try {
		const input = await composer(page);
		await input.fill("Keep this draft");
		const greeting = page.getByRole("heading", {
			name: "WINGMAN",
		});
		const top = (await input.boundingBox())!.y;
		const wingman = page.getByRole("button", { name: "Harness: Wingman" });
		await expect(wingman).toHaveText("Agent");
		const folder = page.locator(".composer-project");
		const folderBox = await folder.boundingBox();
		await wingman.click();
		await page
			.getByRole("menuitemradio", { name: "Codex", exact: true })
			.click();
		const current = page.getByRole("button", { name: "Harness: Codex" });
		await expect(current).toHaveAttribute("aria-busy", "true");
		await expect(current).toHaveText("Agent");
		expect(await folder.boundingBox()).toEqual(folderBox);
		await expect(current.locator(".animate-spin")).toBeVisible();
		await expect(greeting).toBeVisible();
		const codex = page.getByPlaceholder("Message Codex…");
		await expect(codex).toHaveValue("Keep this draft");
		expect((await codex.boundingBox())!.y).toBe(top);
		gate.resolve();
		await expect(page.getByTitle("codex-test · default")).toBeVisible();
		await expect(current.locator(".animate-spin")).toHaveCount(0);
		expect((await codex.boundingBox())!.y).toBe(top);
	} finally {
		gate.resolve();
	}
});

test("new ACP chats load mode and model before the first message", async ({
	page,
}) => {
	const backend = await mockACPBackend(page);
	await composer(page);
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	await palette.getByRole("combobox", { name: "Search" }).fill("new chat");
	await palette
		.getByRole("option", { name: "New session (Codex)", exact: true })
		.click();
	const input = page
		.getByPlaceholder("Message Codex…")
		.filter({ visible: true });
	await expect(input).toBeVisible();
	await expect(
		page.getByTitle(/Mode: Agent/).filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle("codex-test · default").filter({ visible: true }),
	).toBeVisible();
	await expect(input).toHaveValue("");
	expect(backend.creations).toHaveLength(1);
	expect(backend.commands).toEqual([]);

	await page
		.getByTitle(/Mode: Agent/)
		.filter({ visible: true })
		.click();
	await page.getByRole("menuitemradio", { name: "Plan", exact: true }).click();
	await expect(
		page.getByTitle(/Mode: Plan/).filter({ visible: true }),
	).toBeVisible();
	await page
		.getByTitle("codex-test · default")
		.filter({ visible: true })
		.click();
	await page.getByRole("option", { name: "Other model", exact: true }).click();
	await expect(
		page.getByTitle("codex-other · default").filter({ visible: true }),
	).toBeVisible();
	await input.fill("First message");
	await input.press("Enter");
	await expect
		.poll(() => backend.commands.filter((command) => command.type === "send"))
		.toHaveLength(1);
	expect(backend.creations).toHaveLength(1);
});

for (const action of [
	"keep composing",
	"open a file",
	"switch session",
	"send early",
] as const) {
	test(`ACP chat initialization handles ${action}`, async ({ page }) => {
		const backend = await mockACPBackend(page);
		let release!: () => void;
		const gate = new Promise<void>((resolve) => {
			release = resolve;
		});
		let started = false;
		backend.beforeCreate = async () => {
			started = true;
			await gate;
		};
		try {
			await page.goto("/codex");
			const input = page
				.getByPlaceholder("Message Codex…")
				.filter({ visible: true });
			await expect(input).toBeVisible();
			await expect.poll(() => started).toBe(true);
			await input.fill("Keep this while Codex starts");
			await input.evaluate((element) =>
				element.setAttribute("data-original-composer", "true"),
			);
			if (action === "send early") {
				await input.press("Enter");
			} else if (action !== "keep composing") {
				await openFiles(page);
				await page.getByRole("treeitem", { name: /editable\.txt/ }).click();
				if (action === "switch session") {
					await page.keyboard.press("Control+k");
					await page
						.getByRole("option", { name: "New session (Wingman)", exact: true })
						.click();
				}
			}
			release();
			await expect.poll(() => backend.creations.length).toBe(1);
			if (action === "send early") {
				await expect
					.poll(() =>
						backend.commands.filter((command) => command.type === "send"),
					)
					.toHaveLength(1);
				await expect(input).toHaveValue("");
				await expect(
					page.getByTitle("codex-test · default").filter({ visible: true }),
				).toBeVisible();
			} else if (action === "keep composing") {
				await expect(
					page.getByTitle("codex-test · default").filter({ visible: true }),
				).toBeVisible();
				await expect(page).toHaveURL(/\/codex\/.+/);
				await expect(input).toHaveAttribute("data-original-composer", "true");
				await expect(input).toHaveValue("Keep this while Codex starts");
				expect(backend.commands).toEqual([]);
			} else {
				await expect(
					page.getByRole("tab", { name: /^editable\.txt/ }),
				).toHaveAttribute("aria-selected", "true");
				if (action === "switch session") {
					await expect(page.getByPlaceholder("Message Wingman…")).toBeVisible();
					await expect(page).toHaveURL(/\/wingman$/);
					await page.keyboard.press("Control+k");
					await page
						.getByRole("option", {
							name: /Recover draft: Keep this while Codex starts/,
						})
						.click();
				}
				await expect(page.getByTitle("codex-test · default")).toBeVisible();
				await expect(input).toHaveValue("Keep this while Codex starts");
				expect(backend.commands).toEqual([]);
			}
			expect(backend.creations).toHaveLength(1);
		} finally {
			release();
		}
	});
}

test("session drafts keep their own content and settings across switches", async ({
	page,
}) => {
	const fixture = await ahpFixture(page);
	fixture.sessionConfig.set("wingman", {
		schema: {
			type: "object",
			properties: {
				model: {
					type: "string",
					enum: ["first", "second"],
					enumLabels: ["First model", "Second model"],
				},
				effort: { type: "string", enum: ["default"] },
				mode: {
					type: "string",
					enum: ["agent", "plan"],
					enumLabels: ["Agent", "Plan"],
				},
			},
		},
		values: { model: "first", effort: "default", mode: "agent" },
	});
	const input = await composer(page);
	await input.fill("First unsent draft");
	await page.locator('input[type="file"][accept="image/*"]').setInputFiles({
		name: "context.gif",
		mimeType: "image/gif",
		buffer: Buffer.from(
			"R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==",
			"base64",
		),
	});
	await expect(
		page.getByTitle("context.gif").filter({ visible: true }),
	).toBeVisible();
	await page
		.getByTitle(/Mode: Agent/)
		.filter({ visible: true })
		.click();
	await page.getByRole("menuitemradio", { name: "Plan", exact: true }).click();
	await page.getByTitle("first · default").filter({ visible: true }).click();
	await page.getByRole("option", { name: "Second model", exact: true }).click();
	await page.keyboard.press("Escape");
	await openNewChat(page);
	await expect(input).toHaveValue("");
	await expect(
		page.getByTitle(/Mode: Agent/).filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle("first · default").filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle("context.gif").filter({ visible: true }),
	).toHaveCount(0);
	await input.fill("Second unsent draft");
	await openSessions(page);
	await page.getByRole("button", { name: "First unsent draft" }).click();
	await expect(input).toHaveValue("First unsent draft");
	await expect(
		page.getByTitle(/Mode: Plan/).filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle("second · auto").filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle("context.gif").filter({ visible: true }),
	).toBeVisible();
	await openFiles(page);
	await page.getByRole("treeitem", { name: /editable\.txt/ }).click();
	for (const action of ["Switch to First model", "Switch to Agent mode"]) {
		await page.keyboard.press("Control+k");
		const palette = page.getByRole("dialog", { name: "Search" });
		await palette.getByRole("combobox", { name: "Search" }).fill(action);
		await palette.getByRole("option", { name: action, exact: true }).click();
	}
	await expect(
		page.getByTitle(/Mode: Agent/).filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle("first · auto").filter({ visible: true }),
	).toBeVisible();
	await expect(input).toHaveValue("First unsent draft");
	await page.getByRole("button", { name: "Second unsent draft" }).click();
	await expect(input).toHaveValue("Second unsent draft");
});

test("ACP chat delivery preserves newer edits and stays pending across fullscreen changes", async ({
	page,
}) => {
	const backend = await mockACPBackend(page);
	const receipt = Promise.withResolvers<void>();
	let attempts = 0;
	backend.beforeCommand = async (command) => {
		if (command.type === "send") {
			attempts++;
			await receipt.promise;
		}
	};
	try {
		await page.goto("/codex");
		await expect(
			page.getByTitle("codex-test · default").filter({ visible: true }),
		).toBeVisible();
		const input = page
			.getByPlaceholder("Message Codex…")
			.filter({ visible: true });
		await input.fill("First message");
		await input.press("Enter");
		await expect.poll(() => attempts).toBe(1);
		await input.fill("A newer draft");
		await openFiles(page);
		await page.getByRole("treeitem", { name: /editable\.txt/ }).click();
		await page.getByRole("button", { name: "Enter fullscreen" }).click();
		await expect(input).toBeHidden();
		await page.getByRole("button", { name: "Exit fullscreen" }).click();
		await expect(input).toHaveValue("A newer draft");
		await expect(
			page.getByTitle("Send (Enter)", { exact: true }),
		).toBeDisabled();
		await input.press("Enter");
		receipt.resolve();
		await expect(
			page.getByTitle("Send (Enter)", { exact: true }),
		).toBeEnabled();
		await expect(input).toHaveValue("A newer draft");
		expect(attempts).toBe(1);
		await input.press("Enter");
		await expect(input).toHaveValue("");
		expect(
			backend.commands
				.filter((command) => command.type === "send")
				.map((command) => command.text),
		).toEqual(["First message", "A newer draft"]);
	} finally {
		receipt.resolve();
	}
});

test("a sign-in opens the session that a signed-out agent refused", async ({
	page,
}) => {
	let signedOut = true;
	await page.route("**/api/workspace/agents/login*", async (route) => {
		if (route.request().method() === "POST") signedOut = false;
		await route.fulfill({
			json: signedOut ? [{ id: "browser", name: "Browser" }] : [],
		});
	});
	const backend = await mockACPBackend(page);
	backend.beforeCreate = async () => {
		if (signedOut) throw new Error("Codex needs you to log in");
	};
	await page.goto("/codex");
	const signIn = page.getByRole("button", { name: "Sign in with Browser" });
	await expect(signIn).toBeVisible();
	await expect(page.getByText("Codex needs you to log in")).toHaveCount(0);
	expect(backend.creations).toHaveLength(0);
	await signIn.click();
	await expect.poll(() => backend.creations.length).toBe(1);
	await expect(signIn).toHaveCount(0);
	await expect(
		page.getByTitle("codex-test · default").filter({ visible: true }),
	).toBeVisible();
});

test("ACP chat initialization errors allow retrying the same session creation", async ({
	page,
}) => {
	const backend = await mockACPBackend(page);
	const attempts: { id: string }[] = [];
	backend.beforeCreate = async (params) => {
		attempts.push({ id: params.channel });
		if (attempts.length === 1) throw new Error("Codex startup failed");
	};
	await page.goto("/codex");
	await expect(
		page.getByText("Codex startup failed", { exact: false }),
	).toBeVisible();
	expect(attempts).toHaveLength(1);
	const input = page
		.getByPlaceholder("Message Codex…")
		.filter({ visible: true });
	await input.fill("Retry startup");
	await input.press("Enter");
	await expect
		.poll(() => backend.commands.filter((command) => command.type === "send"))
		.toHaveLength(1);
	await expect(
		page.getByTitle("codex-test · default").filter({ visible: true }),
	).toBeVisible();
	expect(attempts).toHaveLength(2);
	expect(attempts[0].id).toBe(attempts[1].id);
});

test("uses canonical product names for agents", async ({ page }) => {
	await mockACPBackend(page, "claude");
	const fixture = await ahpFixture(page);
	for (const id of ["claude", "codex", "copilot", "opencode", "pi"])
		fixture.agents.set(id, id);
	await composer(page);
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	await expect(palette).toBeVisible();
	await palette.getByRole("combobox", { name: "Search" }).fill("new chat");
	for (const name of ["Claude", "Codex", "Copilot", "OpenCode", "Pi"]) {
		await expect(
			palette.getByRole("option", {
				name: `New session (${name})`,
				exact: true,
			}),
		).toBeVisible();
	}
	await palette
		.getByRole("option", { name: "New session (Claude)", exact: true })
		.click();
	await expect(
		page.getByPlaceholder("Message Claude…").filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle(/Mode: Agent/).filter({ visible: true }),
	).toBeVisible();
	await expect(
		page.getByTitle("claude-test · default").filter({ visible: true }),
	).toBeVisible();
});

test("continuous changes load visible files and follow the diff across large staged and unstaged layers", async ({
	page,
}) => {
	const shared = "src/both.ts",
		last = "src/part-499.ts";
	const paths = [
		shared,
		...Array.from(
			{ length: 500 },
			(_, i) => `src/part-${String(i).padStart(3, "0")}.ts`,
		),
	];
	await page.route("**/api/workspace/git", (route) =>
		route.fulfill({
			json: {
				branch: "main",
				head: "1",
				ahead: 0,
				behind: 0,
				has_remote: false,
				files: paths.map((path) => ({
					path,
					index_status: path === shared ? "M" : "",
					worktree_status: path === shared ? "M" : "?",
					staged: path === shared,
					changed: true,
				})),
			},
		}),
	);
	const reads: string[] = [];
	const content = new Map<string, string>();
	const long = Array.from(
		{ length: 3000 },
		(_, i) => `export const line${i} = ${i};\n`,
	).join("");
	await mockResource(page, "subscribe", async (route) => {
		const channel = route.params.channel;
		if (!/^ahp-changeset:.*\/(un)?staged$/.test(channel))
			return route.continue();
		const staged = channel.endsWith("/staged");
		const files = (staged ? [shared] : paths).map((path, i) => {
			const id = pathToFileURL(join(process.env.E2E_WORKSPACE!, path)).href;
			const side = (text: string) => {
				const uri = "ahp-content:/virtual-" + content.size;
				content.set(uri, text);
				return { uri: id, content: { uri } };
			};
			return {
				id,
				edit: {
					before:
						i === 0 ? side(staged ? "original\n" : "in index\n") : undefined,
					after: side(
						i === 0
							? staged
								? "in index\n"
								: "working copy\n"
							: i === 1
								? long
								: `// ${path}\n`,
					),
					diff: { added: i === 1 ? 3000 : 1, removed: i === 0 ? 1 : 0 },
				},
			};
		});
		await route.fulfill({
			json: {
				snapshot: {
					resource: channel,
					fromSeq: 0,
					state: { status: "ready", files },
				},
			},
		});
	});
	await mockResource(page, "resourceRead", async (route) => {
		const uri = route.params.uri;
		if (!content.has(uri)) return route.continue();
		reads.push(uri);
		await route.fulfill({
			json: { data: content.get(uri), encoding: "utf-8" },
		});
	});
	await composer(page);
	await openView(page, "Changes");
	const viewer = page.locator("[data-virtual-compare-list]");
	const selector = page.locator("[data-change-list]");
	const current = viewer.locator("[data-active-file-header]");
	const selected = selector.locator(
		'[data-change-content][aria-current="true"]',
	);
	const side = (layer: string) =>
		viewer.locator(
			`section[data-index]:has([data-compare-file="${shared}"][data-layer="${layer}"])`,
		);
	await expect(side("staged").locator('[data-diff-line="add"]')).toContainText(
		"in index",
	);
	await expect(
		side("unstaged").locator('[data-diff-line="add"]'),
	).toContainText("working copy");
	await expect(current).toHaveAttribute("data-layer", "staged");
	await expect(selected).toHaveAttribute("title", shared);
	await selector
		.locator(
			`[data-change-row="${shared}"][data-layer="unstaged"] [data-change-content]`,
		)
		.click();
	await expect(current).toHaveAttribute("data-layer", "unstaged");
	await expect(selected.locator("..")).toHaveAttribute(
		"data-layer",
		"unstaged",
	);

	const large = "src/part-000.ts";
	const row = (path: string) =>
		selector.locator(`[data-change-row="${path}"] [data-change-content]`);
	await row(large).click();
	await expect(current).toHaveAttribute("data-compare-file", large);
	await expect(viewer.locator("[data-virtual-lines]")).toBeVisible();
	await viewer.evaluate((el) => (el.scrollTop += 30000));
	await expect(
		viewer.locator("[data-diff-line]").filter({ hasText: "line1505 =" }),
	).toBeInViewport();
	await expect(selected).toHaveAttribute("title", large);
	expect(await viewer.locator("[data-diff-line]").count()).toBeLessThan(200);
	expect(await selector.locator("[data-change-row]").count()).toBeLessThan(50);
	expect(reads.length).toBeLessThan(25);

	// Scroll normally across a file boundary without using the selector.
	await viewer.evaluate((el) => {
		const file = el
			.querySelector("[data-active-file-header]")!
			.closest("section")!;
		el.scrollTop = file.offsetTop + file.offsetHeight + 1;
	});
	await expect(selected).toHaveAttribute("title", "src/part-001.ts");
	await expect(current).toHaveAttribute("data-compare-file", "src/part-001.ts");
	await viewer.evaluate((el) => (el.scrollTop = el.scrollHeight));
	await expect(current).toHaveAttribute("data-compare-file", last);
	await expect(row(last)).toHaveAttribute("aria-current", "true");
	await expect(row(last)).toBeInViewport();
	await expect(
		viewer.locator("[data-diff-line]").filter({ hasText: "// " + last }),
	).toBeInViewport();
	await row(last).press("Home");
	const first = selector.locator(
		`[data-change-row="${shared}"][data-layer="staged"] [data-change-content]`,
	);
	await expect(first).toBeFocused();
	await page.keyboard.press("Enter");
	await expect(current).toHaveAttribute("data-layer", "staged");
	await first.press("End");
	await expect(row(last)).toBeFocused();
	await page.keyboard.press("Enter");
	await expect(current).toHaveAttribute("data-compare-file", last);
	await expect
		.poll(() =>
			viewer.evaluate((el) =>
				Math.abs(
					el.getBoundingClientRect().top -
						el
							.querySelector("[data-active-file-header]")!
							.getBoundingClientRect().top,
				),
			),
		)
		.toBeLessThanOrEqual(1);
	expect(reads.length).toBeLessThan(65);
	await page.setViewportSize({ width: 820, height: 690 });
	await expect(selector).toBeHidden();
	await page.getByRole("button", { name: "Show change list" }).click();
	await expect(row(last)).toBeInViewport();
	await expect(row(last)).toBeFocused();
	await page.keyboard.press("Escape");
	await expect(
		page.getByRole("button", { name: "Show change list" }),
	).toBeFocused();
	await page.keyboard.press("Enter");
	await row(last).click();
	await expect(selector).toBeHidden();
});

test("stages and unstages the whole list once and keeps the header flush while scrolling", async ({
	page,
}) => {
	const paths = Array.from(
		{ length: 81 },
		(_, index) => "src/file-" + index + ".ts",
	);
	let staged = true;
	const calls: unknown[] = [];
	await page.route("**/api/workspace/git", (route) =>
		route.fulfill({
			json: {
				branch: "main",
				head: "head1",
				ahead: 0,
				behind: 0,
				has_remote: true,
				files: paths.map((path) => ({
					path,
					index_status: staged ? "M" : "",
					worktree_status: staged ? "" : "M",
					staged,
					changed: !staged,
				})),
			},
		}),
	);
	await mockResource(page, "subscribe", async (route) => {
		const channel = route.params.channel;
		if (!/^ahp-changeset:.*\/(un)?staged$/.test(channel))
			return route.continue();
		const id = channel.endsWith("/staged") ? "unstage" : "stage";
		await route.fulfill({
			json: {
				snapshot: {
					resource: channel,
					fromSeq: 0,
					state: {
						status: "ready",
						files: paths.map((path) => {
							const id = pathToFileURL(
								join(process.env.E2E_WORKSPACE!, path),
							).href;
							return {
								id,
								edit: {
									after: { uri: id, content: { uri: "ahp-content:/empty" } },
								},
							};
						}),
						operations: [
							{
								id,
								label: id,
								scopes: ["changeset", "resource"],
								status: "idle",
							},
						],
					},
				},
			},
		});
	});
	await mockResource(page, "resourceRead", async (route) => {
		if (route.params.uri !== "ahp-content:/empty") return route.continue();
		await route.fulfill({ json: { data: "", encoding: "utf-8" } });
	});
	await mockResource(page, "invokeChangesetOperation", async (route) => {
		calls.push(route.params);
		staged = route.params.operationId === "stage";
		await route.fulfill({ json: {} });
	});
	await composer(page);
	await openView(page, "Changes");
	const list = page.locator("[data-change-list]");
	const header = list.locator("[data-change-header]");
	await expect(header).toContainText("Staged Changes");
	await expect(header).toContainText("81");
	await list.evaluate((el) => (el.scrollTop = 577));
	await expect
		.poll(async () => await list.evaluate((el) => el.scrollTop))
		.toBe(577);
	await expect
		.poll(
			async () =>
				(await header.boundingBox())!.y - (await list.boundingBox())!.y,
		)
		.toBe(0);
	await expect(header).toHaveCSS("background-color", /^rgb\(/);
	const message = page.getByRole("textbox", { name: "Commit message" });
	await message.fill("Keep this commit draft");
	await openView(page, "Files");
	await expect(list).toBeHidden();
	await openView(page, "Changes");
	await expect(message).toHaveValue("Keep this commit draft");
	await expect
		.poll(async () => await list.evaluate((el) => el.scrollTop))
		.toBe(577);
	await header.getByRole("button", { name: "Unstage all" }).click();
	await expect(header).toHaveText("Changes81");
	await header.getByRole("button", { name: "Stage all" }).click();
	await expect(header).toHaveText("Staged Changes81");
	expect(calls).toEqual([
		{ channel: expect.stringMatching(/\/staged$/), operationId: "unstage" },
		{ channel: expect.stringMatching(/\/unstaged$/), operationId: "stage" },
	]);
});

test("uses each Git status slot for its stage action", async ({ page }) => {
	await mockWorkspace(page, async (route) => {
		await route.fulfill({
			json: {
				git: true,
			},
		});
	});
	await mockGit(page, "status", async (route) => {
		await route.fulfill({
			json: {
				branch: "main",
				ahead: 0,
				behind: 0,
				has_remote: false,
				files: [
					{
						path: "src/staged.ts",
						index_status: "A",
						worktree_status: "",
						staged: true,
						changed: false,
					},
					{
						path: "src/changed.ts",
						index_status: "",
						worktree_status: "M",
						staged: false,
						changed: true,
					},
				],
			},
		});
	});
	await mockGit(page, "branches", async (route) => {
		await route.fulfill({
			json: {
				branches: [{ name: "main", current: true, remote: "" }],
				warning: "",
			},
		});
	});
	await composer(page);
	await openView(page, "Changes");

	await page.getByTitle("main", { exact: true }).click();
	const branches = page.getByRole("dialog", { name: "Git branches" });
	await expect(branches).toBeVisible();
	await expectFloatingInViewport(page, branches);
	await page.keyboard.press("Escape");
	await expect(branches).toBeHidden();

	for (const entry of [
		{ path: "src/staged.ts", action: "Unstage", letter: "A" },
		{ path: "src/changed.ts", action: "Stage", letter: "" },
	]) {
		const row = page.locator(`[data-change-row="${entry.path}"]`);
		const status = row.locator("[data-change-status]");
		const action = row.locator("[data-change-action]");
		const directory = row.locator("[data-change-directory]");
		const slot = row.getByRole("button", {
			name: `${entry.action} ${entry.path}`,
		});

		await expect(row).toBeVisible();
		await expect(status).toHaveText(entry.letter);
		await expect(action).not.toBeVisible();
		await expect(slot).toBeVisible();
		const slotBox = await slot.boundingBox();

		await row.hover();
		await expect(status).not.toBeVisible();
		await expect(action).toBeVisible();
		await expect(directory).toBeVisible();
		const actionBox = await action.boundingBox();
		expect(slotBox).not.toBeNull();
		expect(actionBox).not.toBeNull();
		expect(
			Math.abs(
				actionBox!.x + actionBox!.width / 2 - (slotBox!.x + slotBox!.width / 2),
			),
		).toBeLessThanOrEqual(1);
	}

	const changedRow = page.locator('[data-change-row="src/changed.ts"]');
	await changedRow.click({ button: "right" });
	const menu = page.getByRole("menu", {
		name: "Actions for src/changed.ts",
	});
	await expect(menu).toBeVisible();
	await expect(
		menu.getByRole("menuitem", { name: "Open Changes" }),
	).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: "Open File" })).toBeVisible();
	await expect(
		menu.getByRole("menuitem", { name: "Stage Changes" }),
	).toBeVisible();
	await expect(
		menu.getByRole("menuitem", { name: "Discard Changes" }),
	).toBeVisible();
	await expect(
		page.getByRole("dialog", { name: "Discard changes?" }),
	).toHaveCount(0);
	await expectFloatingInViewport(page, menu);
	await menu.getByRole("menuitem", { name: "Discard Changes" }).click();
	await expect(
		page.getByRole("dialog", { name: "Discard changes?" }),
	).toBeVisible();
});

test("commits a manually entered message with a responsive footer", async ({
	page,
}) => {
	await mockWorkspace(page, async (route) => {
		await route.fulfill({
			json: {
				git: true,
			},
		});
	});
	await mockGit(page, "status", async (route) => {
		await route.fulfill({
			json: {
				branch: "main",
				ahead: 0,
				behind: 0,
				has_remote: false,
				files: [
					{
						path: "src/staged.ts",
						index_status: "M",
						worktree_status: "",
						staged: true,
						changed: false,
					},
				],
			},
		});
	});
	let commits = 0;
	await mockGit(page, "commit", async (route) => {
		expect(route.params).toEqual({ message: enteredMessage });
		commits++;
		await route.fulfill({ json: { output: "Committed" } });
	});

	await composer(page);
	await openView(page, "Changes");
	const message = page.getByRole("textbox", { name: "Commit message" });
	const enteredMessage =
		"Describe staged changes\n\nExplain the staged behavior with enough detail to wrap in the narrow commit footer.";
	await message.fill(enteredMessage);
	expect(
		await message.evaluate((element) => ({
			tag: element.tagName,
			height: element.getBoundingClientRect().height,
		})),
	).toEqual({ tag: "TEXTAREA", height: expect.any(Number) });
	expect((await message.boundingBox())!.height).toBeGreaterThan(28);
	const commit = page.getByRole("button", { name: "Commit", exact: true });
	await expect(commit).toBeVisible();
	const messageBox = await message.boundingBox();
	const commitBox = await commit.boundingBox();
	expect(messageBox).not.toBeNull();
	expect(commitBox).not.toBeNull();
	expect(commitBox!.y).toBeGreaterThanOrEqual(
		messageBox!.y + messageBox!.height - 1,
	);
	expect(commits).toBe(0);

	await commit.click();
	await expect(message).toHaveValue("");
	expect(commits).toBe(1);
});

test("compares branches and commits in a main content tab", async ({
	page,
}) => {
	const pageErrors: Error[] = [];
	const consoleErrors: string[] = [];
	page.on("pageerror", (error) => pageErrors.push(error));
	page.on("console", (message) => {
		if (message.type() === "error") consoleErrors.push(message.text());
	});
	const baseHash = "1111111111111111111111111111111111111111";
	const middleHash = "3333333333333333333333333333333333333333";
	const headHash = "2222222222222222222222222222222222222222";
	const archivedHash = (index: number) =>
		`${(index + 4).toString(16).padStart(7, "0")}${"a".repeat(33)}`;
	const olderCommits = Array.from({ length: 200 }, (_, index) => ({
		hash: archivedHash(index),
		parents: index === 199 ? [] : [archivedHash(index + 1)],
		summary: `Archived commit ${index + 1}`,
		author: "Ada",
		authored_at: "2026-08-12T10:00:00Z",
		refs: [],
	}));
	const compareModes: string[] = [];
	const compareBases: string[] = [];
	const compareHeads: string[] = [];
	const historyQueries: string[] = [];
	await mockWorkspace(page, async (route) => {
		await route.fulfill({
			json: {
				git: true,
			},
		});
	});
	await mockGit(page, "status", async (route) => {
		await route.fulfill({
			json: {
				branch: "feature",
				ahead: 1,
				behind: 0,
				has_remote: false,
				files: [],
			},
		});
	});
	await mockGit(page, "branches", async (route) => {
		await route.fulfill({
			json: {
				branches: [{ name: "feature", current: true }, { name: "main" }],
			},
		});
	});
	await mockGit(page, "commits", async (route) => {
		historyQueries.push(JSON.stringify(route.params));
		await route.fulfill({
			json: [
				{
					hash: headHash,
					parents: [middleHash],
					summary: "Feature work",
					author: "Ada",
					authored_at: "2026-08-14T10:00:00Z",
					refs: ["feature"],
				},
				{
					hash: middleHash,
					parents: [baseHash],
					summary: "Unreferenced work",
					author: "Ada",
					authored_at: "2026-08-13T12:00:00Z",
					refs: null,
				},
				{
					hash: baseHash,
					parents: [olderCommits[0].hash],
					summary: "Initial commit",
					author: "Ada",
					authored_at: "2026-08-13T10:00:00Z",
					refs: ["main"],
				},
				...olderCommits,
			],
		});
	});
	await mockGit(page, "diff", async (route) => {
		const request = route.params;
		compareModes.push(request.mode || "");
		compareBases.push(request.base || "");
		compareHeads.push(request.head || "");
		await route.fulfill({
			json: {
				base: request.base,
				head: request.head,
				base_hash: request.base === ":empty" ? "" : baseHash,
				head_hash: headHash,
				...(request.mode === "merge-base" ? { merge_base_hash: baseHash } : {}),
				files: Array.from({ length: 80 }, (_, index) => {
					if (index === 1) {
						return {
							path: "dist/bundle.min.js",
							status: "modified",
							patch:
								"--- a/dist/bundle.min.js\n+++ b/dist/bundle.min.js\n@@ -1 +1 @@\n-old\n+new\n",
							language: "javascript",
						};
					}
					if (index === 2) {
						return {
							path: "src/deleted.ts",
							status: "deleted",
							patch:
								"--- a/src/deleted.ts\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n",
							language: "typescript",
						};
					}
					if (index === 3) {
						return {
							path: "src/renamed.ts",
							original_path: "src/original.ts",
							status: "modified",
							patch:
								"--- a/src/original.ts\n+++ b/src/renamed.ts\n@@ -1 +1 @@\n-old\n+new\n",
							language: "typescript",
						};
					}
					if (index === 4) {
						return {
							path: "src/moved.ts",
							original_path: "src/movable.ts",
							status: "modified",
							patch: "diff --git a/src/movable.ts b/src/moved.ts\n",
							language: "typescript",
						};
					}
					return {
						path: `src/feature-${index}.ts`,
						status: "modified",
						patch: `--- a/src/feature-${index}.ts\n+++ b/src/feature-${index}.ts\n@@ -1 +1 @@\n-old\n+new\n`,
						language: "typescript",
					};
				}),
			},
		});
	});

	const comparisonComposer = await composer(page);
	await openView(page, "Changes");

	await page.getByTitle("feature", { exact: true }).click();
	const branchDialog = page.getByRole("dialog", { name: "Git branches" });
	await expect(branchDialog).toBeVisible();
	await branchDialog
		.getByRole("button", { name: "Compare main with working tree" })
		.click();
	await expect(
		page.getByRole("tab", { name: /main → Working tree/ }),
	).toBeVisible();
	await expect(
		page.getByText("Pull-request comparison from merge base"),
	).toHaveCount(0);
	const virtualList = page.locator("[data-virtual-compare-list]");
	await expect(virtualList).toBeVisible();
	await expect(
		page.locator('[data-compare-file="src/feature-0.ts"]'),
	).toBeVisible();
	const firstFileHeader = page.locator(
		'[data-compare-file="src/feature-0.ts"] button',
	);
	await expect(firstFileHeader.getByText("+1", { exact: true })).toBeVisible();
	await expect(firstFileHeader.getByText("−1", { exact: true })).toBeVisible();
	await expect(
		page.locator(
			'[data-compare-file="dist/bundle.min.js"] button[aria-expanded]',
		),
	).toHaveAttribute("aria-expanded", "true");
	await expect(
		page.locator(
			'section[data-index]:has([data-compare-file="src/deleted.ts"]) [data-diff-line="remove"]',
		),
	).toContainText("old");
	await expect(
		page.locator('[data-compare-file="src/renamed.ts"] button[aria-expanded]'),
	).toHaveAttribute("aria-expanded", "true");
	await expect(
		page.locator('section[data-index]:has([data-compare-file="src/moved.ts"])'),
	).toContainText("Renamed without content changes");
	await expect
		.poll(() => page.locator("[data-compare-file]").count())
		.toBeLessThan(16);
	const deleted = virtualList.locator(
		'[data-code-rows="src/deleted.ts"] [data-diff-line="remove"]',
	);
	await deleted.hover();
	await deleted.getByRole("button", { name: "Add comment on line 1" }).click();
	const field = page.getByRole("textbox", {
		name: "Tell Wingman what to change",
	});
	await expect(field).toBeFocused();
	await expect(
		virtualList.getByText("Line 1 · removed · src/deleted.ts"),
	).toBeVisible();
	await field.fill("Restore this line");
	await field.click({ trial: true });
	await expect
		.poll(async () => {
			const next = await page
				.locator('[data-compare-file="src/renamed.ts"]')
				.boundingBox();
			const input = await field.boundingBox();
			return !!next && !!input && next.y > input.y + input.height;
		})
		.toBe(true);
	await page.screenshot({ path: test.info().outputPath("diff-comment.png") });
	await virtualList.evaluate((element) => {
		element.scrollTop = element.scrollHeight;
	});
	await expect(deleted).toHaveCount(0);
	await virtualList.evaluate((element) => {
		element.scrollTop = 0;
	});
	await expect(field).toHaveValue("Restore this line");
	await field.press("Escape");
	await expect(field).toHaveCount(0);
	await deleted.locator("[data-line-text]").click({ button: "right" });
	await page.getByRole("menuitem", { name: "Attach as context" }).click();
	await expect(comparisonComposer).toHaveValue("");
	const removedCard = page.locator('[data-line-card="Context"]');
	await expect(removedCard).toContainText("deleted.ts:1 · removed");
	await removedCard.locator("summary").click();
	await expect(removedCard).toContainText("src/deleted.ts:1 · comparison");
	await expect(removedCard.locator("pre")).toHaveText("old");
	for (let index = 0; index < 20; index++) {
		await virtualList.evaluate(
			(element, scrollToEnd) => {
				element.scrollTop = scrollToEnd ? element.scrollHeight : 0;
				element.dispatchEvent(new Event("scroll"));
			},
			index % 2 === 0,
		);
		await page.waitForTimeout(10);
	}
	await virtualList.evaluate((element) => {
		element.scrollTop = element.scrollHeight;
		element.dispatchEvent(new Event("scroll"));
	});
	await expect(page.locator('[data-active-file-header="true"]')).toHaveCount(1);
	await expect(page.locator('[data-active-file-header="true"]')).toBeVisible();
	await virtualList.evaluate((element) => {
		element.scrollTop = 0;
		element.dispatchEvent(new Event("scroll"));
	});
	await virtualList.evaluate((element) => {
		const nextRow = element
			.querySelector<HTMLElement>('[data-compare-file="dist/bundle.min.js"]')
			?.closest<HTMLElement>("[data-index]");
		if (!nextRow) throw new Error("Expected the next comparison row");
		const nextRowStart =
			nextRow.getBoundingClientRect().top -
			element.getBoundingClientRect().top +
			element.scrollTop;
		element.scrollTop = nextRowStart + 1;
		element.dispatchEvent(new Event("scroll"));
	});
	const nextFileHeader = page.locator(
		'[data-compare-file="dist/bundle.min.js"]',
	);
	await expect(nextFileHeader).toHaveCount(1);
	await expect(nextFileHeader).toBeVisible();
	await expect(nextFileHeader).toHaveAttribute(
		"data-active-file-header",
		"true",
	);
	await expect
		.poll(async () => {
			const listBox = await virtualList.boundingBox();
			const headerBox = await nextFileHeader.boundingBox();
			if (!listBox || !headerBox) return Number.POSITIVE_INFINITY;
			return Math.abs(headerBox.y - listBox.y);
		})
		.toBeLessThanOrEqual(1);
	await expect
		.poll(() =>
			virtualList.evaluate((element) => {
				const top = element.getBoundingClientRect().top;
				return Array.from(
					element.querySelectorAll<HTMLElement>("[data-compare-file]"),
				).filter(
					(header) => Math.abs(header.getBoundingClientRect().top - top) <= 1,
				).length;
			}),
		)
		.toBe(1);

	const historyToggle = page.getByRole("button", {
		name: "Commits",
		exact: true,
	});
	await historyToggle.click();
	await expect(historyToggle).toHaveText("Commits");
	await expect(page.getByText("Unreferenced work")).toBeVisible();
	await expect.poll(() => historyQueries.length).toBeGreaterThan(0);
	expect(
		historyQueries.every((query) => !Object.hasOwn(JSON.parse(query), "limit")),
	).toBe(true);
	const historyList = page.locator("[data-virtual-git-history]");
	await expect(historyList).toBeVisible();
	const historyResize = page.getByRole("separator", {
		name: "Resize Git history",
	});
	const historyBeforeResize = await historyList.boundingBox();
	const historyResizeBox = await historyResize.boundingBox();
	expect(historyBeforeResize).not.toBeNull();
	expect(historyResizeBox).not.toBeNull();
	await page.mouse.move(
		historyResizeBox!.x + historyResizeBox!.width / 2,
		historyResizeBox!.y + historyResizeBox!.height / 2,
	);
	await page.mouse.down();
	await page.mouse.move(
		historyResizeBox!.x + historyResizeBox!.width / 2,
		historyResizeBox!.y - 60,
	);
	await page.mouse.up();
	await expect
		.poll(async () => (await historyList.boundingBox())?.height ?? 0)
		.toBeGreaterThan(historyBeforeResize!.height + 40);
	await expect
		.poll(() => page.locator("[data-git-commit]").count())
		.toBeLessThan(30);
	await historyList.evaluate((element) => {
		element.scrollTop = element.scrollHeight;
		element.dispatchEvent(new Event("scroll"));
	});
	const rootCommit = page.locator(
		`[data-git-commit="${olderCommits[olderCommits.length - 1].hash}"]`,
	);
	await expect(rootCommit).toBeVisible();
	await rootCommit.click();
	await expect(rootCommit.locator("[data-commit-select]")).toHaveAttribute(
		"aria-pressed",
		"false",
	);
	const centerTabs = page
		.getByRole("tablist", { name: "Workspace tabs" })
		.getByRole("tab");
	const rootPreview = page.getByRole("tab", {
		name: /Empty tree → 00000cb/,
	});
	await expect(rootPreview).toHaveAttribute("data-tab-preview", "true");
	const tabsWithRootPreview = await centerTabs.count();
	await historyList.evaluate((element) => {
		element.scrollTop = 0;
		element.dispatchEvent(new Event("scroll"));
	});
	await expect(page.getByText("Unreferenced work")).toBeVisible();
	const middleCommit = page.locator(`[data-git-commit="${middleHash}"]`);
	await middleCommit.click({ button: "right" });
	const commitMenu = page.getByRole("menu", {
		name: "Actions for Unreferenced work",
	});
	await expect(commitMenu).toBeVisible();
	await expect(
		commitMenu.getByRole("menuitem", { name: "Open commit changes" }),
	).toBeVisible();
	await expect(
		commitMenu.getByRole("menuitem", { name: "Copy commit hash" }),
	).toBeVisible();
	const commitMenuBox = await commitMenu.boundingBox();
	await page.keyboard.down("Alt");
	await expect(
		commitMenu.getByRole("menuitem", { name: "Copy short hash" }),
	).toBeVisible();
	await expect.poll(() => commitMenu.boundingBox()).toEqual(commitMenuBox);
	await page.keyboard.up("Alt");
	await page.keyboard.press("Escape");
	await middleCommit.click();
	const middlePreview = page.getByRole("tab", { name: /1111111 → 3333333/ });
	await expect(middlePreview).toHaveAttribute("data-tab-preview", "true");
	await expect(rootPreview).toHaveCount(0);
	await expect(centerTabs).toHaveCount(tabsWithRootPreview);
	await middleCommit.dblclick();
	await expect(middlePreview).not.toHaveAttribute("data-tab-preview", "true");
	const baseCommit = page.locator(`[data-git-commit="${baseHash}"]`);
	const baseSelect = baseCommit.locator("[data-commit-select]");
	await baseSelect.click();
	const basePreview = page.getByRole("tab", { name: /0000004 → 1111111/ });
	await expect(basePreview).toHaveAttribute("data-tab-preview", "true");
	await expect(baseSelect).toHaveAttribute("aria-pressed", "true");
	await expect(baseSelect).toHaveText("C");
	await expect(centerTabs).toHaveCount(tabsWithRootPreview + 1);
	const headCommit = page.locator(`[data-git-commit="${headHash}"]`);
	const headSelect = headCommit.locator("[data-commit-select]");
	await headSelect.click();
	const headPreview = page.getByRole("tab", { name: /1111111 → 2222222/ });
	await expect(headPreview).toHaveAttribute("data-tab-preview", "true");
	await expect(baseSelect).toHaveText("B");
	await expect(headSelect).toHaveText("C");
	await expect(basePreview).toHaveCount(0);
	await expect(centerTabs).toHaveCount(tabsWithRootPreview + 1);
	await headSelect.click();
	await expect(headSelect).toHaveAttribute("aria-pressed", "false");
	await expect(baseSelect).toHaveText("C");
	await expect(basePreview).toHaveAttribute("data-tab-preview", "true");
	await middleCommit.click();
	await expect(middlePreview).toHaveAttribute("aria-selected", "true");
	await expect(baseSelect).toHaveText("C");
	await baseSelect.click();
	await expect(baseSelect).toHaveAttribute("aria-pressed", "false");
	await expect(basePreview).toHaveAttribute("aria-selected", "true");
	await page.getByText("80 changed files", { exact: true }).click();
	await expect(basePreview).not.toHaveAttribute("data-tab-preview", "true");
	await expect
		.poll(() => compareModes)
		.toEqual([
			"merge-base",
			"direct",
			"direct",
			"direct",
			"direct",
			"direct",
			"direct",
			"direct",
		]);
	await expect
		.poll(() => compareBases)
		.toEqual([
			"main",
			":empty",
			baseHash,
			olderCommits[0].hash,
			baseHash,
			olderCommits[0].hash,
			baseHash,
			olderCommits[0].hash,
		]);
	await expect
		.poll(() => compareHeads)
		.toEqual([
			":worktree",
			olderCommits[olderCommits.length - 1].hash,
			middleHash,
			baseHash,
			headHash,
			baseHash,
			middleHash,
			baseHash,
		]);
	// Leave time for delayed browser errors to reach the listeners.
	await page.waitForTimeout(500);
	expect(pageErrors).toEqual([]);
	expect(consoleErrors).toEqual([]);
});

test("shows and copies diagnostics for comparison failures", async ({
	page,
	context,
}) => {
	await allowClipboard(context);
	await mockWorkspace(page, async (route) => {
		await route.fulfill({
			json: {
				git: true,
			},
		});
	});
	await mockGit(page, "status", async (route) => {
		await route.fulfill({
			json: {
				branch: "feature/router",
				ahead: 1,
				behind: 0,
				has_remote: false,
				files: [],
			},
		});
	});
	await mockGit(page, "branches", async (route) => {
		await route.fulfill({
			json: {
				branches: [{ name: "feature/router", current: true }, { name: "main" }],
			},
		});
	});
	await mockGit(page, "diff", async (route) => {
		await route.fulfill({
			error: {
				code: -32009,
				message:
					"read tree entry examples/coding-router.yaml: directory not found",
			},
		});
	});

	await composer(page);
	await openView(page, "Changes");
	await page.getByTitle("feature/router", { exact: true }).click();
	await page
		.getByRole("dialog", { name: "Git branches" })
		.getByRole("button", { name: "Compare main with working tree" })
		.click();

	await expect(
		page.getByRole("alert", { name: "This tab stopped rendering" }),
	).toBeVisible();
	await page.getByRole("button", { name: "Copy error" }).click();
	await expect(page.getByRole("button", { name: "Copied" })).toBeVisible();
	const copiedError = await page.evaluate(() => navigator.clipboard.readText());
	expect(copiedError).toContain("Operation: Compare Git revisions");
	expect(copiedError).toContain("Target: :worktree");
	expect(copiedError).toContain("Request: GET /api/workspace/git/diff");
	expect(copiedError).toContain("Client stack:");
	expect(copiedError).toContain(
		"Server response:\nread tree entry examples/coding-router.yaml",
	);
});

test("keeps the session context menu above panel clipping", async ({
	page,
}) => {
	await mockSavedSessions(page, [
		{
			id: "menu-clipping-check",
			title: "Menu clipping check",
			updated_at: "2026-08-11T00:00:00Z",
		},
	]);
	await page.route(/\/api\/v2\/backends\/wingman\/settings$/, async (route) => {
		await route.fulfill({
			json: {
				models: [],
				model: "",
				modes: [],
				mode: "",
				efforts: [],
				effort: "",
			},
		});
	});
	await composer(page);
	await openSessions(page);

	const session = page.getByTitle("Menu clipping check");
	await expect(
		page.getByRole("button", {
			name: "Session actions for Menu clipping check",
		}),
	).toHaveCount(0);
	await session.click({ button: "right" });

	const menu = page.getByRole("menu", {
		name: "Actions for Menu clipping check",
	});
	await expect(menu).toBeVisible();
	await expectFloatingInViewport(page, menu);
});

test("shows file actions above panel clipping", async ({ page }) => {
	await page.setViewportSize({ width: 640, height: 400 });
	await composer(page);
	await openFiles(page);
	const file = page.getByRole("treeitem", { name: /editable\.txt/ });
	await file.dispatchEvent("contextmenu", { clientX: 160, clientY: 200 });

	const menu = page.getByRole("menu", { name: "Actions for editable.txt" });
	await expect(menu).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: "New File…" })).toHaveCount(
		0,
	);
	await expect(menu.getByRole("menuitem", { name: "New Folder…" })).toHaveCount(
		0,
	);
	await expect(menu.getByRole("menuitem", { name: "Cut" })).toBeVisible();
	await expect(
		menu.getByRole("menuitem", { name: "Copy", exact: true }),
	).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: "Paste" })).toBeDisabled();
	await expect(menu.getByRole("menuitem", { name: "Copy Path" })).toBeVisible();
	await expect(
		menu.getByRole("menuitem", { name: "Copy Relative Path" }),
	).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: /Reveal in/ })).toBeVisible();
	await expect(
		menu.getByRole("menuitem", { name: "Copy Contents" }),
	).toHaveCount(0);
	await expect(menu.getByRole("menuitem", { name: "Download" })).toHaveCount(0);
	await expect(menu.getByRole("menuitem", { name: "Rename" })).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: "Duplicate" })).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: "Delete" })).toBeVisible();
	await expectFloatingInViewport(page, menu, 4);
	await expectFloatingNotScrollable(menu);
	await expect(menu.getByRole("menuitem", { name: "Open" })).toBeFocused();
	await page.keyboard.press("ArrowDown");
	await expect(menu.getByRole("menuitem", { name: "Cut" })).toBeFocused();

	await page.keyboard.press("Escape");
	await page
		.getByRole("treeitem", { name: "nested" })
		.click({ button: "right" });
	const folderMenu = page.getByRole("menu", { name: "Actions for nested" });
	await expect(
		folderMenu.getByRole("menuitem", { name: "New File…" }),
	).toHaveCount(0);
	await expect(
		folderMenu.getByRole("menuitem", { name: "New Folder…" }),
	).toBeVisible();

	await page.keyboard.press("Escape");
	const workspaceMenu = await openWorkspaceMenu(page);
	await expect(
		workspaceMenu.getByRole("menuitem", { name: "New File…" }),
	).toHaveCount(0);
	await expect(
		workspaceMenu.getByRole("menuitem", { name: "New Folder…" }),
	).toBeVisible();
});

test("renaming a file while it loads loads the viewer at its new path", async ({
	page,
}) => {
	await writeFile(workspacePath("review-loading.txt"), "loaded after rename\n");
	let releaseRead!: () => void;
	const held = new Promise<void>((resolve) => {
		releaseRead = resolve;
	});
	await mockResource(
		page,
		"resourceRead",
		async (route) => {
			const response = await route.fetch();
			await held;
			await route.fulfill({ response });
		},
		"review-loading.txt",
	);
	await composer(page);
	await openFiles(page);
	const file = page.getByRole("treeitem", { name: "review-loading.txt" });
	const read = waitResource(page, "resourceRead", "review-loading.txt");
	await file.click();
	await read;
	await file.click({ button: "right" });
	await page.getByRole("menuitem", { name: "Rename", exact: true }).click();
	const name = page.getByRole("textbox", { name: "Rename review-loading.txt" });
	await name.fill("review-loaded.txt");
	await name.press("Enter");
	await expect(
		page.getByRole("tab", { name: /review-loaded.txt/ }),
	).toBeVisible();
	releaseRead();
	await expect(page.locator("[data-code-rows]")).toContainText(
		"loaded after rename",
	);
});

test("moves and copies files and creates folders in the file tree", async ({
	page,
}) => {
	await allowClipboard(page.context());
	await composer(page);
	await writeFile(workspacePath("web-created.go"), "package main\n");
	await openFiles(page);
	const workspaceMenu = await openWorkspaceMenu(page);
	await workspaceMenu.getByRole("menuitem", { name: "New Folder…" }).click();
	const folderName = page.getByRole("textbox", {
		name: "New folder name in workspace",
	});
	await folderName.fill("web-folder");
	await folderName.press("Enter");
	const folder = page.getByRole("treeitem", { name: "web-folder" });
	await expect(folder).toBeVisible();

	await page
		.getByRole("treeitem", { name: /web-created\.go/ })
		.click({ button: "right" });
	await page
		.getByRole("menu", { name: "Actions for web-created.go" })
		.getByRole("menuitem", { name: "Cut" })
		.click();
	await folder.click({ button: "right" });
	await page
		.getByRole("menu", { name: "Actions for web-folder" })
		.getByRole("menuitem", { name: "Paste" })
		.click();

	await folder.click();
	const movedFile = page.getByRole("treeitem", { name: /web-created\.go/ });
	await expect(movedFile).toBeVisible();
	await movedFile.click({ button: "right" });
	let fileMenu = page.getByRole("menu", { name: "Actions for web-created.go" });
	await fileMenu.getByRole("menuitem", { name: "Copy Relative Path" }).click();
	await expect
		.poll(() => page.evaluate(() => navigator.clipboard.readText()))
		.toBe("web-folder/web-created.go");

	await movedFile.click({ button: "right" });
	fileMenu = page.getByRole("menu", { name: "Actions for web-created.go" });
	await fileMenu.getByRole("menuitem", { name: "Copy Path" }).click();
	await expect
		.poll(() => page.evaluate(() => navigator.clipboard.readText()))
		.toBe(workspacePath("web-folder/web-created.go"));

	await movedFile.click();
	await expect(
		page.getByRole("tab", { name: /web-created\.go/ }),
	).toHaveAttribute("aria-selected", "true");
	const movedRead = await readSavedFile("web-folder%2Fweb-created.go");
	expect(movedRead.ok()).toBeTruthy();
	expect(((await movedRead.json()) as { content: string }).content).toContain(
		"package main",
	);
	const oldRead = await readSavedFile("web-created.go");
	expect(oldRead.status()).toBe(404);

	const originalFile = page
		.getByRole("treeitem", { name: /editable\.txt/ })
		.first();
	await originalFile.click({ button: "right" });
	await page
		.getByRole("menu", { name: "Actions for editable.txt" })
		.getByRole("menuitem", { name: "Copy", exact: true })
		.click();
	await folder.click({ button: "right" });
	await page
		.getByRole("menu", { name: "Actions for web-folder" })
		.getByRole("menuitem", { name: "Paste" })
		.click();

	// The separate file reader can see an empty destination while Paste is writing it.
	await expect(
		page.getByRole("treeitem", { name: "editable.txt", level: 2 }),
	).toBeVisible();
	const originalCopySource = await readSavedFile("editable.txt");
	const copiedFile = await readSavedFile("web-folder%2Feditable.txt");
	expect(originalCopySource.ok()).toBeTruthy();
	expect(copiedFile.ok()).toBeTruthy();
	expect(((await copiedFile.json()) as { content: string }).content).toBe(
		((await originalCopySource.json()) as { content: string }).content,
	);
});

// CDP supports a real OS drag including directories. WebKit can supply real
// files through an input and hit-test each event as the drop zone appears.
async function dragFiles(page: Page, files: string[], target: Locator) {
	const box = (await target.boundingBox())!;
	const x = box.x + box.width / 2;
	const y = box.y + box.height / 2;
	let send: (type: "dragEnter" | "dragOver" | "drop") => Promise<unknown>;
	if (page.context().browser()?.browserType().name() === "chromium") {
		const browser = await page.context().newCDPSession(page);
		send = (type) =>
			browser.send("Input.dispatchDragEvent", {
				type,
				x,
				y,
				data: { items: [], files, dragOperationsMask: 1 },
			});
	} else {
		const input = await page.evaluateHandle(() => {
			const el = document.createElement("input");
			el.type = "file";
			el.multiple = el.hidden = true;
			return document.body.appendChild(el);
		});
		await input.setInputFiles(files);
		const data = await input.evaluateHandle((el) => {
			const transfer = new DataTransfer();
			for (const file of el.files!) transfer.items.add(file);
			el.remove();
			return transfer;
		});
		send = (type) =>
			data.evaluate(
				(dataTransfer, { type, x, y }) =>
					document.elementFromPoint(x, y)!.dispatchEvent(
						new DragEvent(type.toLowerCase(), {
							dataTransfer,
							clientX: x,
							clientY: y,
							bubbles: true,
							cancelable: true,
						}),
					),
				{ type, x, y },
			);
	}
	await send("dragEnter");
	// The first event raises the drop zone, which takes the next.
	await send("dragOver");
	await page.evaluate(() => new Promise(requestAnimationFrame));
	await send("dragOver");
	return { drop: () => send("drop") };
}

test("adds files dropped on the file tree and the open file", async ({
	page,
}) => {
	const outside = test.info().outputPath("files");
	await mkdir(outside);
	await writeFile(join(outside, "drop note.txt"), "dropped\n");
	const note = join(outside, "drop note.txt");
	await mkdir(workspacePath("drop-target"));
	await composer(page);
	await openFiles(page);

	// A collapsed folder takes the drop, opens, and shows the file.
	const folder = page.getByRole("treeitem", { name: "drop-target" });
	await (await dragFiles(page, [note], folder)).drop();
	await expect(folder).toHaveAttribute("aria-expanded", "true");
	await expect(
		page.getByRole("tab", { name: /drop note\.txt/ }),
	).toHaveAttribute("aria-selected", "true");
	expect(
		await readFile(workspacePath("drop-target/drop note.txt"), "utf8"),
	).toBe("dropped\n");

	// The open HTML preview is another document, which must not take the file.
	await page.getByRole("treeitem", { name: "theme-preview.html" }).click();
	await page.getByRole("button", { name: "Show browser preview" }).click();
	const preview = page.locator('iframe[title="Preview of theme-preview.html"]');
	await expect(preview).toBeVisible();
	const tree = page.getByRole("tree", { name: "Workspace files" });
	await dragFiles(page, [note], tree);
	await (await dragFiles(page, [note], preview)).drop();
	await expect(
		page.getByRole("treeitem", { name: "drop note.txt" }),
	).toHaveCount(2);
	expect(await readFile(workspacePath("drop note.txt"), "utf8")).toBe(
		"dropped\n",
	);

	// Dropping it again keeps both copies.
	const row = page.getByRole("treeitem", { name: "completion.go" });
	await (await dragFiles(page, [note], row)).drop();
	await expect(
		page.getByRole("treeitem", { name: "drop note copy.txt" }),
	).toBeVisible();

	// A miss leaves the app in place.
	await (
		await dragFiles(page, [note], page.getByRole("tab", { name: /theme/ }))
	).drop();
	await expect(tree).toBeVisible();
});

test("drops a folder and a file together, preserving empty directories", async ({
	page,
	browserName,
}) => {
	test.skip(
		browserName !== "chromium",
		"Directory entries require a native drag through CDP",
	);
	const outside = test.info().outputPath("files");
	await mkdir(join(outside, "drop-assets", "deep", "empty"), {
		recursive: true,
	});
	await writeFile(join(outside, "drop-assets", ".DS_Store"), "finder");
	await writeFile(join(outside, "drop-assets", "deep", "leaf.txt"), "leaf\n");
	const note = join(outside, "companion.txt");
	await writeFile(note, "separate\n");
	await composer(page);
	await openFiles(page);
	const row = page.getByRole("treeitem", { name: "completion.go" });
	await (
		await dragFiles(page, [note, join(outside, "drop-assets")], row)
	).drop();
	await expect(
		page.getByRole("treeitem", { name: "companion.txt" }),
	).toBeVisible();
	expect(await readFile(workspacePath("companion.txt"), "utf8")).toBe(
		"separate\n",
	);
	await expect(
		page.getByRole("treeitem", { name: "drop-assets" }),
	).toBeVisible();
	expect(
		await readFile(workspacePath("drop-assets/deep/leaf.txt"), "utf8"),
	).toBe("leaf\n");
	expect(await readdir(workspacePath("drop-assets"))).toEqual(["deep"]);
	expect(await readdir(workspacePath("drop-assets/deep/empty"))).toEqual([]);
});

test("attaches dropped files to the chat and drags workspace files out", async ({
	page,
}) => {
	const outside = test.info().outputPath("files");
	await mkdir(outside);
	const report = join(outside, "chat-report.csv");
	await writeFile(report, "a,b\n");
	const image = join(outside, "chat-pixel.gif");
	await writeFile(
		image,
		Buffer.from(
			"R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==",
			"base64",
		),
	);
	const input = await composer(page);
	const drag = await dragFiles(page, [report, image], input);
	await expect(page.getByText("Drop to attach")).toBeVisible();
	await drag.drop();
	await expect(page.getByText("Drop to attach")).toHaveCount(0);
	const surface = page.locator("[data-composer-surface]");
	await expect(surface.getByTitle("chat-report.csv")).toBeVisible();
	await expect(surface.getByTitle("chat-pixel.gif")).toBeVisible();
	expect(await readFile(workspacePath("chat-report.csv"), "utf8")).toBe(
		"a,b\n",
	);
	await expect(readFile(workspacePath("chat-pixel.gif"))).rejects.toThrow();

	await openFiles(page);
	await page.evaluate(() =>
		window.addEventListener("dragstart", (event) => {
			document.body.dataset.download =
				event.dataTransfer!.getData("DownloadURL");
		}),
	);
	await page.getByRole("treeitem", { name: "readme-preview.md" }).hover();
	await page.mouse.down();
	const target = (await input.boundingBox())!;
	await page.mouse.move(target.x + 20, target.y + 10, { steps: 5 });
	await expect(page.getByText("Drop to attach")).toBeVisible();
	// WebKit reports the end of a drag that carries a file before its drop.
	await page.evaluate(
		() =>
			new Promise((resolve) => {
				window.dispatchEvent(new DragEvent("dragend"));
				setTimeout(resolve, 20);
			}),
	);
	await page.mouse.up();
	await expect(surface.getByTitle("readme-preview.md")).toBeVisible();
	// Other applications fetch the file from the address in the drag.
	const download = await page.evaluate(() => document.body.dataset.download!);
	expect(download).toMatch(
		/^application\/octet-stream:readme-preview\.md:http:/,
	);
	const response = await page.request.get(
		download.split(":").slice(2).join(":"),
	);
	expect(await response.text()).toContain("# Markdown preview");
});

test("syntax-highlights shell scripts without a language server", async ({
	page,
}) => {
	await composer(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: /syntax-highlight\.sh/ }).click();
	await expect(
		page.locator("[data-code-rows] .th-keyword").first(),
	).toBeVisible();
});

test("keeps the search dialog mounted while filtering commands", async ({
	page,
}) => {
	await composer(page);
	await page.keyboard.press("Control+k");
	const commandInput = page.getByRole("combobox", { name: "Search" });
	const palette = page.getByRole("dialog", { name: "Search" });
	await commandInput.evaluate((element) =>
		element.setAttribute("data-mount-marker", "palette-input"),
	);
	await palette.evaluate((element) =>
		element.setAttribute("data-mount-marker", "palette"),
	);
	await expect(commandInput).toHaveAttribute("autocorrect", "off");
	await expect(commandInput).toHaveAttribute("autocapitalize", "none");
	await expect(commandInput).toHaveAttribute("spellcheck", "false");
	await commandInput.pressSequentially("find in files");
	await expect(commandInput).toHaveValue("find in files");
	await expect(commandInput).toHaveAttribute(
		"data-mount-marker",
		"palette-input",
	);
	await expect(palette).toHaveAttribute("data-mount-marker", "palette");
	await expect(
		page.getByRole("option", { name: /Search in files/ }),
	).toBeVisible();
	await page.keyboard.press("Escape");
});

test("keeps composer pickers visible in a constrained window", async ({
	page,
}) => {
	await page.setViewportSize({ width: 420, height: 300 });
	await page.route(/\/api\/workspace\/files(\?|$)/, async (route) => {
		await route.fulfill({
			json: Array.from({ length: 30 }, (_, index) => ({
				path: `src/nested/example-${index}.ts`,
				name: `example-${index}.ts`,
			})),
		});
	});
	await composer(page);
	await page.getByTitle("Add context").click();

	const picker = page.getByRole("dialog", { name: "Find a file or chat" });
	await expect(picker).toBeVisible();
	await expect(
		picker.getByPlaceholder("Search files and chats…"),
	).toBeFocused();
	await expect(
		picker.getByRole("button", { name: "Attach image from your computer" }),
	).toBeVisible();
	await expectFloatingInViewport(page, picker);
	await page.keyboard.press("Escape");
	await expect(picker).toBeHidden();
});

test("adds another chat as context for a message", async ({ page }) => {
	const input = await composer(page);
	await input.fill("chat context source");
	await input.press("Enter");
	await expect(page.getByText("The heron flies at dawn.")).toBeVisible();
	await expect(page.locator("[data-session-title]")).toHaveText(
		"chat context source",
	);

	await openNewChat(page);
	const next = page
		.getByPlaceholder("Message Wingman…")
		.filter({ visible: true });
	await expect(next).toHaveValue("");
	const add = page.getByTitle("Add context").filter({ visible: true });
	await add.click();
	const picker = page.getByRole("dialog", { name: "Find a file or chat" });
	await picker
		.getByPlaceholder("Search files and chats…")
		.fill("context source");
	await picker.getByRole("button", { name: /chat context source/ }).click();
	await expect(picker).toBeHidden();
	const chip = page
		.getByTitle("Chat: chat context source")
		.filter({ visible: true });
	await expect(chip).toHaveCount(1);
	await chip.getByRole("button", { name: "Remove attachment" }).click();
	await expect(chip).toHaveCount(0);

	// The keyboard picks it as well.
	await add.click();
	await picker
		.getByPlaceholder("Search files and chats…")
		.fill("context source");
	await expect(
		picker.getByRole("button", { name: /chat context source/ }),
	).toBeVisible();
	await page.keyboard.press("Enter");
	await expect(chip).toHaveCount(1);
	await next.fill("chat context question");
	await next.press("Enter");
	await expect(page.getByText("The attached chat arrived.")).toBeVisible();
	await expect(chip).toHaveCount(1);
});

test("discovers new agents after earlier tasks finish during the same turn", async ({
	page,
}) => {
	await mockSavedSessions(
		page,
		[
			{
				id: "agent-poll",
				title: "Agent polling",
				updated_at: "2026-10-14T00:00:00Z",
			},
		],
		[],
		"wingman",
		[],
		"tool_running",
	);
	await mockWorkspace(page, (route) =>
		route.fulfill({
			json: { git: false },
		}),
	);
	let running = false;
	await page.route(/\/api\/v2\/chats\/[^/]+\/tasks$/, (route) =>
		route.fulfill({
			json: [
				{
					id: "review",
					description: "New review",
					agent_type: "code-reviewer",
					status: running ? "running" : "done",
					elapsed_seconds: 3,
					seq: running ? 2 : 1,
				},
			],
		}),
	);
	await page.route(/\/api\/v2\/chats\/[^/]+\/schedules$/, (route) =>
		route.fulfill({ json: [] }),
	);
	await composer(page);
	await openSessions(page);
	await page.getByTitle("Agent polling", { exact: true }).click();
	const button = page.getByRole("button", { name: "Show agents", exact: true });
	await expect(button).toBeVisible();
	await expect(button.locator("svg.animate-pulse")).toHaveCount(0);
	// No phase transition or tasks_changed event accompanies this new run.
	running = true;
	await expect(button.locator("svg.animate-pulse")).toHaveCount(1, {
		timeout: 7000,
	});
});

test("shows synchronous, asynchronous and scheduled tasks together", async ({
	page,
	request,
}) => {
	const input = await composer(page);
	await input.fill("task visibility fixture");
	await input.press("Enter");
	const showAgents = page.getByRole("button", {
		name: "Show agents",
		exact: true,
	});
	await expect(showAgents).toBeVisible({ timeout: 10000 });
	await showAgents.click();
	const panel = page.getByRole("complementary", {
		name: "Agents",
		exact: true,
	});
	const sync = panel.getByTitle("Synchronous review", { exact: true });
	const async = panel.getByTitle("Asynchronous review", { exact: true });
	await expect(sync).toBeVisible();
	await expect(async).toBeVisible();
	await expect(
		panel.getByText("Scheduled review", { exact: true }),
	).toBeVisible();
	await expect(
		panel.getByRole("button", { name: "Stop agent", exact: true }),
	).toHaveCount(2);
	await expect(sync).toContainText(/read .*readme-preview\.md/);
	await expect(async).toContainText(/read .*readme-preview\.md/);
	const parent = page.getByRole("tab", { name: /^Background tasks/ });
	await sync.click();
	await expect(
		page.getByText("Inspecting sync visibility files.", { exact: true }),
	).toBeVisible();
	await request.post(`${controlURL()}/release-task?name=sync%20visibility`);
	await expect(
		page
			.getByText("Completed sync visibility review.", { exact: true })
			.first(),
	).toBeVisible({ timeout: 10000 });
	await parent.click();
	await expect(
		page.getByText("Delegation finished.", { exact: true }).first(),
	).toBeVisible();
	await expect(sync).toContainText("done");
	await expect(async).not.toContainText("done");
	await expect(
		panel.getByRole("button", { name: "Stop agent", exact: true }),
	).toHaveCount(1);
	// Background work remains inspectable after the foreground turn finishes.
	await async.click();
	await expect(
		page.getByText("Inspecting async visibility files.", { exact: true }),
	).toBeVisible();
	await request.post(`${controlURL()}/release-task?name=async%20visibility`);
	await expect(
		page
			.getByText("Completed async visibility review.", { exact: true })
			.first(),
	).toBeVisible({ timeout: 10000 });
	await parent.click();
	await expect(async).toContainText("done");
	const schedule = panel.getByText("Scheduled review", { exact: true });
	await schedule.click({ button: "right" });
	await page.getByRole("menuitem", { name: "Pause", exact: true }).click();
	await expect(panel).toContainText("paused");
	await schedule.click({ button: "right" });
	await page.getByRole("menuitem", { name: "Resume", exact: true }).click();
	await expect(panel).not.toContainText("paused");
	await page.reload();
	await expect(
		page.getByRole("button", { name: /^(Show|Hide) agents$/ }),
	).toBeVisible();
	if (
		await page
			.getByRole("button", { name: "Show agents", exact: true })
			.isVisible()
	) {
		await page
			.getByRole("button", { name: "Show agents", exact: true })
			.click();
	}
	await expect(sync).toContainText("done");
	await expect(async).toContainText("done");
	await schedule.click({ button: "right" });
	await page.getByRole("menuitem", { name: "Delete", exact: true }).click();
	await page
		.getByRole("dialog", { name: "Delete scheduled task?" })
		.getByRole("button", { name: "Delete", exact: true })
		.click();
	await expect(schedule).toHaveCount(0);
});

test("stops synchronous and asynchronous agents from the panel", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("task cancellation fixture");
	await input.press("Enter");
	await page
		.getByRole("button", { name: "Show agents", exact: true })
		.click({ timeout: 10000 });
	const panel = page.getByRole("complementary", {
		name: "Agents",
		exact: true,
	});
	for (const name of ["Synchronous review", "Asynchronous review"]) {
		const task = panel.getByTitle(name, { exact: true });
		await expect(task).toBeVisible();
		await task
			.locator("..")
			.getByRole("button", { name: "Stop agent", exact: true })
			.click();
		await expect(task).toContainText("stopped", { timeout: 10000 });
	}
	await expect(
		panel.getByRole("button", { name: "Stop agent", exact: true }),
	).toHaveCount(0);
});

test("fires a scheduled task and removes its one-time entry", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("task schedule fixture");
	await input.press("Enter");
	await page
		.getByRole("button", { name: "Show agents", exact: true })
		.click({ timeout: 7000 });
	const schedule = page
		.getByRole("complementary", { name: "Agents", exact: true })
		.getByText("e2e scheduled check", { exact: true });
	await expect(schedule).toBeVisible();
	await expect(
		page.getByText("Scheduled check completed.", { exact: true }),
	).toBeVisible({ timeout: 15000 });
	await expect(schedule).toHaveCount(0);
});

test("keeps scheduled-agent actions above inspector clipping", async ({
	page,
}) => {
	await mockSavedSessions(page, [
		{
			id: "agent-menu-check",
			title: "Agent menu check",
			updated_at: "2026-08-11T00:00:00Z",
		},
	]);
	await mockWorkspace(page, async (route) => {
		await route.fulfill({
			json: {
				git: false,
			},
		});
	});
	let taskListRequests = 0;
	await page.route(/\/api\/v2\/chats\/[^/]+\/tasks$/, async (route) => {
		taskListRequests++;
		await route.fulfill({
			json:
				taskListRequests === 1
					? []
					: [
							{
								id: "running-check",
								description: "Review changes",
								agent_type: "explore",
								status: "running",
								activity: "Reading files",
								elapsed_seconds: 3,
								seq: 1,
							},
						],
		});
	});
	await page.route(/\/api\/v2\/chats\/[^/]+\/schedules$/, async (route) => {
		await route.fulfill({
			json: [
				{
					id: "deploy-check",
					prompt: "Check deploy",
					schedule: "every 1h",
					status: "active",
					next_in: "in 42m",
				},
			],
		});
	});
	await composer(page);
	await openSessions(page);
	await page.getByTitle("Agent menu check").click();
	const showAgentsButton = page.getByRole("button", {
		name: "Show agents",
		exact: true,
	});
	await expect(showAgentsButton).toBeVisible({ timeout: 7000 });
	await expect(showAgentsButton).toHaveAttribute("aria-pressed", "false");
	await expect(showAgentsButton.locator("svg.animate-pulse")).toHaveCount(1);
	await showAgentsButton.click();
	await expect(
		page.getByRole("button", { name: "Hide agents", exact: true }),
	).toHaveAttribute("aria-pressed", "true");
	const agents = page.getByRole("complementary", { name: "Agents" });
	await expect(agents).toBeVisible();
	// The session list belongs to the window and stays open beside them.
	await expect(sessionsPanel(page)).toBeVisible();
	await expect
		.poll(async () => {
			const agentsBox = await agents.boundingBox();
			const panelBox = await page
				.locator('[data-layout-panel="center"]')
				.boundingBox();
			return !!(
				agentsBox &&
				panelBox &&
				agentsBox.width >= panelBox.width / 2 &&
				agentsBox.width < panelBox.width * 0.65
			);
		})
		.toBe(true);

	await page
		.getByText("Check deploy", { exact: true })
		.click({ button: "right" });

	const menu = page.getByRole("menu", { name: "Agent actions" });
	await expect(menu).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: "Pause" })).toBeVisible();
	await expect(menu.getByRole("menuitem", { name: "Delete" })).toBeVisible();
	await expectFloatingInViewport(page, menu);
	await menu.getByRole("menuitem", { name: "Delete" }).click();
	await expect(
		page.getByRole("dialog", { name: "Delete scheduled task?" }),
	).toBeVisible();
});

test("deletes a session of the host from the list", async ({ page }) => {
	const input = await composer(page);
	await input.fill("render markdown before deleting");
	await input.press("Enter");
	await expect(
		page.getByRole("heading", { name: "Migration result" }),
	).toBeVisible();
	await openSessions(page);
	const rows = () =>
		sessionsPanel(page)
			.locator("[data-session-id]")
			.filter({ hasText: /render markdown before deleting|Migration result/i });
	await expect(rows()).toHaveCount(1);
	await rows().click({ button: "right" });
	await page.getByRole("menuitem", { name: "Delete", exact: true }).click();
	const dialog = page.getByRole("dialog", { name: "Delete session?" });
	await dialog.getByRole("button", { name: "Delete", exact: true }).click();
	await expect(dialog).toBeHidden();
	await expect(rows()).toHaveCount(0);
	// The host forgot it too.
	await page.reload();
	await openSessions(page);
	await expect(sessionsPanel(page)).toBeVisible();
	await expect(rows()).toHaveCount(0);
});

test("keeps the session list at the left whatever the center shows", async ({
	page,
}) => {
	await composer(page);
	await expect(page.locator("[data-sessions-panel]")).toHaveCount(0);
	await openSessions(page);
	const toolbar = page.getByLabel("Window toolbar");
	const list = page.locator('[data-layout-panel="sessions"]');
	await expect(list).toHaveCSS("width", "256px");
	await expect
		.poll(async () => (await list.boundingBox())?.x ?? -1)
		.toBeLessThanOrEqual(1);
	// It resizes like the side panel, and its titlebar follows.
	const handle = page.getByRole("separator", { name: "Resize Session List" });
	const handleBox = await handle.boundingBox();
	expect(handleBox).not.toBeNull();
	await page.mouse.move(
		handleBox!.x + handleBox!.width / 2,
		handleBox!.y + handleBox!.height / 2,
	);
	await page.mouse.down();
	await page.mouse.move(handleBox!.x + 80, handleBox!.y + 20, { steps: 5 });
	await page.mouse.up();
	await expect
		.poll(async () => (await list.boundingBox())?.width ?? 0)
		.toBeGreaterThan(300);
	await expect
		.poll(async () => {
			const listBox = await list.boundingBox();
			const titleBox = await toolbar
				.locator("[data-titlebar-sessions]")
				.boundingBox();
			return !!(
				listBox &&
				titleBox &&
				Math.abs(listBox.width - titleBox.width) < 1
			);
		})
		.toBe(true);
	const width = (await list.boundingBox())!.width;
	// A file in the center leaves the list where it is.
	await openFiles(page);
	await page.getByRole("treeitem", { name: /editable\.txt/ }).click();
	await expect(
		page.locator('[data-center-tab="file:editable.txt"]'),
	).toBeVisible();
	await expect(sessionsPanel(page)).toBeVisible();
	// The window remembers it open, and as wide.
	await page.reload();
	await expect(sessionsPanel(page)).toBeVisible();
	await expect
		.poll(async () => Math.round((await list.boundingBox())?.width ?? 0))
		.toBe(Math.round(width));
	await page
		.getByRole("button", { name: "Hide sessions", exact: true })
		.click();
	await expect(page.locator("[data-sessions-panel]")).toHaveCount(0);
	await page.reload();
	await expect(
		page.getByRole("button", { name: "Show sessions", exact: true }),
	).toBeVisible();
	await expect(page.locator("[data-sessions-panel]")).toHaveCount(0);
	// Opened again, it takes the width it had.
	await openSessions(page);
	await expect
		.poll(async () => Math.round((await list.boundingBox())?.width ?? 0))
		.toBe(Math.round(width));
});

test("a session opens a resizable workspace, enters fullscreen, and restores its draft and split", async ({
	page,
}) => {
	const input = await composer(page);
	await openSessions(page);
	await input.fill("Keep this draft");
	await input.evaluate((element) =>
		element.setAttribute("data-original", "yes"),
	);
	const session = page.getByRole("region", { name: "Session", exact: true });
	const workspace = workspacePanel(page);
	await expect(workspace).toBeHidden();
	await expect(page.getByRole("button", { name: "Open workspace" })).toHaveText(
		"",
	);
	await expect(session).toBeVisible();
	const width = (await session.boundingBox())!.width;
	await openWorkspace(page);
	const choices = workspace.getByRole("group", {
		name: "Open a workspace view",
	});
	const viewOrder = [
		/^Files/,
		/^Changes/,
		/^Terminal/,
		/^Browser/,
		/^Computer/,
		/^Design/,
		/^Background tasks/,
	];
	await expect(choices.getByRole("button")).toHaveText(viewOrder);
	await expect(
		page.getByRole("button", { name: "Enter fullscreen" }),
	).toHaveCount(0);
	const menu = await openWorkspaceMenuViews(page);
	await expect(menu.getByRole("menuitem")).toHaveText(viewOrder);
	await menu.getByRole("menuitem", { name: "Files", exact: true }).click();
	await expect
		.poll(async () => (await workspace.boundingBox())!.width / width)
		.toBeCloseTo(0.58, 2);
	const resize = page.getByRole("separator", {
		name: "Resize workspace",
		exact: true,
	});
	const box = (await resize.boundingBox())!;
	await page.mouse.move(box.x + box.width / 2, box.y + 60);
	await page.mouse.down();
	await page.mouse.move(box.x + 80, box.y + 60, { steps: 6 });
	await page.mouse.up();
	await expect
		.poll(async () => (await workspace.boundingBox())!.width / width)
		.toBeLessThan(0.54);
	const resized = (await workspace.boundingBox())!.width;
	await page.getByRole("button", { name: "Enter fullscreen" }).click();
	await expect(session).toBeHidden();
	await expect(input).toBeHidden();
	await expect(resize).toBeHidden();
	await expect(sessionsPanel(page)).toBeVisible();
	await expect
		.poll(async () => (await workspace.boundingBox())!.width)
		.toBeCloseTo(width, 0);
	await page.getByRole("button", { name: "Exit fullscreen" }).click();
	await expect
		.poll(async () => (await workspace.boundingBox())!.width)
		.toBeCloseTo(resized, 0);
	await expect(input).toHaveValue("Keep this draft");
	await expect(input).toHaveAttribute("data-original", "yes");
	await page.getByRole("button", { name: "Hide workspace" }).click();
	await expect(workspace).toBeHidden();
	await page.keyboard.press("Control+Alt+w");
	await expect(workspace).toBeVisible();
	await expect
		.poll(async () => (await workspace.boundingBox())!.width)
		.toBeCloseTo(resized, 0);
	await page.reload();
	await expect(input).toHaveValue("Keep this draft");
	await expect(workspace).toBeHidden();
	await openWorkspace(page);
	await expect
		.poll(async () => (await workspace.boundingBox())!.width)
		.toBeCloseTo(resized, 0);
});

test("closing the last workspace tab returns to the session, including in fullscreen", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("Draft behind the workspace");
	await openView(page, "Files");
	await openView(page, "Changes");
	await page.getByRole("tab", { name: /^Changes/ }).press("Delete");
	await expect(workspacePanel(page)).toBeVisible();
	const files = page.getByRole("tab", { name: /^Files/ });
	await expect(files).toBeVisible();
	await files.press("Delete");
	await expect(workspacePanel(page)).toBeHidden();
	await openView(page, "Files");
	await page.getByRole("button", { name: "Enter fullscreen" }).click();
	await expect(input).toBeHidden();
	await files.press("Delete");
	await expect(workspacePanel(page)).toBeHidden();
	await expect(input).toHaveValue("Draft behind the workspace");
	await openWorkspace(page);
	await expect(
		page.getByRole("group", { name: "Open a workspace view" }),
	).toBeVisible();
	await expect(page.getByRole("button", { name: /fullscreen/i })).toHaveCount(
		0,
	);
});

test("keeps the open file and the file tree while searching and switching workspace views", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("Keep this unsent message");
	await page.keyboard.press("Control+Alt+f");
	const tree = page.getByRole("tree", { name: "Workspace files" });
	await expect(tree).toBeVisible();
	const folder = tree.getByRole("treeitem", { name: /nested/ }).first();
	await folder.click();
	await expect(folder).toHaveAttribute("aria-expanded", "true");
	await tree.getByRole("treeitem", { name: "editable.txt" }).click();
	const viewer = page.locator("[data-source-view]").first();
	const fileTab = page.getByRole("tab", {
		name: /editable\.txt/,
	});
	await expect(fileTab).toBeVisible();
	const toolbar = page.locator("[data-view-toolbar]");
	await toolbar.getByRole("button", { name: "Hide file tree" }).click();
	await expect(tree).toBeHidden();
	await toolbar.getByRole("button", { name: "Show file tree" }).click();
	await expect(folder).toHaveAttribute("aria-expanded", "true");
	const list = page.locator('[data-workspace-list="files"]');
	await expect(
		page.getByRole("button", { name: /Move file tree/ }),
	).toHaveCount(0);
	const search = list.getByRole("textbox", { name: "Filter files" });
	await expect(search).toHaveAttribute("placeholder", "Filter, or ? to search");
	await search.fill("editable");
	await expect(
		list
			.getByRole("group", { name: "Matching files" })
			.getByRole("button", { name: "editable.txt", exact: true }),
	).toBeVisible();
	await search.press("Escape");
	await search.fill("? example.com/wingman-e2e");
	await expect(
		list.getByRole("button", { name: /module example\.com\/wingman-e2e/ }),
	).toBeVisible();
	await expect(fileTab).toHaveAttribute("aria-selected", "true");
	await expect(viewer).toContainText("original");
	await list.getByRole("button", { name: "Close workspace search" }).click();
	await expect(folder).toHaveAttribute("aria-expanded", "true");
	await page.keyboard.press("Control+Alt+d");
	await expect(page.getByRole("tab", { name: /^Changes/ })).toHaveAttribute(
		"aria-selected",
		"true",
	);
	await fileTab.click();
	await expect(folder).toHaveAttribute("aria-expanded", "true");
	await page.getByRole("button", { name: "Hide workspace" }).click();
	await expect(input).toHaveValue("Keep this unsent message");
	await openWorkspace(page);
	await expect(viewer).toContainText("original");
	await expect(list).toHaveAttribute("data-panel-side", "right");
	await page.keyboard.press("Control+Shift+f");
	await expect(page.getByRole("combobox", { name: "Search" })).toBeFocused();
	await expect(fileTab).toHaveAttribute("aria-selected", "true");
});

test("search in files opens from the session without replacing the workspace", async ({
	page,
}) => {
	await composer(page);
	await page.keyboard.press("Control+Shift+f");
	const dialog = page.getByRole("dialog", { name: "Search" });
	await expect(dialog.getByRole("tab", { name: "Code" })).toHaveAttribute(
		"aria-selected",
		"true",
	);
	const input = dialog.getByRole("combobox");
	await expect(input).toBeFocused();
	await input.fill("example.com/wingman-e2e");
	await expect(
		dialog.getByRole("option", { name: /module example\.com/ }),
	).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(
		page.getByRole("button", { name: "Open workspace" }),
	).toBeVisible();
	await page.keyboard.press("Control+p");
	await expect(dialog.getByRole("tab", { name: "Files" })).toHaveAttribute(
		"aria-selected",
		"true",
	);
	await input.fill("editable.txt");
	await dialog
		.getByRole("option", { name: /editable\.txt/ })
		.first()
		.click();
	await expect(page.locator('[data-source-view="editable.txt"]')).toContainText(
		"original",
	);
});

test("aligns workspace tools with the split and leaves room for native window controls", async ({
	page,
}) => {
	await composer(page);
	await openFiles(page);
	const titlebar = page.locator("[data-titlebar-workspace]");
	for (const chrome of [
		{ kind: "macos", left: 80, right: 0 },
		{ kind: "windows-overlay", left: 0, right: 144 },
	]) {
		await page.evaluate(({ kind, left, right }) => {
			const root = document.documentElement;
			root.dataset.windowChrome = kind;
			root.style.setProperty("--shell-titlebar-inset-left", left + "px");
			root.style.setProperty("--shell-titlebar-inset-right", right + "px");
		}, chrome);
		await expect
			.poll(async () => {
				const title = (await titlebar.boundingBox())!;
				const panel = (await workspacePanel(page).boundingBox())!;
				return (
					Math.abs(title.x - panel.x) < 1 &&
					Math.abs(title.width + Math.max(0, chrome.right - 6) - panel.width) <
						1
				);
			})
			.toBe(true);
		const controls = page.getByRole("button", { name: "Hide workspace" });
		const box = (await controls.boundingBox())!;
		expect(box.x + box.width).toBeLessThanOrEqual(1280 - chrome.right);
	}
});

test("a narrow desktop uses the full content area for the workspace until space returns", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("Still here");
	await openFiles(page);
	for (const width of [1280, 620, 1000, 640, 1280]) {
		await page.setViewportSize({ width, height: 800 });
		const split = width >= 1000;
		await expect(input).toBeVisible({ visible: split });
		await expect(
			page.getByRole("button", { name: "Enter fullscreen" }),
		).toBeVisible({ visible: split });
		await expect(
			page.getByRole("tree", { name: "Workspace files" }),
		).toBeVisible();
		await expect(
			page.getByRole("button", { name: "Add workspace view" }),
		).toBeInViewport();
		await expect(
			page.getByRole("button", { name: "Hide workspace" }),
		).toBeInViewport();
	}
	await expect(input).toHaveValue("Still here");
});
test("composer actions remain reachable as the split narrows the session", async ({
	page,
}) => {
	await mockACPBackend(page);
	const fixture = await ahpFixture(page);
	fixture.sessionConfig.set("wingman", {
		schema: {
			type: "object",
			properties: {
				model: {
					type: "string",
					enum: ["long-model"],
					enumLabels: ["A model with a long provider and version name"],
				},
				effort: { type: "string", enum: ["default"] },
				mode: {
					type: "string",
					enum: ["agent"],
					enumLabels: ["Agent mode with a longer descriptive name"],
				},
			},
		},
		values: { model: "long-model", effort: "default", mode: "agent" },
	});
	const input = await composer(page);
	await input.fill("Keep this draft while resizing");
	const composerBox = page.locator("[data-chat-composer]");
	const model = composerBox.locator("[data-composer-model]");
	const harness = composerBox.getByRole("button", {
		name: "Harness: Wingman",
		exact: true,
	});
	await openSessions(page);
	await openWorkspace(page);
	for (const width of [1280, 1100, 980, 1280]) {
		await page.setViewportSize({ width, height: 800 });
		await expect(model).toBeVisible();
		await expect(harness).toBeVisible();
		await expect(input).toHaveValue("Keep this draft while resizing");
		await expect(composerBox.getByTitle("Add context")).toBeVisible();
		await expect(composerBox.getByTitle("Send (Enter)")).toBeEnabled();
		await expect
			.poll(() =>
				composerBox.evaluate((element) => {
					const bounds = element.getBoundingClientRect();
					const buttons = [...element.querySelectorAll("button")]
						.filter((button) => button.getClientRects().length > 0)
						.map((button) => button.getBoundingClientRect());
					return buttons.every(
						(button, index) =>
							button.left >= bounds.left &&
							button.right <= bounds.right &&
							buttons
								.slice(index + 1)
								.every(
									(other) =>
										Math.min(button.right, other.right) -
											Math.max(button.left, other.left) <=
											1 ||
										Math.min(button.bottom, other.bottom) -
											Math.max(button.top, other.top) <=
											1,
								),
					);
				}),
			)
			.toBe(true);
	}
	await harness.click();
	await expectFloatingInViewport(
		page,
		page.getByRole("menu", { name: "Harness", exact: true }),
	);
	await page.keyboard.press("Escape");
	await page.setViewportSize({ width: 900, height: 800 });
	await expect(input).toBeHidden();
	await page
		.getByRole("button", { name: "Hide sessions", exact: true })
		.click();
	await expect(harness).toBeVisible();
	await expect(model).toBeVisible();
	await expect(input).toHaveValue("Keep this draft while resizing");
});
test("resumes an incomplete turn after reload and preserves the composer draft", async ({
	page,
	request,
}) => {
	const input = await composer(page);
	const before = await (
		await request.get(`${controlURL()}/model-stats`)
	).json();
	await input.fill("progress-only fixture");
	await input.press("Enter");
	const notice = page
		.getByRole("status")
		.filter({ hasText: "Turn incomplete. Your output is saved." });
	await expect(notice).toBeVisible();
	await expect(
		page.getByText("Now I will run the tests.", { exact: true }).last(),
	).toBeVisible();
	const stopped = await (
		await request.get(`${controlURL()}/model-stats`)
	).json();
	expect(stopped.requests - before.requests).toBe(3);
	await page.reload();
	await expect(notice).toBeVisible();
	await input.fill("Keep this separate draft.");
	await notice.getByRole("button", { name: "Continue", exact: true }).click();
	await expect(
		page.getByText("Resumed and completed the fixture.", { exact: true }),
	).toBeVisible();
	await expect(notice).toHaveCount(0);
	await expect(input).toHaveValue("Keep this separate draft.");
	const resumed = await (
		await request.get(`${controlURL()}/model-stats`)
	).json();
	expect(resumed.requests - stopped.requests).toBe(1);
});

test("runs a coding tool and renders its result", async ({ page }) => {
	const input = await composer(page);
	await input.fill("create e2e-result.txt");
	await input.press("Enter");

	const history = page.getByRole("region", { name: "Chat history" });
	await expect(history.locator("[data-turn-review]")).toBeInViewport();
	await expect(history.locator("[data-chat-working]")).toHaveCount(0);
	// Exercise the actual server turn with two model calls and no Desktop
	// counters. Input uses the final request, output accumulates both calls.
	await page.keyboard.press("ControlOrMeta+,");
	const settings = page.getByRole("dialog", { name: "Settings" });
	await settings.getByRole("button", { name: "Usage", exact: true }).click();
	await expect(settings.getByLabel("Usage source")).toHaveValue("chat");
	await expect(settings.locator("dl").first().locator("dd")).toHaveText([
		"1",
		"0",
		"4",
		"3",
	]);
	await page.keyboard.press("Escape");
	await page
		.getByRole("button", { name: "Edited a file", exact: true })
		.click();
	const tool = page.getByRole("button", { name: /^Edit file/ });
	await expect(tool).toBeVisible();
	await tool.click();
	await expect(page.getByText(/Applied 1 edit across 1 file\./)).toBeVisible();
	await expect(
		page.getByText("Created the requested file", { exact: true }),
	).toBeVisible();

	const usage = page.getByRole("button", {
		name: /context left|token usage/i,
	});
	await expect(usage).toHaveCount(0);

	const changes = page.getByRole("region", { name: "Turn changes" });
	await page.getByRole("button", { name: /Changed 1 file.*\+1/ }).click();
	await expect(changes.locator("[data-active-file-header]")).toHaveAttribute(
		"data-compare-file",
		"e2e-result.txt",
	);
	await expect(changes.locator('[data-diff-line="add"]')).toBeVisible();
	await expect(input).toBeVisible();
	await openFiles(page);
	await page.getByRole("treeitem", { name: "e2e-result.txt" }).click();
	await expect(usage).toHaveCount(0);
	await expect(input).toBeVisible();
	await expect(usage).toHaveCount(0);
});

test("renders streaming Markdown with TanStack highlighting", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("render markdown");
	await input.press("Enter");

	const markdown = page.locator("[data-markdown-content]").last();
	await expect(
		markdown.getByRole("heading", { name: "Migration result" }),
	).toBeVisible();
	await expect(markdown.getByRole("checkbox", { name: "" })).toBeChecked();
	await expect(markdown.getByRole("cell", { name: "ready" })).toBeVisible();

	const goBlock = markdown.locator('[data-markdown-code][data-language="go"]');
	await expect(goBlock.locator("pre > code")).toHaveText(
		'package main\n\nfunc main() { println("ok") }',
	);
	await expect(goBlock.locator(".th-keyword").first()).toHaveText("package");
	await expect(
		goBlock.getByRole("button", { name: "Copy code" }),
	).toBeVisible();

	const mermaidBlock = markdown
		.locator('[data-markdown-code][data-language="mermaid"]')
		.first();
	await expect(mermaidBlock.locator("pre > code")).toBeVisible();
	await expect(mermaidBlock).toContainText("graph TD; A-->B");

	const c4Block = markdown
		.locator('[data-markdown-code][data-language="mermaid"]')
		.nth(1);
	await expect(c4Block.locator("code")).toContainText("C4Context");
	await expect(c4Block.getByRole("alert")).toHaveCount(0);
	await expect(markdown).toContainText("Math stays literal: $x^2$.");
	await expect(
		markdown.getByRole("link", { name: "Documentation" }),
	).toHaveAttribute("target", "_blank");
});

test("preserves highlighted code, aliases and links without loading Monaco", async ({
	page,
	context,
}) => {
	const samples = [
		{ lang: "c", code: "int main() {\n\treturn 42;\n}", token: "return" },
		{ lang: "rs", code: 'fn main() { println!("🦀"); }', token: "fn" },
		{ lang: "GOLANG", code: "package main", token: "package" },
		{
			lang: "tsx",
			code: 'const view = <a href="https://example.com/docs">Hi</a>;',
			token: "const",
		},
		{ lang: "bash", code: 'echo "https://example.com/${USER}"', token: "echo" },
		{
			lang: "py",
			code: 'def read():\n\treturn """first\n\nlast"""',
			token: "def",
		},
		{
			lang: "unknown-language",
			code: '<img src=x onerror="alert(1)">\n\n  https://example.com/plain',
			token: null,
		},
		{
			lang: "js",
			meta: 'file="example.js" lineNumbers {1} ins={2} del={4}',
			code: 'const first = 1;  \nconst url = "https://example.com/docs";\n\n// tail  ',
			token: "const",
		},
	];
	const editorRequests: string[] = [];
	page.on("request", (request) => {
		if (/\/monacoRuntime\.js(?:\?|$)/.test(request.url())) {
			editorRequests.push(request.url());
		}
	});
	await mockSavedSessions(
		page,
		[
			{
				id: "highlight",
				title: "Highlight samples",
				updated_at: "2026-10-28T00:00:00Z",
			},
		],
		[],
		"wingman",
		[
			{ id: "user", type: "user", content: "Show code samples" },
			{
				id: "code",
				type: "assistant",
				content:
					samples
						.map(
							({ lang, code, meta = "" }) =>
								`\`\`\`${lang} ${meta}\n${code}\n\`\`\``,
						)
						.join("\n\n") +
					"\n\nSee https://example.com/__docs__/page and footnote[^note].\n\n[^note]: Reference text.",
			},
		],
	);
	await page.goto("/wingman/highlight");
	const markdown = page.locator(
		'[data-entry-id="code"] [data-markdown-content]',
	);
	for (const { lang, code, token } of samples) {
		const block = markdown.locator(
			`[data-markdown-code][data-language="${lang}"]`,
		);
		await expect(block.locator("pre > code")).toHaveText(code);
		// textContent catches whitespace changes that toHaveText normalizes.
		expect(await block.locator("pre > code").textContent()).toBe(code);
		if (token) {
			await expect(
				block
					.locator(".th-token")
					.filter({ hasText: new RegExp(`^${token}$`) })
					.first(),
			).toBeAttached();
		} else {
			await expect(block.locator(".th-token")).toHaveCount(0);
			await expect(block.locator("img")).toHaveCount(0);
		}
	}
	const shellBlock = markdown.locator('[data-language="bash"]');
	const annotatedBlock = markdown.locator('[data-language="js"]');
	await expect(
		annotatedBlock.locator("[data-markdown-code-header]"),
	).toContainText("example.js");
	await expect(annotatedBlock.locator(".th-line")).toHaveCount(4);
	await expect(annotatedBlock.locator(".th-line--highlighted")).toHaveAttribute(
		"data-line",
		"1",
	);
	await expect(annotatedBlock.locator(".th-line--inserted")).toHaveAttribute(
		"data-line",
		"2",
	);
	await expect(annotatedBlock.locator(".th-line--deleted")).toHaveAttribute(
		"data-line",
		"4",
	);
	await expect(annotatedBlock.locator("pre")).toHaveClass(
		/th-code--line-numbers/,
	);
	await expect(
		markdown.getByRole("link", {
			name: "https://example.com/__docs__/page",
			exact: true,
		}),
	).toHaveAttribute("href", "https://example.com/__docs__/page");
	const footnoteReference = markdown.locator("[data-footnote-ref]");
	const footnoteTarget = await footnoteReference.getAttribute("href");
	await expect(markdown.locator(footnoteTarget!)).toContainText(
		"Reference text.",
	);
	await expect(markdown.locator("#footnote-label")).toHaveClass("sr-only");
	const links = shellBlock.locator("a.md-code-link");
	const href = "https://example.com/${USER}";
	expect((await links.allTextContents()).join("")).toBe(href);
	for (const link of await links.all()) {
		await expect(link).toHaveAttribute("href", href);
	}
	const link = links.first();
	expect(
		await link.evaluate((element) =>
			element.dispatchEvent(
				new MouseEvent("click", { bubbles: true, cancelable: true }),
			),
		),
	).toBe(false);
	await allowClipboard(context);
	await shellBlock
		.getByRole("button", { name: "Copy code", exact: true })
		.click();
	expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
		samples[4].code,
	);
	await annotatedBlock
		.getByRole("button", { name: "Copy code", exact: true })
		.click();
	expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
		samples[7].code,
	);
	expect(editorRequests).toEqual([]);
});

test("renders an elicitation form and returns the chosen option", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("pick a color");
	await input.press("Enter");

	await expect(page.getByText("Which color?").first()).toBeVisible();
	const azure = page.getByRole("button", { name: /Azure/ });
	await expect(azure).toBeVisible();
	await expect(page.getByText("cool")).toBeVisible();
	await azure.click();

	await expect(
		page.getByText("You chose: Azure", { exact: true }),
	).toBeVisible();
});

test("long question titles wrap once on wide and narrow screens", async ({
	page,
}) => {
	const title =
		"Should this change apply to the current workspace or to every project on this computer? " +
		"Existing sessions will keep their folders and unsent messages. " +
		"workspace".repeat(16);
	await reviewActive(page, undefined, [
		{
			id: "wide-title",
			kind: "ask",
			message: "Choose where to apply the change.",
			fields: [
				{
					name: "project",
					title,
					description: title,
					type: "string",
					enum: ["This workspace", "All projects"],
				},
				{ name: "note", title: "Additional answer or note", type: "string" },
			],
		},
	]);
	const prompt = page.locator("[data-prompt]");
	const first = prompt.getByRole("heading", { name: /^Should this change/i });
	await expect(prompt.getByText(title, { exact: true })).toHaveCount(1);
	const second = prompt.getByRole("heading", {
		name: /Additional answer or note/i,
	});
	for (const width of [1280, 375]) {
		await page.setViewportSize({ width, height: 800 });
		await expect(first).toBeVisible();
		expect(
			await first.evaluate(
				(heading) =>
					heading.scrollHeight <= heading.clientHeight &&
					heading.scrollWidth <= heading.clientWidth,
			),
		).toBe(true);
		expect(
			await prompt.evaluate((node) => node.scrollWidth <= node.clientWidth),
		).toBe(true);
		const next = prompt.getByRole("button", { name: "Next question" });
		await expect(next).toBeInViewport();
		await next.click();
		await expect(second).toBeInViewport();
		await prompt.getByRole("button", { name: "Previous question" }).click();
		await expect(first).toBeInViewport();
	}
});

test("elicitation preserves multi-select and Other with object-property field names", async ({
	page,
}) => {
	const replies: unknown[] = [];
	const fixture = await ahpFixture(page);
	fixture.onCommand = async (body) => {
		replies.push(body);
	};
	await reviewActive(page, undefined, [
		{
			id: "elicit-properties",
			kind: "ask",
			message: "Choose the scope",
			fields: [
				{
					name: "constructor",
					title: "Scope",
					type: "string",
					required: true,
					multiple: true,
					enum: ["API", "CLI"],
				},
				{ name: "__proto__", title: "Details", type: "string", required: true },
			],
		},
	]);
	const prompt = page.locator("[data-prompt]");
	await expect(prompt).toBeVisible();
	const api = prompt.getByRole("button", { name: /API/ });
	const custom = prompt.getByPlaceholder("Something else");
	const details = prompt.getByPlaceholder("Type your answer…");
	const next = prompt.getByRole("button", { name: "Next", exact: true });
	await expect(next).toBeDisabled();
	await api.click();
	await custom.fill("docs, tests");
	await next.click();
	await expect(prompt.getByRole("button", { name: "Submit" })).toBeDisabled();
	await details.fill("Custom details");
	await prompt.getByRole("button", { name: "Previous question" }).click();
	await expect(api).toHaveAttribute("aria-pressed", "true");
	await expect(custom).toHaveValue("docs, tests");
	await prompt.getByRole("button", { name: "Next question" }).click();
	await expect(details).toHaveValue("Custom details");
	await prompt.getByRole("button", { name: /Submit/ }).click();
	await expect.poll(() => replies.length).toBe(1);
	expect(replies[0]).toMatchObject({
		type: "prompt_response",
		action: "accept",
		promptId: "elicit-properties",
		content: JSON.parse(
			'{"constructor":["API","docs, tests"],"__proto__":"Custom details"}',
		),
	});
});

test("question card shortcuts stay focused and send option IDs and typed values", async ({
	page,
}) => {
	const replies: unknown[] = [];
	const fixture = await ahpFixture(page);
	fixture.onCommand = async (body) => {
		replies.push(body);
	};
	const { input } = await reviewActive(page, undefined, [
		{
			id: "configuration",
			kind: "ask",
			message: "Configure the build",
			fields: [
				{
					name: "target",
					title: "Target",
					required: true,
					strict: true,
					enum: ["darwin", "win32"],
					enum_labels: ["Mac", "Windows"],
					default: "darwin",
				},
				{
					name: "jobs",
					title: "Parallel jobs",
					type: "integer",
					required: true,
				},
				{
					name: "report",
					title: "Create a report?",
					type: "boolean",
					default: false,
				},
			],
		},
	]);
	const card = page.locator("[data-prompt]");
	await expect(card.getByPlaceholder("Something else")).toHaveCount(0);
	await expect(card.getByRole("button", { name: "Mac" })).toHaveAttribute(
		"aria-pressed",
		"true",
	);
	await input.fill("Draft ");
	await input.press("b");
	await expect(input).toHaveValue("Draft b");
	await page.keyboard.press("Alt+a");
	await expect(card).toBeFocused();
	await page.keyboard.press("b");
	await expect(card.getByText("2 of 3")).toBeVisible();
	await page.keyboard.press("ArrowLeft");
	await expect(card.getByRole("button", { name: "Windows" })).toHaveAttribute(
		"aria-pressed",
		"true",
	);
	await page.keyboard.press("ArrowRight");
	const jobs = card.getByRole("spinbutton");
	await jobs.fill("1.5");
	await expect(card.getByText("Enter a whole number.")).toBeVisible();
	await jobs.press("Enter");
	await expect(jobs).toBeVisible();
	await jobs.fill("3");
	await jobs.press("Enter");
	await expect(card.getByRole("combobox")).toHaveValue("false");
	expect(replies).toHaveLength(0);
	await card.getByRole("button", { name: "Submit" }).click();
	await expect
		.poll(() => replies)
		.toMatchObject([
			{
				type: "prompt_response",
				action: "accept",
				content: { target: "win32", jobs: 3, report: false },
			},
		]);
	await expect(input).toHaveValue("Draft b");
});

test("question card supports a custom answer without changing the composer", async ({
	page,
}) => {
	const replies: unknown[] = [];
	const fixture = await ahpFixture(page);
	fixture.onCommand = async (body) => {
		replies.push(body);
	};
	const { input } = await reviewActive(page, undefined, [
		{
			id: "pick-one",
			kind: "ask",
			message: "Which platform?",
			fields: [
				{
					name: "platform",
					description: "Which platform?",
					enum: ["Mac", "Windows"],
				},
			],
		},
	]);
	const card = page.locator("[data-prompt]");
	await expect(card.getByText("Which platform?")).toHaveCount(1);
	await input.fill("Keep my draft");
	await page.keyboard.press("Alt+a");
	await page.keyboard.press("c");
	const other = card.getByPlaceholder("Something else");
	await expect(other).toBeFocused();
	await other.pressSequentially("Debian");
	await card.getByRole("button", { name: "Send answer" }).click();
	await expect
		.poll(() => replies)
		.toMatchObject([{ action: "accept", content: { platform: "Debian" } }]);
	await expect(input).toHaveValue("Keep my draft");
});

test("dictating an answer appends to the question and waits for explicit submission", async ({
	page,
}) => {
	await prepareMicrophone(page);
	const replies: unknown[] = [];
	const fixture = await ahpFixture(page);
	fixture.onCommand = async (body) => {
		replies.push(body);
	};
	const { input } = await reviewActive(page, undefined, [
		{
			id: "voice",
			kind: "ask",
			message: "What should I change?",
			fields: [{ name: "changes", title: "Changes", required: true }],
		},
	]);
	const card = page.locator("[data-prompt]");
	await input.fill("My draft");
	const answer = card.getByRole("textbox");
	await answer.fill("Test");
	await card.getByRole("button", { name: "Dictate answer" }).click();
	await expect(card.getByRole("button", { name: "Submit" })).toBeDisabled();
	await page.waitForTimeout(900);
	await card.getByRole("button", { name: "Stop dictating answer" }).click();
	await expect(answer).toHaveValue("Test dictated by voice");
	await expect(input).toHaveValue("My draft");
	expect(replies).toHaveLength(0);
	await card.getByRole("button", { name: "Skip" }).click();
	await expect
		.poll(() => replies)
		.toMatchObject([{ action: "decline", promptId: "voice" }]);
});

test("cancels an active coding turn", async ({ page, request }) => {
	const input = await composer(page);
	await input.fill("cancel this request");
	await input.press("Enter");
	await expect(
		page.getByText("Long-running work", { exact: true }),
	).toBeVisible();

	await page.getByTitle("Stop (Esc)").click();
	await expect(page.getByText("Cancelled", { exact: true })).toBeVisible();
	const cancelled = await request.get(`${controlURL()}/cancelled`);
	expect(cancelled.ok()).toBeTruthy();
});

test("steers an active turn without merging response boundaries", async ({
	page,
	request,
}) => {
	const input = await composer(page);
	await input.fill("initial request");
	await input.press("Enter");
	await expect(page.getByText("Working", { exact: true })).toBeVisible();

	await input.fill("steer this turn");
	await page.locator('[data-chat-composer] input[type="file"]').setInputFiles({
		name: "steer.png",
		mimeType: "image/png",
		buffer: Buffer.from(pixelPNG, "base64"),
	});
	await expect(page.getByRole("img", { name: "steer.png" })).toBeVisible();
	await input.press("Enter");
	await expect(input).toHaveValue("");
	const history = page.getByRole("region", { name: "Chat history" });
	const checkBubbles = async () => {
		const bubbles = history.locator(".chat-user-message");
		await expect(bubbles).toHaveText(["initial request", "steer this turn"]);
		const image = bubbles.last().getByRole("img", { name: "attachment" });
		await expect(image).toBeVisible();
		await expect
			.poll(() => image.evaluate((el: HTMLImageElement) => el.naturalWidth))
			.toBe(1);
		await expect(
			history.getByRole("note").filter({ hasText: "steer this turn" }),
		).toHaveCount(0);
	};
	await checkBubbles();

	const release = await request.post(`${controlURL()}/release-steer`);
	expect(release.ok()).toBeTruthy();
	await expect(
		page.getByText("Steering applied", { exact: true }),
	).toBeVisible();
	await expect(
		page.getByText("WorkingSteering applied", { exact: true }),
	).toHaveCount(0);
	await expect(page.getByText("Queue paused", { exact: true })).toHaveCount(0);
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	await checkBubbles();
	await page.reload();
	await expect(history).toContainText("Steering applied");
	await checkBubbles();
});

test("chat scroll: a real turn alternates text and tools without losing follow", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("interleaved scrolling fixture");
	await input.press("Enter");
	const history = page.getByRole("region", { name: "Chat history" });
	const indicator = history.locator("[data-chat-working]");
	// No clicks, scrolling or focus changes. Starting a tool used to detach
	// the previous paragraph and send WebKit back to the top of this turn.
	for (const batch of [3, 6, 9, 12]) {
		await expect(history).toContainText(`Test group ${batch}, part 0.`);
		await expect(indicator).toBeInViewport();
		await expectChatEnd(history);
	}
	await expect(history).toContainText("Test group 14, part 17.");
	await expect(indicator).not.toBeAttached();
	await expect(
		history.locator("[data-tool-group] > button[aria-expanded=false]"),
	).toHaveCount(13);
	await expect(history).toContainText("Test group 1, part 0.");
	await expectChatEnd(history);
});

test("chat scroll: wheel input over the workspace terminal and browser leaves chat follow alone", async ({
	page,
	request,
}) => {
	const input = await composer(page);
	await input.fill("workspace scrolling fixture");
	await input.press("Enter");
	const history = page.getByRole("region", { name: "Chat history" });
	const next = async (step: string) => {
		const response = await request.post(
			`${controlURL()}/release-task?name=${step}`,
		);
		expect(response.ok()).toBe(true);
		await expect(history).toContainText(`After ${step}.`);
	};
	await expect(history).toContainText("Before opening workspace.");
	await expectChatEnd(history);
	await openNewTerminal(page);
	const screen = workspacePanel(page).locator("[data-terminal]:visible");
	try {
		await screen.click();
		await page.keyboard.type('seq 1 200; echo scroll""-ready');
		await page.keyboard.press("Enter");
		const rows = screen.locator("pre");
		await expect(rows).toContainText("scroll-ready");
		await screen.hover();
		// The terminal schedules its scroll range update after painting the
		// last row. Send wheel steps until the marker has actually left view.
		await expect
			.poll(async () => {
				await page.mouse.wheel(0, -450);
				return rows.textContent();
			})
			.not.toContain("scroll-ready");
		await next("terminal");
		await expectChatEnd(history);
	} finally {
		// Terminals live on the shared server across browser contexts.
		await page
			.locator('[data-center-tab^="terminal:"][aria-selected="true"]')
			.press("Delete");
		await expect(screen).toBeHidden();
	}

	await openView(page, "Browser");
	const panel = page.getByRole("tabpanel", { name: "Browser" });
	await expect(panel.getByText("Type a URL to open a site.")).toBeVisible();
	const address = panel.getByRole("textbox", { name: "Browser address" });
	await address.fill(`${controlURL()}/scout-scroll`);
	await address.press("Enter");
	const frame = panel.getByRole("img");
	await expect(frame).toHaveAttribute("alt", "Top of page");
	await frame.hover();
	await page.mouse.wheel(0, 800);
	await expect(frame).toHaveAttribute("alt", "Scrolled down");
	await page.mouse.wheel(0, -1800);
	await expect(frame).toHaveAttribute("alt", "Top of page");
	await page.mouse.wheel(0, -400);
	await next("browser");
	await expectChatEnd(history);

	await history.hover();
	await page.mouse.wheel(0, -380);
	const jump = page.getByRole("button", { name: /Jump to latest/ });
	await expect(jump).toBeVisible();
	const reading = await history.evaluate((el) => el.scrollTop);
	await frame.hover();
	await page.mouse.wheel(0, 900);
	await expect(frame).toHaveAttribute("alt", "Scrolled down");
	await next("reading");
	await expect(jump).toBeVisible();
	expect(await history.evaluate((el) => el.scrollTop)).toBe(reading);
	await jump.click();
	await expectChatEnd(history);
	await page.getByRole("button", { name: "Hide workspace" }).click();
	await next("closing");
	await expect(history.locator("[data-chat-working]")).not.toBeAttached();
	await expectChatEnd(history);
});

test("Computer shares a macOS selection once input is allowed", async ({
	page,
}) => {
	const requests: unknown[] = [];
	let cancelled = false;
	let checks = 0;
	let send: (message: unknown) => void = () => {};
	let screenshot = () => {};
	const target = "Notes — Draft";
	await page.routeWebSocket(/\/computer(?:\?|$)/, (socket) => {
		send = (msg) => socket.send(JSON.stringify(msg));
		screenshot = () =>
			socket.send(
				Buffer.from(
					"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=",
					"base64",
				),
			);
		socket.onMessage((data) => {
			const msg = JSON.parse(String(data));
			requests.push(msg);
			if (msg.type === "pick" && !cancelled) {
				cancelled = true;
				send({ status: "cancelled" });
				return;
			}
			// The first check after a grant still fails, as when the user
			// returns before enabling the app.
			if (msg.type === "pick" || ++checks < 2) {
				send({
					status: "blocked",
					target,
					kind: "window",
					access: { panel: "Accessibility", app: "Notes", control: false },
				});
				return;
			}
			send({ status: "shared", target, kind: "window", time: at(0) });
			screenshot();
		});
		send({ status: "ready" });
	});
	const at = (second: number) =>
		new Date(Date.UTC(2026, 0, 2, 10, 0, second)).toISOString();
	await composer(page);
	await openView(page, "Computer");
	const panel = page.getByRole("tabpanel", { name: "Computer" });
	const button = (name: string) =>
		panel.getByRole("button", { name, exact: true });
	const sharing = page.getByRole("tab", { name: /Computer, Sharing/ });
	const choose = button("Choose window or display");
	await expect(choose).toBeEnabled();
	await expect(
		panel.getByRole("note", { name: "Before you share" }),
	).toContainText("Wingman gets full control of what you share");
	expect(requests).toHaveLength(0);
	// Cancelling in macOS returns to the same choice.
	await choose.click();
	await expect(choose).toBeEnabled();
	expect(requests).toEqual([{ type: "pick" }]);
	await choose.click();
	await expect(panel.getByText(target)).toBeVisible();
	await expect(panel.getByText("Accessibility")).toBeVisible();
	await expect(sharing).toHaveCount(0);
	await page.evaluate(() => window.dispatchEvent(new Event("focus")));
	await expect.poll(() => checks).toBe(1);
	await button("Check again").click();
	await expect(sharing).toBeVisible();

	const history = panel.getByRole("region", { name: "History" });
	const marks = panel.locator("[data-computer-mark]");
	const look = {
		id: "look",
		time: at(1),
		target,
		steps: [{ type: "screenshot", label: "Take screenshot" }],
	};
	send({ status: "running", ...look });
	await expect(panel.getByText("Looking at the screen")).toBeVisible();
	send({ status: "done", ...look, index: 1 });
	screenshot();
	await expect(history.getByText("On screen now")).toBeVisible();
	const act = {
		id: "act",
		time: at(2),
		target,
		steps: [
			{ type: "click", label: "Click", points: [[0.25, 0.5]] },
			{
				type: "drag",
				label: "Drag",
				points: [
					[0.25, 0.5],
					[0.75, 0.5],
				],
			},
			{ type: "keypress", label: "Press", keys: ["cmd", "a"] },
			{ type: "type", label: "Type 3 characters" },
		],
	};
	send({ status: "running", ...act, index: 1 });
	await expect(marks).toHaveCount(2);
	await expect(panel.locator('li[aria-current="step"]').first()).toHaveText(
		/Drag/,
	);
	const pointer = panel.locator("[data-computer-pointer]");
	await expect(pointer).toHaveAttribute("style", /left: 75%; top: 50%/);
	send({ status: "done", ...act, index: 4 });
	screenshot();
	await expect(marks).toHaveCount(0);
	await expect(pointer).toHaveAttribute("style", /left: 75%; top: 50%/);
	await expect(history.getByText("⌘")).toBeVisible();
	await expect(history.getByText("Type 3 characters")).toBeVisible();

	// An earlier step shows the screenshot it was aimed at.
	await button("Previous screenshot").click();
	await expect(marks).toHaveCount(2);
	await expect(pointer).toHaveCount(0);
	send({
		status: "failed",
		id: "lost",
		time: at(3),
		target,
		steps: [act.steps[0]],
		error: "target changed after 0 actions",
	});
	await expect(
		history.getByText("target changed after 0 actions"),
	).toBeVisible();
	await expect(marks).toHaveCount(2);
	await button("Back to live").click();
	await expect(marks).toHaveCount(1);

	// Stopping ends control and keeps the history.
	await button("Stop").click();
	await expect(choose).toBeEnabled();
	await expect(sharing).toHaveCount(0);
	await history
		.getByRole("button", { name: /^Show screenshot from/ })
		.last()
		.click();
	await expect(marks).toHaveCount(2);
	await button("Close").click();
	await expect(choose).toBeEnabled();
});

test("Computer view only promises no control", async ({ page }) => {
	await page.routeWebSocket(/\/computer(?:\?|$)/, (socket) =>
		socket.send(JSON.stringify({ status: "ready", viewOnly: true })),
	);
	await composer(page);
	await openView(page, "Computer");
	const panel = page.getByRole("tabpanel", { name: "Computer" });
	await expect(panel.getByText("View only", { exact: true })).toBeVisible();
	await expect(panel.getByText("Wingman sees what you share")).toBeVisible();
	await expect(panel.getByText("Takes screenshots")).toBeVisible();
	await expect(panel.getByText("Types and uses shortcuts")).toHaveCount(0);
});

test("Computer offers displays and windows with previews once the screen is visible", async ({
	page,
}) => {
	const requests: unknown[] = [];
	await page.routeWebSocket(/\/computer(?:\?|$)/, (socket) => {
		const send = (msg: unknown) => socket.send(JSON.stringify(msg));
		socket.onMessage((data) => {
			const msg = JSON.parse(String(data));
			requests.push(msg);
			if (msg.type === "pick")
				send({
					status: "blocked",
					access: { panel: "Screen Recording", control: false, screen: true },
				});
			if (msg.type === "check")
				send({
					status: "choose",
					sources: [
						{
							kind: "display",
							title: "Display 1 (main)",
							detail: "1920 × 1080",
						},
						{
							kind: "window",
							title: "Budget 2027.xlsx",
							detail: "Microsoft Excel",
							image: previewImage,
						},
						{ kind: "window", title: "Notes", detail: "Notepad" },
					],
				});
		});
		send({ status: "ready" });
	});
	await composer(page);
	const previewImage = await page.evaluate(() => {
		const canvas = document.createElement("canvas");
		canvas.width = 480;
		canvas.height = 270;
		const context = canvas.getContext("2d")!;
		context.fillStyle = "#1d6f42";
		context.fillRect(0, 0, 480, 270);
		return canvas.toDataURL("image/jpeg").split(",")[1];
	});
	await openView(page, "Computer");
	const panel = page.getByRole("tabpanel", { name: "Computer" });
	const choose = panel.getByRole("button", {
		name: "Choose window or display",
	});
	const check = panel.getByRole("button", { name: "Check again" });
	await choose.click();
	await expect(panel.getByText(/see your screen yet/)).toBeVisible();
	await panel.getByRole("button", { name: "Use the macOS picker" }).click();
	await expect(panel.getByText("Choose in the picker…")).toBeVisible();
	await panel.getByRole("button", { name: "Cancel" }).click();
	await choose.click();
	await check.click();
	const windows = panel.getByRole("region", { name: "Windows" });
	await expect(windows.getByRole("button")).toHaveCount(2);
	await expect(
		panel.getByRole("region", { name: "Displays" }).getByRole("button"),
	).toHaveText(/Display 1 \(main\)\s*1920 × 1080/);
	const preview = windows.locator("img");
	await expect
		.poll(() => preview.evaluate((img: HTMLImageElement) => img.naturalWidth))
		.toBe(480);
	await windows.getByRole("button", { name: /Budget 2027/ }).click();
	await expect(windows.getByRole("button", { name: /Notes/ })).toBeDisabled();
	expect(requests).toEqual([
		{ type: "pick" },
		{ type: "system" },
		{ type: "pick" },
		{ type: "check" },
		{ type: "choose", source: 1 },
	]);
});

test("Computer controls a picked display until stopped and keeps its history", async ({
	page,
}) => {
	const chat = await composer(page);
	await openView(page, "Computer");
	const panel = page.getByRole("tabpanel", { name: "Computer" });
	const history = panel.getByRole("region", { name: "History" });
	const choose = panel.getByRole("button", {
		name: "Choose window or display",
	});
	const sharing = page.getByRole("tab", { name: /Computer, Sharing/ });
	const loaded = (image: Locator) =>
		expect
			.poll(() =>
				image.evaluate((img) => (img as HTMLImageElement).naturalWidth),
			)
			.toBeGreaterThan(0);
	await expect(history).toHaveCount(0);
	// The fixture display already allows input, so the pick starts sharing.
	await choose.click();
	const frame = panel.getByRole("img", { name: "Latest computer screenshot" });
	await loaded(frame);
	await expect(sharing).toBeVisible();
	await chat.fill("computer use fixture");
	await chat.press("Enter");
	await expect(
		page.getByText("Saw the updated form.", { exact: true }),
	).toBeVisible();
	await expect(history.getByText("Type 3 characters")).toBeVisible();
	await expect(panel).not.toContainText("abc");
	await panel.getByRole("button", { name: "Enlarge screenshot" }).click();
	const zoom = page.getByRole("dialog", { name: "Latest computer screenshot" });
	await expect(zoom).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(zoom).toHaveCount(0);
	// Hiding the workspace keeps control, so its tab still says so.
	await page.getByRole("button", { name: "Hide workspace" }).click();
	await openWorkspace(page);
	await expect(sharing).toBeVisible();

	await panel.getByRole("button", { name: "Stop" }).click();
	await expect(frame).toHaveCount(0);
	await expect(choose).toBeEnabled();
	await expect(sharing).toHaveCount(0);
	await chat.fill("check computer use fixture again");
	await chat.press("Enter");
	await expect(
		page.getByText("No computer shared.", { exact: true }),
	).toBeVisible();

	// The session keeps the steps and their screenshots.
	await page.reload();
	await expect(
		page.getByText("No computer shared.", { exact: true }),
	).toBeVisible();
	await openView(page, "Computer");
	await expect(choose).toBeEnabled();
	await expect(history.getByText("Type 3 characters")).toBeVisible();
	await history
		.getByRole("button", { name: /^Show screenshot from/ })
		.last()
		.click();
	await loaded(panel.getByRole("img", { name: /^Computer screenshot from/ }));
	await expect(panel.locator("[data-computer-mark]")).toHaveCount(1);
	await expect(panel).not.toContainText("abc");
	const results = await new AxeBuilder({ page })
		.include('[role="tabpanel"][aria-label="Computer"]')
		.analyze();
	expect(results.violations).toEqual([]);
});

test("Scout browser shares the rendered tab only while open", async ({
	page,
}) => {
	const chat = await composer(page);
	const menu = await openWorkspaceMenuViews(page);
	await menu.getByRole("menuitem", { name: "Browser", exact: true }).click();
	const panel = page.getByRole("tabpanel", { name: "Browser" });
	await expect(panel.getByText("Type a URL to open a site.")).toBeVisible();
	const address = panel.getByRole("textbox", { name: "Browser address" });
	await address.fill(`${controlURL()}/scout-test`);
	await address.press("Enter");
	const frame = panel.getByRole("img");
	await expect(frame).toHaveAttribute("alt", "Scout fixture");
	await expect(panel.getByText("No agent access")).toHaveCount(0);
	await expect
		.poll(() => frame.evaluate((img) => (img as HTMLImageElement).naturalWidth))
		.toBeGreaterThan(0);
	await frame.click({ position: { x: 30, y: 20 } });
	await page.keyboard.type("abc");
	await expect(frame).toHaveAttribute("alt", "Typed abc");
	await page.getByRole("button", { name: "Enter fullscreen" }).click();
	await expect(chat).toBeHidden();
	await page.getByRole("button", { name: "Hide workspace" }).click();
	await expect(chat).toBeVisible();
	await openWorkspace(page);
	await expect(frame).toHaveAttribute("alt", "Typed abc");

	await chat.fill("scout tab fixture");
	await chat.press("Enter");
	await expect(
		page.getByText("Saw the form and navigated.", { exact: true }),
	).toBeVisible();
	await expect(frame).toHaveAttribute("alt", "Agent visit");
	await expect(address).toHaveValue(`${controlURL()}/scout-done`);
	const ownerURL = page.url();
	await openNewChat(page);
	await expect(chat).toHaveValue("");
	await expect(panel.getByRole("button", { name: /Shared with/ })).toHaveCount(
		0,
	);
	await openSessions(page);
	await sessionsPanel(page)
		.getByText("scout tab fixture", { exact: true })
		.click();
	await expect(page).toHaveURL(ownerURL);
	await expect(frame).toHaveAttribute("alt", "Agent visit");
	await panel.getByRole("button", { name: "Back", exact: true }).click();
	await expect(address).toHaveValue(`${controlURL()}/scout-test`);
	await page.getByRole("tab", { name: /^Browser/ }).press("Delete");
	await expect(panel).toHaveCount(0);
	await chat.fill("check scout tab fixture again");
	await chat.press("Enter");
	await expect(
		page.getByText("No browser available.", { exact: true }),
	).toBeVisible();
});

test("runs a command in a terminal tab", async ({ page }) => {
	await composer(page);

	await openNewTerminal(page);

	const screen = page.locator("[data-terminal]");
	await expect(screen).toBeVisible();
	await screen.click();

	await page.keyboard.type('echo term""-e2e-ok');
	await page.keyboard.press("Enter");

	await expect(page.locator("[data-terminal] pre").first()).toContainText(
		"term-e2e-ok",
		{ timeout: 15_000 },
	);

	await page.getByRole("button", { name: "Enter fullscreen" }).click();
	await expect(
		page.getByRole("region", { name: "Session", exact: true }),
	).toBeHidden();
	await expect(screen).toBeVisible();
	await expect(page.locator("[data-terminal] textarea").first()).toBeFocused();
	await page.getByRole("button", { name: "Exit fullscreen" }).click();
	await page.getByRole("button", { name: "Hide workspace" }).click();
	await expect(screen).toBeHidden();
	await openWorkspace(page);
	await expect(page.locator("[data-terminal] pre").first()).toContainText(
		"term-e2e-ok",
	);
	await screen.click();
	await page.keyboard.type("printf '\\033]0;e2e-title\\007'; sleep 3");
	await page.keyboard.press("Enter");
	const terminalTab = page.getByRole("tab", { name: /^e2e-title\./ });
	await expect(terminalTab).toBeVisible({ timeout: 15_000 });

	await expect(page.getByTitle("Hide terminal", { exact: true })).toHaveCount(
		0,
	);

	await screen.click();
	await page.keyboard.type("echo terminal-close-$((20+22))");
	await page.keyboard.press("Enter");
	await expect(page.locator("[data-terminal] pre").first()).toContainText(
		"terminal-close-42",
	);
	await terminalTab.press("Delete");
	await expect(terminalTab).toBeHidden();
	await expect(
		page.getByRole("dialog", { name: "Terminate terminal?" }),
	).toHaveCount(0);

	const remainingTerminals = page.locator('[data-center-tab^="terminal:"]');
	for (
		let remaining = await remainingTerminals.count();
		remaining > 0;
		remaining--
	) {
		await remainingTerminals.first().click();
		await remainingTerminals.first().press("Delete");
		await expect(remainingTerminals).toHaveCount(remaining - 1);
	}
});

test("starts the shell at the size of a narrow terminal pane", async ({
	page,
}) => {
	await page.setViewportSize({ width: 900, height: 700 });
	let launch: { cols: number; rows: number } | undefined;
	page.on("websocket", (socket) => {
		if (!/\/ahp\?/.test(socket.url())) return;
		socket.on("framesent", ({ payload }) => {
			const message = JSON.parse(payload.toString());
			if (message.method === "createTerminal") launch = message.params;
		});
	});
	await composer(page);
	await openNewTerminal(page);
	const screen = page.locator("[data-terminal]:visible");
	await expect(screen.locator("textarea")).toBeFocused();
	await page.keyboard.type('echo "terminal-size-$(stty size)"');
	await page.keyboard.press("Enter");
	const rows = screen.locator("pre");
	await expect(rows).toContainText(/terminal-size-\d+ \d+/);
	// zsh writes a whole row to detect partial lines before its first prompt.
	// Starting at 80 columns and resizing afterwards leaves a stray % behind.
	expect(launch?.cols).toBeLessThan(80);
	await expect(rows).toContainText(
		`terminal-size-${launch?.rows} ${launch?.cols}`,
	);
	await page
		.locator('[data-center-tab^="terminal:"][aria-selected="true"]')
		.press("Delete");
	await expect(page.locator('[data-center-tab^="terminal:"]')).toHaveCount(0);
});

test("closing a terminal while its shell starts disposes it", async ({
	page,
}) => {
	let start: (() => void) | undefined;
	let disposed = false;
	await page.routeWebSocket(/\/ahp(?:\?|$)/, (socket) => {
		const server = socket.connectToServer();
		socket.onMessage((data) => {
			const { method } = JSON.parse(data.toString());
			if (method === "createTerminal") {
				start = () => server.send(data);
				return;
			}
			if (method === "disposeTerminal") disposed = true;
			server.send(data);
		});
	});
	await composer(page);
	await openNewTerminal(page);
	await expect.poll(() => !!start).toBe(true);
	const tab = page.locator('[data-center-tab^="terminal:"]');
	await tab.press("Delete");
	start!();
	await expect.poll(() => disposed).toBe(true);
	await expect(tab).toHaveCount(0);
});

test("terminal reconnect restores scrollback, Find and input", async ({
	page,
}) => {
	let connections = 0;
	let disconnect = () => {};
	let panes = 0;
	let disconnectPane = () => {};
	await page.routeWebSocket(/\/api\/terminal(?:\?|$)/, (socket) => {
		panes++;
		socket.connectToServer();
		disconnectPane = () =>
			socket.close({ code: 1012, reason: "pane interrupted" });
	});
	await page.routeWebSocket(/\/ahp(?:\?|$)/, (socket) => {
		connections++;
		socket.connectToServer();
		disconnect = () =>
			socket.close({ code: 1012, reason: "connection interrupted" });
	});
	await composer(page);
	await openNewTerminal(page);
	const screen = page.locator("[data-terminal]:visible");
	await screen.click();
	await page.keyboard.type('echo reconnect""-before');
	await page.keyboard.press("Enter");
	const rows = page.locator("[data-terminal] pre:visible");
	await expect(rows).toContainText("reconnect-before");
	const initialConnections = connections;
	expect(initialConnections).toBeGreaterThan(0);
	disconnect();
	await expect.poll(() => connections).toBeGreaterThan(initialConnections);
	await expect(page.getByText("Reconnecting terminal…")).toHaveCount(0);
	await expect(rows).toContainText("reconnect-before");
	expect((await rows.innerText()).match(/reconnect-before/g)).toHaveLength(1);

	// The pane connection can also restart independently of the shell.
	await screen.click({ button: "right" });
	await page.getByRole("menuitem", { name: /^Find/ }).click();
	const find = page.getByRole("search");
	await find.getByRole("textbox").fill("reconnect-");
	await expect(find.getByRole("status")).toHaveText("1 of 1");
	const initialPanes = panes;
	disconnectPane();
	await expect.poll(() => panes).toBeGreaterThan(initialPanes);
	await screen.click();
	await page.keyboard.type('echo reconnect""-after');
	await page.keyboard.press("Enter");
	await expect(rows).toContainText("reconnect-after");
	await expect(find.getByRole("status")).toHaveText(/[12] of 2/);
	await page
		.locator('[data-center-tab^="terminal:"][aria-selected="true"]')
		.press("Delete");
	await expect(page.locator('[data-center-tab^="terminal:"]')).toHaveCount(0);
});

test("terminals share the workspace tab strip and keep independent scrollback", async ({
	page,
}) => {
	await composer(page);
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	await palette.getByRole("combobox", { name: "Search" }).fill("terminal");
	await expect(
		palette.getByRole("option", { name: /New Terminal/ }),
	).toHaveCount(1);
	await expect(
		palette.getByRole("option", { name: /Show Terminal/ }),
	).toHaveCount(0);
	await palette.getByRole("option", { name: /New Terminal/ }).click();
	const tabs = page
		.getByRole("tablist", { name: "Workspace tabs" })
		.locator('[data-center-tab^="terminal:"]');
	const visible = workspacePanel(page).locator("[data-terminal] pre:visible");
	await expect(tabs).toHaveCount(1);
	await expect(visible).toHaveCount(1);
	await expect(page.locator("[data-terminal] textarea:visible")).toBeFocused();
	await page.keyboard.type("echo answer-$((6*7))");
	await page.keyboard.press("Enter");
	await expect(visible).toContainText("answer-42");
	await openNewTerminal(page);
	await expect(tabs).toHaveCount(2);
	await expect(tabs.last()).toHaveAttribute("aria-selected", "true");
	await expect(visible).not.toContainText("answer-42");
	await tabs.first().click();
	await expect(visible).toContainText("answer-42");
	await tabs.last().press("Delete");
	await expect(tabs).toHaveCount(1);
	await tabs.first().press("Delete");
	await expect(tabs).toHaveCount(0);
});

test("macOS terminal Find takes focus again and selects the query", async ({
	page,
}) => {
	await page.setViewportSize({ width: 900, height: 700 });
	await page.addInitScript(() => {
		Object.defineProperty(navigator, "platform", { value: "MacIntel" });
	});
	await composer(page);
	await openNewTerminal(page);
	const screen = page.locator("[data-terminal]:visible");
	await expect(screen.locator("textarea")).toBeFocused();
	await page.keyboard.type("clear; printf 'found-%s\\n' first second third");
	await page.keyboard.press("Enter");
	await expect(screen.locator("pre")).toContainText("found-third");
	const find = page.getByRole("search");
	const query = find.getByRole("textbox", { name: "Find in terminal" });
	await page.keyboard.press("Meta+f");
	await expect(query).toBeFocused();
	// The first match must remain visible even in a narrow split.
	const bar = (await find.boundingBox())!;
	expect(bar.y + bar.height).toBeLessThanOrEqual(
		(await screen.boundingBox())!.y,
	);
	await query.fill("found-");
	await expect(find.getByRole("status")).toHaveText("3 of 3");
	await page.keyboard.press("Meta+g");
	await expect(find.getByRole("status")).toHaveText("1 of 3");
	await page.keyboard.press("Meta+Shift+g");
	await expect(find.getByRole("status")).toHaveText("3 of 3");
	await screen.click();
	await page.keyboard.press("Meta+f");
	await expect(query).toBeFocused();
	await page.keyboard.type("first");
	await expect(query).toHaveValue("first");
	await expect(find.getByRole("status")).toHaveText("1 of 1");
	await page.keyboard.press("Meta+f");
	await page.keyboard.type("second");
	await expect(query).toHaveValue("second");
	await page.keyboard.press("Escape");
	await expect(find).toHaveCount(0);
	await expect(screen.locator("textarea")).toBeFocused();
	await page
		.locator('[data-center-tab^="terminal:"][aria-selected="true"]')
		.press("Delete");
	await expect(page.locator('[data-center-tab^="terminal:"]')).toHaveCount(0);
});

test("finds, selects and copies in a terminal", async ({ page, context }) => {
	const browser = context.browser()!.browserType().name();
	if (browser === "chromium")
		await context.grantPermissions(["clipboard-read", "clipboard-write"]);
	await page.emulateMedia({ colorScheme: "dark" });
	await composer(page);
	// A server of one project refuses requests that do not name its instance.
	const view = page.waitForEvent("websocket", (socket) =>
		/\/api\/terminal\?instance=./.test(socket.url()),
	);
	const module = page.waitForRequest(/\/api\/terminal\/pane\.js\?instance=./);
	await openNewTerminal(page);
	await Promise.all([view, module]);
	const screen = page.locator("[data-terminal]:visible");
	const rows = screen.locator("pre");
	await expect(screen).toHaveCSS("background-color", "rgb(25, 25, 25)");
	await page.emulateMedia({ colorScheme: "light" });
	await expect(screen).toHaveCSS("background-color", "rgb(255, 255, 255)");
	// Keys that come before the shell's output do not get lost.
	await page.keyboard.type("clear; seq 1 300 | sed 's/^/needle-/'");
	await page.keyboard.press("Enter");
	await expect(rows).toContainText("needle-300");
	await expect(rows).not.toContainText("needle-123");

	const menu = page.getByRole("menu", { name: "Terminal" });
	await screen.click({ button: "right" });
	await expect(menu.getByRole("menuitem", { name: /^Copy/ })).toBeDisabled();
	await menu.getByRole("menuitem", { name: /^Find/ }).click();
	const find = page.getByRole("search");
	const query = find.getByRole("textbox", { name: "Find in terminal" });
	await expect(query).toBeFocused();
	await query.fill("needle-12\\d$");
	await expect(find.getByRole("status")).toHaveText("0 of 0");
	await find.getByRole("button", { name: "Use regular expression" }).click();
	await expect(find.getByRole("status")).toHaveText("10 of 10");
	await expect(rows).toContainText("needle-129");
	await query.press("Enter");
	await expect(find.getByRole("status")).toHaveText("9 of 10");
	await query.fill("(");
	await expect(find.getByRole("status")).toHaveText("Invalid");
	await query.fill("no-such-match");
	await expect(find.getByRole("status")).toHaveText("0 of 0");
	await query.press("Escape");
	await expect(find).toHaveCount(0);
	await expect(screen.locator("textarea")).toBeFocused();

	// A double click selects a word.
	await page.keyboard.type("clear; printf 'copied-%s\\n' word");
	await page.keyboard.press("Enter");
	await expect(rows).toContainText("copied-word");
	await screen.dblclick({ position: { x: 30, y: 18 } });
	await screen.click({ button: "right", position: { x: 30, y: 18 } });
	await menu.getByRole("menuitem", { name: /^Copy/ }).click();
	await expect(menu).toHaveCount(0);
	if (browser === "chromium")
		await expect
			.poll(() => page.evaluate(() => navigator.clipboard.readText()))
			.toBe("copied-word");
	await page
		.locator('[data-center-tab^="terminal:"][aria-selected="true"]')
		.press("Delete");
	await expect(page.locator('[data-center-tab^="terminal:"]')).toHaveCount(0);
});

test("follows the system theme in browser previews", async ({ page }) => {
	await page.emulateMedia({ colorScheme: "dark" });
	await composer(page);
	await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
	const favicon = page.locator('link[rel="icon"]');
	await expect(favicon).toHaveAttribute("href", "/wingman.png");
	expect(
		await favicon.evaluate(async (link: HTMLLinkElement) => {
			const icon = new Image();
			icon.src = link.href;
			await icon.decode();
			return icon.naturalWidth;
		}),
	).toBe(512);

	await openFiles(page);
	await page.getByRole("treeitem", { name: /theme-preview\.html/ }).click();
	await page.getByTitle("Show browser preview").click();
	const preview = page.getByTitle("Preview of theme-preview.html");
	await expect(preview).toBeVisible();
	await expect(preview).toHaveCSS("color-scheme", "dark");

	await page.emulateMedia({ colorScheme: "light" });
	await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
	await expect(preview).toHaveCSS("color-scheme", "light");
	await expect(favicon).toHaveAttribute("href", "/wingman.png");
	await page.reload();
	await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
});

test("renders markdown files in a browser preview", async ({ page }) => {
	await composer(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: /readme-preview\.md/ }).click();

	const preview = page.getByRole("article", {
		name: "Preview of readme-preview.md",
	});
	await expect(preview).toBeVisible();
	await expect(
		preview.getByRole("heading", { name: "Markdown preview" }),
	).toBeVisible();
	await expect(preview.getByText("Rendered in the browser.")).toBeVisible();

	await page.getByTitle("Show source").click();
	await expect(page.locator("[data-source-view]")).toBeVisible();
});

test("previews raster images at their intrinsic size and renders SVG", async ({
	page,
}) => {
	await composer(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: /pixel\.png/ }).click();
	const pixel = page.getByRole("img", { name: "pixel.png" });
	await expect(pixel).toBeVisible();
	await expect(pixel).toHaveJSProperty("naturalWidth", 1);
	await expect.poll(() => pixel.evaluate((image) => image.clientWidth)).toBe(1);

	await page.getByRole("treeitem", { name: /logo-preview\.svg/ }).click();
	const svg = page.getByRole("img", { name: "logo-preview.svg" });
	await expect(svg).toBeVisible();
	await expect(svg).toHaveJSProperty("naturalWidth", 40);
	await page.getByTitle("Show source").click();
	await expect(page.locator("[data-source-view]")).toBeVisible();
});

test("opens Office and PDF documents in the file tab", async ({ page }) => {
	await composer(page);
	await openFiles(page);
	const viewer = page.locator("[data-document-preview]");
	for (const [ext, first, second, control] of [
		["pptx", "Departures", "Arrivals", "Next slide"],
		["xlsx", "Oslo", "Bern", "Next sheet"],
		["docx", "Introduction", "Conclusion", "Next page"],
		["pdf", "Boarding", "", ""],
	]) {
		await page
			.getByRole("treeitem", { name: "preview." + ext, exact: true })
			.click();
		await expect(viewer).toContainText(first);
		await expect(viewer.locator("img").first()).toHaveJSProperty(
			"complete",
			true,
		);
		if (control) {
			await viewer.getByRole("button", { name: control }).click();
			await expect(viewer).toContainText(second);
			await expect(viewer).not.toContainText(first);
		}
	}
	await page
		.getByRole("treeitem", { name: "preview.rtf", exact: true })
		.click();
	await expect(page.getByText("Extracted text", { exact: true })).toBeVisible();
	await expect(
		page.getByText("Welcome to Wingman", { exact: true }),
	).toBeVisible();
});

test("virtualizes Parquet, CSV and JSON records through the last row", async ({
	page,
}) => {
	const files = new Map<string, string | Buffer>([
		[
			"large.parquet",
			await readFile("../../internal/parquet/testdata/pages.parquet"),
		],
		[
			"large.csv",
			'name;remark\r\nfirst;"multiline\r\nwith a ;"\r\n' +
				('middle;"' + "x".repeat(256) + '"\r\n').repeat(66000) +
				"last;done",
		],
		[
			"large.ndjson",
			'{"name":"first"}\n' +
				'{"name":"middle"}\n'.repeat(2200) +
				'{"name":"last","extra":42}',
		],
		[
			"large.json",
			'[{"name":"first"},' +
				'{"name":"middle"},'.repeat(1500) +
				'{"name":"last"}]',
		],
	]);
	try {
		for (const [name, data] of files)
			await writeFile(workspacePath(name), data);
		await composer(page);
		await openFiles(page);
		const table = page.locator("[data-table-preview]");
		for (const [name, rows, first, last] of [
			["large.parquet", 336776, "alpha", "omega"],
			["large.csv", 66002, "first", "last"],
			["large.ndjson", 2202, "first", "last"],
			["large.json", 1502, "first", "last"],
		] as const) {
			await page.getByRole("treeitem", { name, exact: true }).click();
			if (name === "large.json")
				await page.getByTitle("Show data preview").click();
			await expect(table.getByRole("table")).toHaveAttribute(
				"aria-rowcount",
				String(rows + 1),
			);
			await expect(
				table.getByRole("cell", { name: first, exact: true }),
			).toBeVisible();
			expect(await table.getByRole("row").count()).toBeLessThan(80);
			if (name === "large.csv")
				await expect(page.getByLabel("Separator")).toContainText(
					"Auto (Semicolon)",
				);
			await table.evaluate((el) => (el.scrollTop = el.scrollHeight));
			await expect(
				table.getByRole("cell", { name: last, exact: true }),
			).toBeVisible();
			if (name === "large.ndjson")
				await expect(table.getByRole("cell", { name: "42" })).toBeVisible();
			await table.evaluate((el) => (el.scrollTop = 0));
			await expect(
				table.getByRole("cell", { name: first, exact: true }),
			).toBeVisible();
			if (name === "large.csv") {
				await page.getByTitle("Show source").click();
				await expect(page.locator("[data-source-view]")).toBeVisible();
				await page.getByRole("button", { name: "Next source block" }).click();
				await expect(
					page.getByRole("button", { name: "Previous source block" }),
				).toBeEnabled();
			}
		}
	} finally {
		for (const name of files.keys())
			await unlink(workspacePath(name)).catch(() => {});
	}
});

test("previews structured data and delimited tables", async ({ page }) => {
	await composer(page);

	await openFiles(page);
	for (const filename of [
		"data-preview.json",
		"data-preview.yaml",
		"data-preview.toml",
		"data-preview.xml",
	]) {
		await page.getByRole("treeitem", { name: filename }).click();
		await page.getByTitle("Show data preview").click();
		const preview = page.getByLabel(`Preview of ${filename}`);
		await expect(preview).toBeVisible();
		await expect(preview.getByText("project:")).toBeVisible();
		await expect(preview.getByText('"wingman"')).toBeVisible();
	}

	await page.getByRole("treeitem", { name: "data-preview.json" }).click();
	const structured = page.getByLabel("Preview of data-preview.json");
	await structured.getByRole("button", { name: "Graph" }).click();
	await expect(structured.getByText('"wingman"')).toBeVisible();
	await expect(structured.getByText('"preview"')).toBeVisible();
	await structured.getByTitle("Collapse features").click();
	await expect(structured.getByText('"preview"')).not.toBeVisible();
	await structured.getByTitle("Expand features").click();
	await expect(structured.getByText('"preview"')).toBeVisible();
	await structured.getByRole("button", { name: "Tree" }).click();
	await expect(structured.getByText("project:")).toBeVisible();

	for (const filename of ["data-preview.csv", "data-preview.tsv"]) {
		await page.getByRole("treeitem", { name: filename }).click();
		const preview = page.getByLabel(`Preview of ${filename}`);
		await expect(
			preview.getByRole("columnheader", { name: "name" }),
		).toBeVisible();
		await expect(
			preview.getByRole("cell", { name: "ready" }).first(),
		).toBeVisible();
		await preview.getByRole("button", { name: "name" }).click();
		await expect(
			preview.getByRole("columnheader", { name: "name" }),
		).toHaveAttribute("aria-sort", "ascending");
		await page.getByTitle("Show source").click();
		await expect(page.locator("[data-source-view]")).toBeVisible();
	}
});

test("uses accessible desktop panels and command navigation", async ({
	page,
}) => {
	await page.setViewportSize({ width: 720, height: 800 });
	await composer(page);

	await expect(workspacePanel(page)).toBeHidden();
	await expect(
		page.getByRole("button", { name: "Open workspace" }),
	).toBeVisible();
	await expect(page.getByRole("dialog", { name: "Sessions" })).toHaveCount(0);
	await expect(page.getByRole("dialog", { name: "Side panel" })).toHaveCount(0);

	await page.keyboard.press("Control+k");
	await expect(page.getByRole("dialog", { name: "Search" })).toBeVisible();
	const palette = page.getByRole("dialog", { name: "Search" });
	await expect(palette.getByRole("combobox", { name: "Search" })).toBeFocused();
	await expect(
		palette.getByText("Show sessions", { exact: true }),
	).toBeVisible();
	await expect(
		palette.getByText("Open workspace", { exact: true }),
	).toBeVisible();
	await expect(palette.getByText(/Move file and change lists/)).toHaveCount(0);
	await expect(
		palette.getByText(/^New Terminal(?: \(.+\))?$/).first(),
	).toBeVisible();
	await page.keyboard.press("Escape");

	const results = await new AxeBuilder({ page })
		.withTags(["wcag2a", "wcag2aa"])
		.analyze();
	expect(
		results.violations.filter(
			(violation) =>
				violation.impact === "serious" || violation.impact === "critical",
		),
	).toEqual([]);
});

test("recovers an unfinished response in another browser and after reload", async ({
	page,
	context,
}) => {
	const input = await composer(page);
	await input.fill("cancel this request");
	await input.press("Enter");
	await expect(
		page.getByText("Long-running work", { exact: true }),
	).toBeVisible();
	const observer = await context.newPage();
	await observer.goto(page.url());
	await expect(
		observer.getByText("Long-running work", { exact: true }),
	).toBeVisible();
	await page.reload();
	await expect(
		page.getByText("Long-running work", { exact: true }),
	).toBeVisible();
	await observer.getByTitle("Stop (Esc)").click();
	await expect(page.getByTitle("Stop (Esc)")).toHaveCount(0);
	await observer.close();
});

test("retries a lost input receipt without executing the input twice", async ({
	page,
	request,
}) => {
	const requestIDs: string[] = [];
	await loseFirstInputReceipt(page, requestIDs);
	const input = await composer(page);
	const before = await (
		await request.get(`${controlURL()}/model-stats`)
	).json();

	await input.fill("render markdown");
	await input.press("Enter");
	await expect(
		page.getByText("Input delivery was not confirmed", { exact: true }),
	).toBeVisible();
	await expect(input).toHaveValue("render markdown");
	await expect(
		page.getByRole("heading", { name: "Migration result" }),
	).toBeVisible();
	await input.press("Enter");
	await expect(input).toHaveValue("");
	expect(requestIDs).toHaveLength(2);
	expect(requestIDs[0]).toBe(requestIDs[1]);
	const after = await (await request.get(`${controlURL()}/model-stats`)).json();
	expect(after.requests - before.requests).toBe(1);
	await expect(
		page
			.getByRole("main")
			.locator("[data-entry-id]")
			.filter({ hasText: /^render markdown$/ }),
	).toHaveCount(1);
});

test("keeps unsent drafts available when the workspace instance changes", async ({
	page,
}) => {
	let changed = false;
	let closeConnection = () => {};
	await page.routeWebSocket(/\/ahp(?:\?|$)/, (socket) => {
		const server = socket.connectToServer();
		server.onMessage((wire) => {
			const message = JSON.parse(String(wire));
			if (changed && message.result?.snapshots)
				for (const snapshot of message.result.snapshots)
					if (snapshot.resource === "ahp-root://")
						snapshot.state._meta["wingman.workspace"].instanceId =
							"replacement";
			socket.send(JSON.stringify(message));
		});
		closeConnection = () => {
			socket.close();
			server.close();
		};
	});
	const input = await composer(page);
	await input.fill("Keep this unsent draft");
	changed = true;
	closeConnection();
	await expect(
		page.getByRole("button", { name: "Reload workspace" }),
	).toBeVisible();
	await expect(input).toHaveValue("Keep this unsent draft");
});

test("a new session keeps the backend of the previous session", async ({
	page,
}) => {
	(await ahpFixture(page)).agents.set("fixture", "Fixture");
	await mockSavedSessions(
		page,
		[
			{
				id: "saved",
				title: "Saved session",
				updated_at: new Date().toISOString(),
			},
		],
		[],
		"fixture",
		[{ id: "first", type: "user", content: "Keep the backend" }],
	);
	await page.goto("/fixture/saved");
	await expect(page.getByPlaceholder("Message Fixture…")).toBeVisible();
	await openNewChat(page);
	await expect(page).not.toHaveURL(/\/fixture\/saved$/);
	await expect(page.locator("[data-chat-composer]")).toHaveCount(1);
	await expect(
		page.getByPlaceholder("Message Fixture…").filter({ visible: true }),
	).toBeVisible();
});

test.describe("phone navigation", () => {
	test.use({
		viewport: { width: 390, height: 700 },
		hasTouch: true,
		isMobile: true,
	});

	test("section options open above the sessions dialog and use phone pickers", async ({
		settingsPage: page,
	}) => {
		await mockSavedSessions(page, [
			{
				id: "phone-filter",
				title: "Phone session",
				updated_at: new Date().toISOString(),
			},
		]);
		await composer(page);
		await page
			.getByRole("button", { name: "Show sessions", exact: true })
			.tap();
		const dialog = page.getByRole("dialog", {
			name: "Sessions",
			exact: true,
		});
		const button = dialog.getByRole("button", {
			name: "Filter and sort Today",
		});
		await expect(button).toHaveCSS("opacity", "1");
		await button.tap();
		const menu = page.getByRole("menu", { name: "Filter and sort Today" });
		await expectFloatingInViewport(page, menu);
		const picker = menu.getByRole("combobox", { name: "Group by" });
		// A native menu behind the modal backdrop is present but cannot be tapped.
		await picker.tap({ trial: true, timeout: 2000 });
		await picker.selectOption("none");
		await expect(menu).toBeHidden();
		await expect(
			dialog.getByRole("button", { name: "Filter and sort Sessions" }),
		).toBeVisible();
		await expect(dialog.getByText("Phone session")).toBeVisible();
		await expect(
			dialog.getByRole("button", { name: "Filter sessions" }),
		).toHaveCount(0);
		await dialog
			.getByRole("button", { name: "Filter and sort Sessions" })
			.tap();
		await page.getByRole("menuitem", { name: "View archived" }).tap();
		await expect(dialog.getByText("No archived sessions")).toBeVisible();
		await dialog.getByRole("button", { name: "Show all sessions" }).tap();
		await expect(dialog.getByText("Phone session")).toBeVisible();
	});

	test("opens workspace views with a single way back to the session on phones", async ({
		page,
	}) => {
		const input = await composer(page);
		const newSession = page.getByRole("button", {
			name: "New session",
			exact: true,
		});
		await expect(newSession).toHaveCount(0);
		await expect(page.locator("[data-session-title]")).toHaveCount(0);
		await input.fill("Mobile draft");
		await expect(newSession).toBeVisible();
		await page.getByRole("button", { name: "Open workspace" }).tap();
		await expect(input).toBeHidden();
		await expect(
			page
				.locator("[data-mobile-navigation]")
				.getByRole("button", { name: "New session" }),
		).toBeHidden();
		await expect(
			page.getByRole("button", { name: "Enter fullscreen" }),
		).toHaveCount(0);
		await expect(
			page.getByRole("button", { name: "Hide workspace" }),
		).toHaveCount(0);
		await page.getByRole("button", { name: "Files", exact: true }).tap();
		await page.getByRole("treeitem", { name: "editable.txt" }).tap();
		await expect(page.locator("[data-source-view]").first()).toBeVisible();
		await page.getByRole("button", { name: "Back to session" }).tap();
		await expect(input).toHaveValue("Mobile draft");
		await page.getByRole("button", { name: "Open workspace" }).tap();
		await expect(page.locator("[data-source-view]").first()).toBeVisible();
		await page.getByRole("button", { name: "Add workspace view" }).tap();
		const tools = page.getByRole("menu", { name: "Workspace views" });
		await expectFloatingInViewport(page, tools);
		await tools.getByRole("menuitem", { name: "Changes" }).tap();
		await expect(page.getByRole("tab", { name: /^Changes/ })).toBeInViewport();
		await page.getByRole("button", { name: "Back to session" }).tap();
		await expect(input).toHaveValue("Mobile draft");
	});

	test("keeps the same draft mounted across phone and desktop layouts", async ({
		page,
	}) => {
		await mockACPBackend(page);
		const input = await composer(page);
		await expect(page.locator("[data-mobile-navigation]")).toBeVisible();
		await expect(
			page.getByRole("tree", { name: "Workspace files" }),
		).not.toBeVisible();
		await expect(
			page.getByRole("combobox", { name: "Agent", exact: true }),
		).toBeVisible();
		await input.fill("Keep this draft through rotation and resizing");
		await input.evaluate((element) =>
			element.setAttribute("data-original-composer", "yes"),
		);
		expect(
			await input.evaluate((element) => getComputedStyle(element).fontSize),
		).toBe("16px");
		for (const width of [820, 1200, 390]) {
			await page.setViewportSize({ width, height: 700 });
			await expect(input).toHaveValue(
				"Keep this draft through rotation and resizing",
			);
			await expect(input).toHaveAttribute("data-original-composer", "yes");
			if (width <= 1024)
				await expect(page.locator("[data-mobile-navigation]")).toBeVisible();
			else {
				await expect(page.locator("[data-window-titlebar]")).toBeVisible();
				await expect(page.locator("[data-mobile-navigation]")).toHaveCount(0);
			}
		}
		const box = await input.boundingBox();
		expect(box!.x).toBeGreaterThanOrEqual(0);
		expect(box!.x + box!.width).toBeLessThanOrEqual(390);
		await page
			.getByRole("button", { name: "Show sessions", exact: true })
			.tap();
		await expect(
			page.getByRole("dialog", { name: "Sessions", exact: true }),
		).toBeVisible();
		await page
			.getByRole("button", { name: "Close sessions", exact: true })
			.tap();
		await expect(input).toHaveValue(
			"Keep this draft through rotation and resizing",
		);
	});

	test("search from the phone session list opens files and adds a line comment to the same draft", async ({
		page,
	}) => {
		const input = await composer(page);
		await input.fill("My mobile draft");
		await page
			.getByRole("button", { name: "Show sessions", exact: true })
			.tap();
		await page.getByRole("button", { name: "Search sessions" }).tap();
		const dialog = page.getByRole("dialog", { name: "Search", exact: true });
		await expect(dialog.getByRole("tab", { name: "Sessions" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		await expect(
			page.getByRole("dialog", { name: "Sessions", exact: true }),
		).toBeHidden();
		await dialog.getByRole("tab", { name: "Files" }).tap();
		await dialog.getByRole("combobox", { name: "Search" }).fill("editable.txt");
		await dialog
			.getByRole("option", { name: /editable.txt/ })
			.first()
			.tap();
		const file = page.locator('[data-source-view="editable.txt"]');
		await expect(file).toBeVisible();
		await file
			.getByRole("button", { name: "Add comment on line 1", exact: true })
			.tap();
		const comment = file.getByRole("textbox", {
			name: "Tell Wingman what to change",
		});
		await comment.fill("Check the first line");
		await comment.press("Enter");
		await expect(input).toBeVisible();
		await expect(input).toHaveValue("My mobile draft");
		await expect(
			page.locator("[data-chat-composer] [data-line-card]"),
		).toContainText("Check the first line");
	});

	test("switches agents and opens the selected agent's sessions without nested popups", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		fixture.agents.set("fixture", "Fixture");
		for (let index = 0; index < 20; index++)
			fixture.agents.set(`agent-${index}`, `Agent ${index}`);
		await mockSavedSessions(
			page,
			[
				{
					id: "phone-saved",
					title: "From another browser",
					updated_at: new Date().toISOString(),
				},
			],
			[],
			"fixture",
		);
		await composer(page);
		const picker = page.getByRole("combobox", { name: "Agent", exact: true });
		await expect(picker).toBeVisible();
		const box = await picker.boundingBox();
		expect(box!.height).toBeGreaterThanOrEqual(44);
		await picker.selectOption("fixture");
		await expect(page).toHaveURL(/\/fixture$/);
		await expect(picker).toHaveValue("fixture");
		await page
			.getByRole("button", { name: "Show sessions", exact: true })
			.tap();
		const dialog = page.getByRole("dialog", { name: "Sessions", exact: true });
		await expect(dialog).toBeVisible();
		await dialog.getByRole("button", { name: /^From another browser/ }).tap();
		await expect(dialog).not.toBeVisible();
		await expect(page).toHaveURL(
			new RegExp(
				`/fixture/${encodeURIComponent(canonicalChatURI("fixture", "phone-saved"))}$`,
			),
		);
		await expect(picker).toHaveValue("fixture");
		await expect(
			page.getByPlaceholder("Message Fixture…").filter({ visible: true }),
		).toBeVisible();
	});

	test("keeps model controls inside the viewport and above the chat", async ({
		page,
	}) => {
		await composer(page);
		const trigger = page.locator(
			'[data-composer-model] button[aria-haspopup="dialog"]',
		);
		await expect(trigger).toBeVisible();
		await trigger.tap();
		const picker = page.getByRole("dialog", {
			name: "Model and reasoning effort",
		});
		await expect(picker).toBeVisible();
		await expectFloatingInViewport(page, picker);
		expect(
			await picker.evaluate((element) => {
				const box = element.getBoundingClientRect();
				return element.contains(
					document.elementFromPoint(
						box.x + box.width / 2,
						box.y + box.height / 2,
					),
				);
			}),
		).toBe(true);
		await page.screenshot({
			path: test.info().outputPath("phone-model-picker.png"),
		});
		await page.keyboard.press("Escape");
		await expect(picker).not.toBeVisible();
	});
});

async function reviewActive(
	page: Page,
	entries: ChatEntry[] = [
		{
			id: "review-user",
			inputId: "review-input",
			type: "user",
			content: "Review and update the application",
		},
		{
			id: "review-reply",
			type: "assistant",
			content: "Working through the application.",
		},
	],
	prompts: PendingPrompt[] = [],
	pendingInputs: PendingTurnInput[] = [],
) {
	const id = "review-active";
	const fixture = await ahpFixture(page);
	const session = fixture.add(
		"wingman",
		{ id, title: "Review active turn", updated_at: "2026-09-13T00:00:00Z" },
		entries,
		"streaming",
	);
	session.prompts = prompts;
	session.pendingInputs = pendingInputs;
	const finish = () => {
		session.phase = "idle";
		fixture.publish(session);
	};

	const input = await composer(page);
	if (await page.locator("[data-mobile-navigation]").isVisible()) {
		await page
			.getByRole("button", { name: "Show sessions", exact: true })
			.click();
		await page
			.getByRole("dialog", { name: "Sessions", exact: true })
			.getByRole("button", { name: /^Review active turn/ })
			.click();
	} else {
		await openSessions(page);
		await sessionRow(page, id).click();
	}
	await expect(
		page.getByRole("button", { name: "Stop (Esc)", exact: true }),
	).toBeVisible();
	return {
		input,
		finish: () => finish(),
		disconnect: () => fixture.disconnect(),
	};
}

test("recovery: typing keeps the visible stop action", async ({ page }) => {
	const { input } = await reviewActive(page);
	await input.fill("Additional instructions");
	await expect(
		page.getByRole("button", { name: "Stop (Esc)", exact: true }),
	).toBeVisible();
	await expect(
		page.getByRole("button", { name: /Steer current turn/ }),
	).toBeVisible();
	await page.screenshot({
		path: test.info().outputPath("running-desktop.png"),
	});
});

test("recovery: finishing a turn preserves inline request focus", async ({
	page,
}) => {
	const { input, finish } = await reviewActive(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: /editable\.txt/ }).click();
	await expect(
		page.getByText("Working through the application.", { exact: true }),
	).toBeVisible();
	await expect(input).toBeVisible();
	await page
		.getByRole("button", { name: "Add comment on line 1", exact: true })
		.click();
	const box = page.getByRole("textbox", {
		name: "Tell Wingman what to change",
	});
	await box.fill("my pending request");
	finish();
	await expect(box).toBeFocused();
	await expect(box).toHaveValue("my pending request");
});

test.describe("recovery: phone", () => {
	test.use({
		viewport: { width: 390, height: 700 },
		hasTouch: true,
		isMobile: true,
	});
	test("shows the mobile running controls", async ({ page }) => {
		const { input } = await reviewActive(page);
		await input.fill("Additional instructions");
		await expect(
			page.getByRole("button", { name: "Stop (Esc)", exact: true }),
		).toBeVisible();
		await page.screenshot({
			path: test.info().outputPath("running-mobile.png"),
		});
	});
});

test("recovery: drafts survive reload with attachments and recover after switching sessions", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("Draft before reload");
	const attachment = page
		.locator("[data-chat-composer]")
		.getByRole("img", { name: "diagram.png" });
	await page.locator('[data-chat-composer] input[type="file"]').setInputFiles({
		name: "diagram.png",
		mimeType: "image/png",
		buffer: Buffer.from(pixelPNG, "base64"),
	});
	await expect(attachment).toHaveCount(1);
	await page.reload();
	await expect(input).toHaveValue("Draft before reload");
	await expect(attachment).toHaveCount(1);
	await openNewChat(page);
	await expect(input).toHaveValue("");
	await page.keyboard.press("Control+k");
	await page.getByRole("combobox", { name: "Search" }).fill("Recover draft");
	await page
		.getByRole("option", { name: /Recover draft: Draft before reload/ })
		.click();
	await expect(input).toHaveValue("Draft before reload");
	await expect(attachment).toHaveCount(1);
});

test("recovery: file viewing never loads editor workers", async ({ page }) => {
	const runtimes: string[] = [];
	page.on("request", (request) => {
		if (/\/assets\/(?:monacoRuntime\.js|workers\/)/.test(request.url())) {
			runtimes.push(request.url());
		}
	});
	await composer(page);
	// Network idleness proves preload did not just lag behind the first paint.
	await page.waitForLoadState("networkidle");
	expect(runtimes).toHaveLength(0);
	expect(
		await page.evaluate(() => typeof Reflect.get(window, "MonacoEnvironment")),
	).toBe("undefined");
	await openFiles(page);
	await page.getByRole("treeitem", { name: /editable\.txt/ }).click();
	await expect(page.locator("[data-source-view]").first()).toBeVisible();

	expect(runtimes).toHaveLength(0);
});
for (const unavailable of [false, true]) {
	test(`recovery: backup journals tolerate damaged data with IndexedDB ${unavailable ? "unavailable" : "available"}`, async ({
		page,
	}) => {
		const scope = await (await page.request.get("/api/workspace")).json();
		await page.addInitScript(
			({ workspace, unavailable }) => {
				const prefix = `wingman-pending-drafts:${workspace}:`;
				localStorage.setItem(prefix + "damaged", "invalid JSON");
				localStorage.setItem(
					prefix + "valid",
					JSON.stringify([
						null,
						{
							tab: {
								id: "draft:wingman:backup",
								type: "chat",
								label: "Agent",
								backendId: "wingman",
								sessionId: "",
							},
							content: {
								text: "Recovered from backup",
								files: [],
								images: [],
								editingQueueId: null,
							},
							open: true,
							updated: 1,
						},
					]),
				);
				if (unavailable)
					Object.defineProperty(window, "indexedDB", {
						get() {
							throw new Error("Draft storage unavailable");
						},
					});
			},
			{ workspace: scope.workspaceId, unavailable },
		);
		const input = await composer(page);
		await expect(input).toHaveValue("Recovered from backup");
		await input.fill("Newer work survives another reload");
		await page.reload();
		await expect(input).toHaveValue("Newer work survives another reload");
	});
}

test("recovery: long transcripts render a bounded window and jump to latest", async ({
	page,
}) => {
	const entries: ChatEntry[] = Array.from({ length: 1000 }, (_, index) => [
		{
			id: `u-${index}`,
			inputId: `input-${index}`,
			type: "user" as const,
			content: `Request number ${index}`,
		},
		{
			id: `a-${index}`,
			type: "assistant" as const,
			content: `Response number ${index}: ` + "Completed work. ".repeat(20),
		},
	]).flat();
	const { input } = await reviewActive(page, entries);
	const virtual = page.locator("[data-virtual-transcript]");
	await expect(virtual).toBeVisible();
	expect(await virtual.locator(":scope > [data-index]").count()).toBeLessThan(
		30,
	);
	const history = page.locator("[data-chat-history]").filter({ visible: true });
	await history.evaluate((element) => {
		element.scrollTop = 0;
		element.dispatchEvent(new Event("scroll"));
	});
	await expect(
		page.getByRole("button", { name: /Jump to latest/ }),
	).toBeVisible();
	await input.fill("Drafting while reading old output");
	await page.getByRole("button", { name: /Jump to latest/ }).click();
	await expectChatEnd(history);
	await expect(page.getByText(/Response number 999:/)).toBeInViewport();
	await expect(input).toHaveValue("Drafting while reading old output");
	expect(await virtual.locator(":scope > [data-index]").count()).toBeLessThan(
		30,
	);
});

test("recovery: turn review previews attributed edits and refuses a conflicting undo", async ({
	page,
}) => {
	let attempts = 0,
		undone = false;
	const review = () => ({
		id: "review-turn",
		inputId: "review-input",
		started: "2026-09-13T00:00:00Z",
		outcome: "completed",
		validation: "passed",
		untracked: true,
		uncertain: false,
		undone,
		files: [
			{
				path: "editable.txt",
				before: "original user work\n",
				after: "original user work plus agent change\n",
				beforeExists: true,
				afterExists: true,
				// The listing carries net line counts; the detail carries contents.
				added: 1,
				removed: 1,
			},
			{
				path: "dist/release.bin",
				movedFrom: "assets/release.bin",
				afterRef: { sha256: "a".repeat(64), size: 12 << 20 },
				beforeExists: false,
				afterExists: true,
				added: 0,
				removed: 0,
			},
			...["src/a.txt", "src/b.txt", "src/c.txt"].map((path) => ({
				path,
				before: "",
				after: "new\n",
				beforeExists: false,
				afterExists: true,
				added: 1,
				removed: 0,
			})),
		],
		checks: [
			{
				command: "go test ./...",
				workdir: "packages/frontend",
				outcome: "passed",
				exitCode: 0,
			},
		],
	});
	await page.route(
		new RegExp(
			`/chats/${encodeURIComponent(canonicalChatURI("wingman", "review-active"))}/reviews(?:/review-turn(?:/undo)?)?$`,
		),
		async (route) => {
			if (route.request().method() === "POST") {
				attempts++;
				if (attempts === 1)
					await route.fulfill({
						status: 409,
						body: "editable.txt changed after this turn; no files were changed",
					});
				else {
					undone = true;
					await route.fulfill({ status: 204 });
				}
			} else
				await route.fulfill({
					json: route.request().url().endsWith("/reviews")
						? [review()]
						: review(),
				});
		},
	);
	const { finish } = await reviewActive(page);
	finish();
	const card = page.locator("[data-turn-review]");
	await expect(card).toContainText("Changed 5 files");
	const finalFile = card.getByRole("button", { name: /c\.txt/ });
	await expect(finalFile).toHaveCount(0);
	await card.getByRole("button", { name: "Show 2 more" }).click();
	await expect(finalFile).toBeVisible();
	await card.getByRole("button", { name: "Show less" }).click();
	await expect(finalFile).toHaveCount(0);
	await expect(card).toContainText("Validation passed");
	await card.locator("summary").click();
	await expect(card).toContainText("exit 0");
	await expect(card).toContainText("packages/frontend");
	const changes = page.getByRole("region", { name: "Turn changes" });
	await expect(changes).toBeHidden();
	await card.getByRole("button", { name: /Changed 5 files.*\+4.*−1/ }).click();
	const current = changes.locator("[data-active-file-header]");
	const edited = changes.locator(
		'section[data-index]:has([data-compare-file="editable.txt"]) [data-diff-line="add"]',
	);
	await expect(current).toHaveAttribute("data-compare-file", "editable.txt");
	await expect(edited).toContainText("original user work plus agent change");
	await card.getByRole("button", { name: /release\.bin/ }).click();
	await expect(changes).toContainText("assets/release.bin → dist/release.bin");
	await expect(changes).toContainText("SHA-256 " + "a".repeat(64));
	await expect(current).toHaveAttribute(
		"data-compare-file",
		"dist/release.bin",
	);
	await expect(page.getByRole("tab", { name: /^Changes/ })).toHaveCount(1);
	await changes
		.getByRole("button", { name: "editable.txt", exact: true })
		.click();
	await expect(current).toHaveAttribute("data-compare-file", "editable.txt");
	await expect(edited).toBeVisible();
	await changes.getByRole("button", { name: "All changes" }).click();
	await expect(changes).toBeHidden();
	await card.getByRole("button", { name: /editable\.txt/ }).click();
	await expect(edited).toBeVisible();
	await card
		.getByRole("button", { name: "Undo tracked edits", exact: true })
		.click();
	await expect(
		page.getByText("Could not undo this turn", { exact: true }),
	).toBeVisible();
	await expect(
		card.getByRole("button", { name: "Undo tracked edits", exact: true }),
	).toBeEnabled();
	await card
		.getByRole("button", { name: "Undo tracked edits", exact: true })
		.click();
	await expect(
		card.getByRole("button", { name: "Edits undone", exact: true }),
	).toBeDisabled();
	expect(attempts).toBe(2);
});

test("recovery: disconnected workspace keeps drafting and loaded files usable", async ({
	page,
}) => {
	const { input, disconnect } = await reviewActive(page);
	await input.fill("Keep this draft");
	await openFiles(page);
	await page.getByRole("treeitem", { name: /editable\.txt/ }).dblclick();
	await expect(page.locator("[data-source-view]").first()).toBeVisible();
	disconnect();
	const warning = page.getByRole("status").filter({ hasText: "Reconnecting" });
	await expect(warning).toBeVisible();
	await expect(warning).toHaveText("ReconnectingRetry");
	await expect(
		warning.getByRole("button", { name: "Retry", exact: true }),
	).toBeVisible();
	await expect(page.locator("[data-code-rows]")).toContainText("original");
	await input.click();
	await expect(input).toHaveValue("Keep this draft");
	await input.fill("Continue drafting while disconnected");
	await expect(
		page.getByRole("button", { name: /Steer current turn/ }),
	).toBeDisabled();
	await expect(input).toHaveValue("Continue drafting while disconnected");
});

test("recovery: approval shortcuts require deliberate focus and preserve the composer", async ({
	page,
}) => {
	const replies: unknown[] = [];
	const fixture = await ahpFixture(page);
	fixture.onCommand = async (body) => {
		replies.push(body);
	};
	const { input } = await reviewActive(page, undefined, [
		{
			id: "approval",
			kind: "confirm",
			message: "Run the requested command in this workspace?",
		},
	]);
	const approval = page.getByRole("group", {
		name: "Approval required · Alt+A to focus",
	});
	await expect(approval).toBeVisible();
	await input.fill("My separate draft");
	await input.press("y");
	await expect(input).toHaveValue("My separate drafty");
	expect(replies).toHaveLength(0);
	await page.keyboard.press("Alt+a");
	await expect(approval).toBeFocused();
	await page.keyboard.press("y");
	await expect.poll(() => replies.length).toBe(1);
	expect(replies[0]).toMatchObject({
		type: "prompt_response",
		action: "accept",
		promptId: "approval",
	});
	await expect(input).toHaveValue("My separate drafty");
});

test.describe("recovery: touch approvals", () => {
	test.use({
		viewport: { width: 390, height: 700 },
		hasTouch: true,
		isMobile: true,
	});
	test("question card keeps navigation and the composer visible on a phone", async ({
		page,
	}) => {
		const { input } = await reviewActive(page, undefined, [
			{
				id: "touch",
				kind: "ask",
				message: "Choose an option",
				fields: [
					{
						name: "choice",
						title: "What should I work on?",
						enum: Array.from({ length: 12 }, (_, i) => "Task " + (i + 1)),
					},
					{ name: "note", title: "Any other details?" },
				],
			},
		]);
		const card = page.locator("[data-prompt]");
		await expect(
			page.locator("[data-mobile-navigation]").getByRole("status"),
		).toHaveText("Needs you");
		await expect(page.locator("[data-chat-working]")).toBeHidden();
		await expect(
			card.getByRole("button", { name: "Skip all" }),
		).toBeInViewport();
		await expect(input).toBeInViewport();
		await card.getByRole("button", { name: "Task 12" }).tap();
		await expect(
			card.getByRole("heading", { name: "Any other details?" }),
		).toBeInViewport();
		await card.getByRole("button", { name: "Previous question" }).tap();
		await expect(card.getByRole("button", { name: "Task 12" })).toHaveAttribute(
			"aria-pressed",
			"true",
		);
		await expect(card.getByRole("heading")).toBeInViewport();
	});
	test("keep approval targets at least 44 pixels tall", async ({ page }) => {
		await reviewActive(page, undefined, [
			{ id: "approval", kind: "confirm", message: "Run command?" },
		]);
		const buttons = page.locator("[data-prompt] button");
		expect(await buttons.count()).toBeGreaterThan(1);
		for (const button of await buttons.all()) {
			const bounds = await button.boundingBox();
			expect(bounds?.height).toBeGreaterThanOrEqual(44);
		}
	});
});

test("recovery: queue edits retain the separate composer draft through reload", async ({
	page,
}) => {
	const updates: unknown[] = [];
	const fixture = await ahpFixture(page);
	fixture.onCommand = async (body) => {
		updates.push(body);
	};
	const { input } = await reviewActive(
		page,
		undefined,
		[],
		[
			{
				id: "queued",
				state: "queued",
				intent: "follow_up",
				position: 1,
				text: "Queued task",
				files: [],
				images: [],
			},
		],
	);
	await input.fill("My separate unsent draft");
	await page
		.getByRole("button", { name: "Edit queued message", exact: true })
		.click();
	await expect(input).toHaveValue("Queued task");
	await input.fill("Updated queued task");

	await page.reload();
	await expect(input).toHaveValue("Updated queued task");
	await page
		.getByText("Editing queued message", { exact: true })
		.locator("..")
		.getByRole("button", { name: "Cancel", exact: true })
		.click();
	await expect(input).toHaveValue("My separate unsent draft");
	await page
		.getByRole("button", { name: "Edit queued message", exact: true })
		.click();
	await input.fill("Updated queued task");
	await input.press("Enter");
	await expect(input).toHaveValue("My separate unsent draft");
	expect(updates).toHaveLength(1);
	expect(updates[0]).toMatchObject({
		type: "queue_update",
		inputId: "queued",
		text: "Updated queued task",
	});
});

test("recovery: expanded tool output renders a bounded window", async ({
	page,
}) => {
	const output = Array.from(
		{ length: 5000 },
		(_, index) => `Output line ${index}: details`,
	).join("\n");
	await reviewActive(page, [
		{ id: "user", type: "user", content: "Inspect output" },
		{
			id: "large-tool",
			type: "tool",
			content: "",
			toolName: "exec",
			toolArgs: '{"command":"go test ./..."}',
			toolResult: output,
		},
	]);
	const entry = page.locator('[data-entry-id="large-tool"]');
	await page.locator("[data-tool-group] > button").click();
	await entry.getByRole("button", { expanded: false }).click();
	await entry.getByRole("button", { name: /Show all/ }).click();
	const virtual = entry.locator("[data-virtual-output]");
	await expect(virtual).toBeVisible();
	expect(await virtual.locator("[data-index]").count()).toBeLessThan(100);
	// With single-line rows the estimated range should agree with the measured
	// line height, including after a live change of code size.
	const checkRange = () =>
		expect
			.poll(() =>
				virtual.evaluate((el) => {
					const row = el.querySelector("[data-index]")!;
					return Math.abs(
						el.scrollHeight / 5000 - row.getBoundingClientRect().height,
					);
				}),
			)
			.toBeLessThan(0.02);
	await checkRange();
	await page.keyboard.press("Control+,");
	await page.getByLabel("Code font size").selectOption("18");
	await page.keyboard.press("Escape");
	await expect(virtual).toHaveCSS("font-size", "18px");
	await checkRange();
	await virtual.evaluate((element) => {
		element.scrollTop = element.scrollHeight;
	});
	await expect(
		virtual.getByText("Output line 4999: details", { exact: true }),
	).toBeInViewport();
	expect(await virtual.locator("[data-index]").count()).toBeLessThan(100);
});

test("holding Space dictates into the composer", async ({ page }) => {
	await prepareMicrophone(page);
	const input = await composer(page);
	await expect(input).toHaveAttribute("data-dictation", "idle");
	await input.fill("run");
	await input.press("End");

	await input.press("Space");
	await expect(input).toHaveValue("run ");

	await page.keyboard.down("Space");
	await expect(
		page.getByRole("status").filter({ hasText: "Listening…" }),
	).toBeVisible();
	await page.waitForTimeout(900);
	await page.keyboard.up("Space");
	await expect(input).toHaveValue("run dictated by voice");
	await expect(input).toHaveAttribute("data-dictation", "idle");
});

test("leaving a composer cancels pending Space dictation", async ({ page }) => {
	await page.addInitScript(() => {
		(window as any).microphoneRequests = 0;
		navigator.mediaDevices.getUserMedia = async () => {
			(window as any).microphoneRequests++;
			throw new DOMException(
				"Unexpected microphone request",
				"NotAllowedError",
			);
		};
	});
	const input = await composer(page);
	await expect(input).toHaveAttribute("data-dictation", "idle");
	await input.fill("keep this draft");
	const newSession = page.getByRole("button", {
		name: "New session",
		exact: true,
	});
	await page.clock.install();
	await page.clock.pauseAt(new Date());
	// Navigation can remove the textarea without a blur or Space keyup event.
	await input.evaluate((element) => {
		element.dispatchEvent(
			new KeyboardEvent("keydown", { key: " ", bubbles: true }),
		);
	});
	await newSession.evaluate((element: HTMLElement) => element.click());
	await expect(
		page.getByPlaceholder("Message Wingman…").filter({ visible: true }),
	).toHaveValue("");
	await page.clock.runFor(500);
	expect(await page.evaluate(() => (window as any).microphoneRequests)).toBe(0);
});

test("voice conversation delegates to the coding model and preserves the draft", async ({
	page,
	request,
}) => {
	await prepareMicrophone(page);
	const input = await composer(page);
	// With nothing to send, the send button starts voice; with a draft it sends.
	const start = page.getByRole("button", {
		name: "Start voice conversation",
		exact: true,
	});
	await start.click();
	await expect(
		page.getByRole("button", { name: "End voice conversation", exact: true }),
	).toBeVisible();
	await input.fill("keep this draft");
	await expect(
		page.locator("[data-chat-history]").filter({ visible: true }),
	).toContainText("Voice coding task complete.");
	await expect(input).toHaveValue("keep this draft");
	await expect(
		page.getByRole("status").filter({ hasText: "Speaking…" }),
	).toBeVisible();
	await page
		.getByRole("button", { name: "Mute microphone", exact: true })
		.click();
	await expect(
		page.getByRole("button", { name: "Unmute microphone", exact: true }),
	).toBeVisible();
	await page.keyboard.press("Control+k");
	const palette = page.getByRole("dialog", { name: "Search" });
	await expect(palette).toBeVisible();
	await palette.getByRole("combobox").press("Escape");
	await expect(palette).toBeHidden();
	await expect(
		page.getByRole("button", { name: "End voice conversation", exact: true }),
	).toBeVisible();
	await input.press("Escape");
	await expect(
		page.getByRole("button", { name: "End voice conversation", exact: true }),
	).toBeHidden();
	await expect(start).toBeHidden();
	await expect
		.poll(
			async () =>
				(await (await request.get(`${controlURL()}/voice-stats`)).json())
					.active,
		)
		.toBe(0);
	await expect(input).toHaveValue("keep this draft");
	await input.fill("");
	await expect(start).toBeVisible();
});

test("voice conversation interrupts queued playback and closes on session changes", async ({
	page,
}) => {
	await prepareMicrophone(page);
	const truncations: { item_id: string; played_ms: number }[] = [];
	let closed = false;
	let interrupt: (() => void) | undefined;
	await page.routeWebSocket(
		/\/api\/v2\/chats\/.*\/conversation\?/,
		(socket) => {
			socket.onClose(() => {
				closed = true;
			});
			let sent = false;
			const send = (event: unknown) => socket.send(JSON.stringify(event));
			interrupt = () => send({ type: "interrupted" });
			send({ type: "ready" });
			socket.onMessage((message) => {
				const event = JSON.parse(String(message));
				if (event.type === "truncate") truncations.push(event);
				if (event.type !== "audio" || sent) return;
				sent = true;
				const audio = Buffer.alloc(24000 * 2).toString("base64");
				for (const id of ["first", "queued"]) {
					send({ type: "audio", audio, item_id: id });
					send({ type: "audio_done", item_id: id });
				}
			});
		},
	);
	const input = await composer(page);
	await page
		.getByRole("button", { name: "Start voice conversation", exact: true })
		.click();
	await expect(
		page.getByRole("status").filter({ hasText: "Speaking…" }),
	).toBeVisible();
	interrupt!();
	await expect.poll(() => truncations.length).toBe(2);
	expect(truncations[0].item_id).toBe("first");
	expect(truncations[0].played_ms).toBeLessThan(1000);
	expect(truncations[1]).toMatchObject({ item_id: "queued", played_ms: 0 });
	await expect(
		page.getByRole("status").filter({ hasText: "Listening…" }),
	).toBeVisible();
	await input.fill("A draft while listening");
	await openNewChat(page);
	await expect(
		page.getByRole("button", { name: "End voice conversation", exact: true }),
	).toBeHidden();
	await expect.poll(() => closed).toBe(true);
});

test("voice conversation can queue more than thirty seconds of speech", async ({
	page,
}) => {
	await prepareMicrophone(page);
	await page.routeWebSocket(
		/\/api\/v2\/chats\/.*\/conversation\?/,
		(socket) => {
			let sent = false;
			const send = (event: unknown) => socket.send(JSON.stringify(event));
			send({ type: "ready" });
			socket.onMessage((message) => {
				if (JSON.parse(String(message)).type !== "audio" || sent) return;
				sent = true;
				const audio = Buffer.alloc(24000 * 2).toString("base64");
				for (let i = 0; i < 40; i++)
					send({ type: "audio", audio, item_id: "long" });
				send({ type: "audio_done", item_id: "long" });
				// This notice is ordered after all chunks, so observing it verifies
				// the entire long reply was accepted without closing the socket.
				send({ type: "notice", message: "Long voice reply received" });
			});
		},
	);
	await composer(page);
	await page
		.getByRole("button", { name: "Start voice conversation", exact: true })
		.click();
	await expect(
		page.getByText("Long voice reply received", { exact: true }),
	).toBeVisible();
	await expect(
		page.getByRole("status").filter({ hasText: "Speaking…" }),
	).toBeVisible();
	await expect(
		page.getByRole("button", { name: "End voice conversation", exact: true }),
	).toBeVisible();
	await page
		.getByRole("button", { name: "Mute microphone", exact: true })
		.click();
	await page.keyboard.press("Escape");
	await expect(
		page.getByRole("button", {
			name: "Start voice conversation",
			exact: true,
		}),
	).toBeVisible();
});

test("switching harness drops a pending transcript", async ({ page }) => {
	await prepareMicrophone(page);
	await mockACPBackend(page);
	let deliver = () => {};
	const held = new Promise<void>((resolve) => {
		deliver = resolve;
	});
	let requests = 0;
	await page.route("**/api/v2/backends/*/transcription", async (route) => {
		if (route.request().method() === "GET")
			return route.fulfill({ json: { available: true } });
		requests++;
		await held;
		// The switch already aborted this request.
		await route.fulfill({ json: { text: "stale transcript" } }).catch(() => {});
	});
	const input = await composer(page);
	await expect(input).toHaveAttribute("data-dictation", "idle");
	await input.fill("keep this draft");
	// At the start of the prompt Space records right away.
	await input.evaluate((element: HTMLTextAreaElement) =>
		element.setSelectionRange(0, 0),
	);
	await page.keyboard.down("Space");
	await expect(
		page.getByRole("status").filter({ hasText: "Listening…" }),
	).toBeVisible();
	await page.waitForTimeout(900);

	// Leaving the composer ends the hold and sends the recording.
	await page
		.getByRole("button", { name: "Harness: Wingman", exact: true })
		.click();
	await expect.poll(() => requests).toBe(1);
	await page
		.getByRole("menu", { name: "Harness", exact: true })
		.getByRole("menuitemradio", { name: "Codex", exact: true })
		.click();
	const codex = page.getByPlaceholder("Message Codex…");
	await expect(codex).toHaveAttribute("data-dictation", "idle");
	deliver();
	await page.waitForTimeout(200);
	await expect(codex).toHaveValue("keep this draft");
	await page.keyboard.up("Space");
});

test("a Space tap or Escape cancels dictation", async ({ page }) => {
	await prepareMicrophone(page);
	const input = await composer(page);
	await expect(input).toHaveAttribute("data-dictation", "idle");
	await input.click();
	const listening = page.getByRole("status").filter({ hasText: "Listening…" });

	// A tap is not dictation.
	await page.keyboard.down("Space");
	await expect(listening).toBeVisible();
	await page.keyboard.up("Space");
	await expect(listening).toBeHidden();
	await expect(input).toHaveValue("");

	await page.keyboard.down("Space");
	await expect(listening).toBeVisible();
	await page.waitForTimeout(900);
	await page.keyboard.press("Escape");
	await expect(listening).toBeHidden();
	await page.keyboard.up("Space");
	await expect(input).toHaveAttribute("data-dictation", "idle");
	await expect(input).toHaveValue("");
	await expect(input).toBeFocused();
});

test.describe("session list", () => {
	// SessionStatus bits as the host lists them.
	const IDLE = 1,
		WORKING = 8,
		NEEDS_INPUT = 24,
		READ = 32,
		ARCHIVED = 64;
	const ago = (minutes: number) =>
		new Date(Date.now() - minutes * 60_000).toISOString();

	async function fleet(page: Page) {
		const fixture = await ahpFixture(page);
		const dispatched: any[] = [];
		fixture.resourceObservers.add((request) => {
			if (request.method === "dispatchAction" && request.params?.action)
				dispatched.push(request.params);
		});
		const commands: any[] = [];
		fixture.onCommand = async (command) => {
			commands.push(command);
		};
		const waiting = fixture.add(
			"wingman",
			{ id: "fleet-waiting", title: "Waiting session", updated_at: ago(5) },
			[],
			"tool_running",
		);
		waiting.prompts = [
			{ id: "push", kind: "confirm", message: "Push to origin?\n\nRisk: low" },
		];
		waiting.listed = {
			status: NEEDS_INPUT | READ,
			activity: "Push to origin?",
		};
		const working = fixture.add(
			"wingman",
			{ id: "fleet-working", title: "Working session", updated_at: ago(1) },
			[],
			"tool_running",
		);
		working.listed = {
			status: WORKING | READ,
			activity: "Run command: go test ./...",
		};
		const finished = fixture.add("wingman", {
			id: "fleet-finished",
			title: "Finished session",
			updated_at: ago(10),
		});
		finished.listed = {
			status: IDLE,
			changes: { additions: 12, deletions: 3, files: 2 },
		};
		const old = fixture.add("wingman", {
			id: "fleet-old",
			title: "Old session",
			updated_at: "2026-01-01T00:00:00Z",
		});
		await composer(page);
		// The history button counts what waits while the list is closed.
		await expect(page.locator("[data-sessions-panel]")).toHaveCount(0);
		await expect(page.locator('[data-needs-you="1"]')).toBeVisible();
		await expect(page).toHaveTitle(/^\(1\) .+ – Wingman$/);
		await openSessions(page);
		await expect(page.locator("[data-needs-you]")).toHaveCount(0);
		return { fixture, dispatched, commands, waiting, finished, old };
	}

	test("sidebar shortcuts keep drafts below live sessions and expose row actions", async ({
		page,
	}) => {
		await fleet(page);
		const panel = sessionsPanel(page);
		const input = page
			.getByPlaceholder("Message Wingman…")
			.filter({ visible: true });
		await input.fill("An unfinished thought");
		await panel.getByRole("button", { name: "New session" }).click();
		await expect(input).toHaveValue("");
		await expect(panel.getByRole("heading")).toHaveText([
			/^Needs you\s*1$/,
			/^Working\s*1$/,
			"Drafts",
			"Today",
			"Older",
		]);
		await panel.getByRole("button", { name: "An unfinished thought" }).click();
		await expect(input).toHaveValue("An unfinished thought");
		await expect(
			panel.getByRole("button", { name: "More commands" }),
		).toHaveCount(0);
		const search = panel.getByRole("button", { name: "Search sessions" });
		await search.click();
		const dialog = page.getByRole("dialog", { name: "Search" });
		await expect(dialog.getByRole("tab", { name: "Sessions" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		await page.keyboard.press("Escape");
		await expect(search).toBeFocused();
		const old = sessionRow(page, "fleet-old");
		await old.hover();
		await old.getByRole("button", { name: "Actions for Old session" }).click();
		await expect(
			page.getByRole("menuitem", { name: "Archive", exact: true }),
		).toBeVisible();
		await expect(input).toHaveValue("An unfinished thought");
	});

	test("status icons keep session rows to one line and approvals stay in the chat", async ({
		page,
	}) => {
		const { commands } = await fleet(page);
		const panel = sessionsPanel(page);
		await expect(panel.getByRole("heading")).toHaveText([
			/^Needs you\s*1$/,
			/^Working\s*1$/,
			"Today",
			"Older",
		]);
		const working = sessionRow(page, "fleet-working");
		const waiting = sessionRow(page, "fleet-waiting");
		await expect(working.getByRole("img", { name: "Working" })).toBeVisible();
		await expect(
			waiting.getByRole("img", { name: "Needs input" }),
		).toBeVisible();
		await expect(panel).not.toContainText("Run command: go test ./...");
		await expect(panel).not.toContainText("Push to origin?");
		await expect(waiting.getByRole("button")).toHaveCount(1);
		const finished = sessionRow(page, "fleet-finished");
		await expect(finished.getByRole("img", { name: "Unread" })).toBeVisible();
		await expect(finished).not.toContainText("+12");
		await expect(finished).not.toContainText("−3");
		for (const row of [working, waiting])
			expect((await row.boundingBox())!.height).toBe(
				(await finished.boundingBox())!.height,
			);
		await waiting.click();
		await expectSession(page, "fleet-waiting");
		const approval = page.getByRole("group", { name: /^Approval required/ });
		await expect(approval).toContainText("Push to origin?");
		await expect(waiting.getByRole("button")).toHaveCount(1);
		await approval.getByRole("button", { name: "Allow", exact: true }).click();
		await expect
			.poll(() =>
				commands.find((command) => command.type === "prompt_response"),
			)
			.toMatchObject({ action: "accept", promptId: "push" });
	});

	test("session list settings follow the user to a fresh browser and survive a failed save", async ({
		settingsPage: page,
		browser,
		baseURL,
	}) => {
		const openList = async (window: Page) => {
			const fixture = await ahpFixture(window);
			for (const [title, minutes, status] of [
				["Zebra", 1, IDLE],
				["Alpha", 2, IDLE],
				["Beta", 3, IDLE | READ],
				["Older chat", 14 * 24 * 60, IDLE],
			] as const) {
				fixture.add("wingman", {
					id: title.toLowerCase().replace(" ", "-"),
					title,
					updated_at: ago(minutes),
				}).listed = { status };
			}
			await composer(window);
			await openSessions(window);
			return sessionsPanel(window).locator("[data-session-row]");
		};
		const choose = async (window: Page, option: string, value: string) => {
			await sessionsPanel(window)
				.getByRole("button", { name: /^Filter and sort / })
				.first()
				.click();
			await window
				.getByRole("menuitem", { name: new RegExp("^" + option) })
				.click();
			await window
				.getByRole("menuitemradio", { name: value, exact: true })
				.click();
		};
		const rows = await openList(page);
		await choose(page, "Group by", "None");
		await expect(sessionsPanel(page).getByRole("heading")).toHaveText([
			"Sessions",
		]);
		await choose(page, "Sort by", "Title");
		await expect(rows).toHaveText([/^Alpha/, /^Beta/, /^Older chat/, /^Zebra/]);
		await choose(page, "Last activity", "Last 7 days");
		await expect(rows).toHaveText([/^Alpha/, /^Beta/, /^Zebra/]);
		await choose(page, "Show", "Unread");
		await expect(rows).toHaveText([/^Alpha/, /^Zebra/]);
		const stored = await page.evaluate(() =>
			sessionStorage.getItem("wingman.fleetView"),
		);
		expect(stored ?? "").not.toMatch(/groupBy|sections|sortBy/);

		const fresh = await browser.newPage({ baseURL });
		try {
			const restored = await openList(fresh);
			await expect(sessionsPanel(fresh).getByRole("heading")).toHaveText([
				"Sessions",
			]);
			await expect(restored).toHaveText([/^Alpha/, /^Zebra/]);
			await fresh.route("**/api/settings", (route) =>
				route.request().method() === "PATCH"
					? route.fulfill({ status: 500, body: "Could not write config" })
					: route.continue(),
			);
			await choose(fresh, "Sort by", "Last updated");
			await expect(fresh.getByText("Could not save settings")).toBeVisible();
			await expect(restored).toHaveText([/^Alpha/, /^Zebra/]);
			await fresh.unroute("**/api/settings");
			await sessionsPanel(fresh)
				.getByRole("button", { name: "Filter and sort Sessions" })
				.click();
			await fresh.getByRole("menuitem", { name: "Reset to defaults" }).click();
			await expect(restored).toHaveText([
				/^Zebra/,
				/^Alpha/,
				/^Beta/,
				/^Older chat/,
			]);
			await page.reload();
			await expect(rows).toHaveText([
				/^Zebra/,
				/^Alpha/,
				/^Beta/,
				/^Older chat/,
			]);
		} finally {
			await fresh.close();
		}
	});

	test("filter and sort menus first appear beside their trigger", async ({
		page,
	}) => {
		await fleet(page);
		// A locator can miss a flash at (0, 0) before the menu settles.
		const firstVisible = (name: string) =>
			page.evaluate(
				(label) =>
					new Promise<{ x: number; y: number }>((resolve) => {
						const observer = new MutationObserver(() => {
							const menu = document.querySelector(
								`[role="menu"][aria-label="${label}"]`,
							);
							if (!menu) return;
							const style = getComputedStyle(menu);
							if (style.visibility !== "visible" || style.opacity === "0")
								return;
							const { x, y, width } = menu.getBoundingClientRect();
							if (!width) return;
							observer.disconnect();
							resolve({ x, y });
						});
						observer.observe(document.body, {
							subtree: true,
							childList: true,
							attributes: true,
							attributeFilter: ["style"],
						});
					}),
				name,
			);
		const name = "Filter and sort Older";
		const first = firstVisible(name);
		await sessionsPanel(page).getByRole("button", { name }).click();
		const menu = page.getByRole("menu", { name });
		await expectFloatingInViewport(page, menu);
		expect(await menu.boundingBox()).toMatchObject(await first);
		const flyout = firstVisible("Group by");
		await menu.getByRole("menuitem", { name: /^Group by/ }).hover();
		const group = page.getByRole("menu", { name: "Group by" });
		await expectFloatingInViewport(page, group);
		expect(await group.boundingBox()).toMatchObject(await flyout);
	});

	test("section menus regroup history from the keyboard without moving live work", async ({
		settingsPage: page,
	}) => {
		await fleet(page);
		const panel = sessionsPanel(page);
		const button = panel.getByRole("button", {
			name: "Filter and sort Older",
		});
		await button.focus();
		await expect(button).toHaveCSS("opacity", "1");
		await button.press("Enter");
		const branch = page.getByRole("menuitem", { name: /^Group by/ });
		await expect(branch).toBeFocused();
		await branch.press("ArrowRight");
		const choices = page.getByRole("menu", { name: "Group by", exact: true });
		await expectFloatingInViewport(page, choices);
		const automatic = choices.getByRole("menuitemradio", {
			name: "Automatic",
		});
		await expect(automatic).toBeFocused();
		await expect(automatic).toBeChecked();
		await page.keyboard.press("Escape");
		await expect(choices).toBeHidden();
		await expect(branch).toBeFocused();
		await page.keyboard.press("ArrowRight");
		await expect(automatic).toBeFocused();
		await page.keyboard.press("End");
		await expect(
			choices.getByRole("menuitemradio", { name: "None" }),
		).toBeFocused();
		await page.keyboard.press("Enter");
		await expect(panel.getByRole("heading")).toHaveText([
			/^Needs you/,
			/^Working/,
			"Sessions",
		]);
		await expect(sessionRow(page, "fleet-old")).toBeVisible();
		await expect(sessionRow(page, "fleet-finished")).toBeVisible();
		await page.reload();
		const options = panel.getByRole("button", {
			name: "Filter and sort Sessions",
		});
		await options.click();
		await branch.hover();
		await expect(
			choices.getByRole("menuitemradio", { name: "None" }),
		).toBeChecked();
		await choices.getByRole("menuitemradio", { name: "Agent" }).click();
		await expect(panel.getByRole("heading")).toHaveText([
			/^Needs you/,
			/^Working/,
			"Wingman",
		]);
		await expect(panel.getByRole("img", { name: "Needs input" })).toBeVisible();
	});

	test("opening an unseen session reads it, and next goes to what waits", async ({
		page,
	}) => {
		const { dispatched } = await fleet(page);
		await sessionRow(page, "fleet-finished").click();
		await expect
			.poll(() =>
				dispatched.find(
					(params) => params.action.type === "chat/isReadChanged",
				),
			)
			.toMatchObject({
				channel: canonicalChatURI("wingman", "fleet-finished"),
				action: { isRead: true },
			});
		await page.keyboard.press("Control+Alt+n");
		await expectSession(page, "fleet-waiting");
	});

	test("opens each session that is clicked, one after another", async ({
		page,
	}) => {
		await fleet(page);
		for (const id of [
			"fleet-finished",
			"fleet-old",
			"fleet-finished",
			"fleet-waiting",
			"fleet-old",
		]) {
			await sessionRow(page, id).click();
			await expectSession(page, id);
			await expect(
				sessionRow(page, id).locator('[aria-current="page"]'),
			).toBeVisible();
		}
	});

	test("shows a long group's latest sessions and the rest on request", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		for (let index = 0; index < 12; index++)
			fixture.add("wingman", {
				id: `fleet-long-${index}`,
				title: `Long list ${index}`,
				updated_at: new Date(Date.UTC(2020, 0, 28 - index)).toISOString(),
			});
		await composer(page);
		await openSessions(page);
		const rows = sessionsPanel(page)
			.locator("[data-session-id]")
			.filter({ hasText: /^Long list / });
		await expect(rows).toHaveCount(8);
		await expect(rows.first()).toContainText("Long list 0");
		await sessionsPanel(page)
			.getByRole("button", { name: "Show 4 more" })
			.click();
		await expect(rows).toHaveCount(12);
		await expect(
			sessionsPanel(page).getByRole("button", { name: /^Show \d+ more/ }),
		).toHaveCount(0);
	});

	test("deletes a session from the list", async ({ page }) => {
		await fleet(page);
		const old = sessionRow(page, "fleet-old");
		await expect(old).toBeVisible();
		await old.click({ button: "right" });
		await page.getByRole("menuitem", { name: "Delete", exact: true }).click();
		const dialog = page.getByRole("dialog", { name: "Delete session?" });
		await expect(dialog).toBeVisible();
		await dialog.getByRole("button", { name: "Delete", exact: true }).click();
		await expect(dialog).toBeHidden();
		await expect(old).toHaveCount(0);
	});

	test("lists the sessions of agents that were never picked", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		fixture.agents.set("codex", "Codex");
		fixture.add("codex", {
			id: "fleet-codex-cli",
			title: "Started in the Codex CLI",
			updated_at: ago(3),
		});
		// An agent lists the sessions of its own CLI only once it runs.
		let started = false;
		fixture.resourceObservers.add((request) => {
			if (
				request.method === "resolveSessionConfig" &&
				request.params?.provider === "codex"
			)
				started = true;
		});
		fixture.listable = (session) => session.backend !== "codex" || started;
		await composer(page);
		await openSessions(page);
		await expect(
			sessionsPanel(page).getByText("Started in the Codex CLI"),
		).toBeVisible();
		expect(started).toBe(true);
	});

	test("a new list has no archive action until there are archived sessions", async ({
		page,
	}) => {
		await ahpFixture(page);
		await composer(page);
		await openSessions(page);
		const panel = sessionsPanel(page);
		await expect(panel.getByText("No sessions yet")).toBeVisible();
		await expect(
			panel.getByRole("button", { name: "View archived" }),
		).toHaveCount(0);
	});

	test("the archive remains reachable when there are no other sessions", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		fixture.add("wingman", {
			id: "archived-only",
			title: "Archived session",
			updated_at: ago(2),
		}).listed = { status: IDLE | READ | ARCHIVED };
		await composer(page);
		await openSessions(page);
		const panel = sessionsPanel(page);
		await expect(panel.getByText("No active sessions")).toBeVisible();
		await panel.getByRole("button", { name: "View archived" }).click();
		await expect(sessionRow(page, "archived-only")).toBeVisible();
		await panel.getByRole("button", { name: "Show all sessions" }).click();
		await expect(panel.getByText("No active sessions")).toBeVisible();
	});

	test("archives a session out of the list and filters it back in", async ({
		page,
	}) => {
		const { fixture, dispatched, old } = await fleet(page);
		await sessionRow(page, "fleet-old").click({ button: "right" });
		await page
			.getByRole("menu", { name: "Actions for Old session" })
			.getByRole("menuitem", { name: "Archive" })
			.click();
		await expect
			.poll(() =>
				dispatched.find(
					(params) => params.action.type === "session/isArchivedChanged",
				),
			)
			.toMatchObject({ channel: old.resource, action: { isArchived: true } });
		old.listed = { status: IDLE | READ | ARCHIVED };
		fixture.notifyRoot("root/sessionSummaryChanged", {
			channel: "ahp-root://",
			session: old.resource,
			changes: { status: IDLE | READ | ARCHIVED },
		});
		await expect(sessionRow(page, "fleet-old")).toHaveCount(0);
		await expect(
			page.getByRole("button", { name: "Filter sessions" }),
		).toHaveCount(0);
		await sessionsPanel(page)
			.getByRole("button", { name: "Filter and sort Working" })
			.click();
		await page.getByRole("menuitem", { name: "View archived" }).click();
		await expect(sessionRow(page, "fleet-old")).toBeVisible();
		await expect(sessionRow(page, "fleet-finished")).toHaveCount(0);
		// Opening a session keeps the archive view.
		await sessionRow(page, "fleet-old").click();
		await expectSession(page, "fleet-old");
		await expect(
			sessionsPanel(page).getByRole("button", {
				name: "Show all sessions",
			}),
		).toBeVisible();
	});
});

test.describe("session list across projects", () => {
	// Real windows send their own instance; the suite's would name the start folder.
	test.use({ extraHTTPHeaders: {} });
	const IDLE = 1,
		READ = 32,
		ARCHIVED = 64;
	const ago = (minutes: number) =>
		new Date(Date.now() - minutes * 60_000).toISOString();

	test("section menus filter and sort one folder independently across project switches", async ({
		settingsPage: page,
	}) => {
		const fixture = await ahpFixture(page);
		const main = {
			uri: pathToFileURL(await realpath(workspacePath("."))).href,
			displayName: "Desk",
		};
		const other = {
			uri: pathToFileURL(await realpath(process.env.E2E_OTHER_PROJECT!)).href,
			displayName: "Studio",
		};
		fixture.add("wingman", {
			id: "z",
			title: "Zebra",
			updated_at: ago(1),
		}).listed = { project: main, status: IDLE | READ };
		fixture.add("wingman", {
			id: "a",
			title: "Alpha",
			updated_at: ago(60 * 24 * 14),
		}).listed = { project: main, status: IDLE };
		fixture.add("wingman", {
			id: "remote",
			title: "Studio chat",
			updated_at: ago(60 * 24 * 20),
		}).listed = { project: other, status: IDLE | READ };
		fixture.add("wingman", {
			id: "archive",
			title: "Archived chat",
			updated_at: ago(2),
		}).listed = { project: main, status: IDLE | ARCHIVED };
		await composer(page);
		await openSessions(page);
		const panel = sessionsPanel(page);
		const desk = panel.getByRole("region", { name: "Desk", exact: true });
		const rows = desk.locator("[data-session-row]");
		const filter = desk.getByRole("button", { name: "Filter and sort Desk" });
		const choose = async (label: string, value: string) => {
			await filter.click();
			await page
				.getByRole("menuitem", { name: new RegExp("^" + label) })
				.click();
			await page
				.getByRole("menuitemradio", { name: value, exact: true })
				.click();
			await expect(
				page.getByRole("menu", { name: "Filter and sort Desk" }),
			).toBeHidden();
		};
		await panel.getByRole("button", { name: /^Studio\b/ }).click();
		await expect(rows).toHaveText([/^Zebra/, /^Alpha/]);
		await choose("Sort by", "Title");
		await expect(rows).toHaveText([/^Alpha/, /^Zebra/]);
		await choose("Last activity", "Last 7 days");
		await expect(rows).toHaveText([/^Zebra/]);
		await choose("Show", "Unread");
		await expect(desk.getByText("No matches.", { exact: false })).toBeVisible();
		await expect(sessionRow(page, "remote")).toBeVisible();
		await desk.getByRole("button", { name: "Clear filters" }).click();
		await expect(rows).toHaveText([/^Alpha/, /^Zebra/]);
		await choose("Show", "Unread");
		await expect(rows).toHaveText([/^Alpha/]);
		await sessionRow(page, "remote").click();
		await expectSession(page, "remote");
		await expect(rows).toHaveText([/^Alpha/]);
		await filter.click();
		await page.getByRole("menuitem", { name: "Reset to defaults" }).click();
		await expect(rows).toHaveText([/^Zebra/, /^Alpha/]);
		await filter.click();
		await page.getByRole("menuitem", { name: "View archived" }).click();
		await expect(rows).toHaveText([/^Archived chat/]);
		await filter.click();
		await page.getByRole("menuitem", { name: "View all" }).click();
		await expect(rows).toHaveText([/^Zebra/, /^Alpha/]);
		await choose("Group by", "Date");
		const zebra = sessionRow(page, "z");
		await expect(zebra).not.toContainText("Desk");
		await expect(zebra.getByRole("button").first()).toHaveAttribute(
			"title",
			/ · Desk$/,
		);
		await expect(sessionRow(page, "remote")).not.toContainText(" · Studio");
	});

	test("session history can retry a project switch, recover an unsent draft and skip a missing folder", async ({
		page,
	}) => {
		const other = await realpath(process.env.E2E_OTHER_PROJECT!);
		const fixture = await ahpFixture(page);
		fixture.add("wingman", {
			id: "away",
			title: "Another folder",
			updated_at: ago(1),
		}).listed = {
			sessionFolder: true,
			project: { uri: pathToFileURL(other).href, displayName: "Session files" },
		};
		const input = await composer(page);
		await input.fill("Unsent in the first project");
		await openSessions(page);
		await sessionRow(page, "away").click();
		await expectSession(page, "away");
		const back = page.getByRole("button", { name: "Back to previous session" });
		const forward = page.getByRole("button", {
			name: "Forward to next session",
		});
		const failOnce = (status: number) =>
			page.route(
				/\/api\/workspace\?project=/,
				(route) =>
					route.fulfill({
						status,
						body: "Connection interrupted",
					}),
				{ times: 1 },
			);
		await failOnce(503);
		await back.click();
		await expect(page.getByText("Connection interrupted")).toBeVisible();
		await expectSession(page, "away");
		await expect(forward).toBeDisabled();
		await back.click();
		await expect(input).toHaveValue("Unsent in the first project");
		await expect(back).toBeDisabled();
		await failOnce(404);
		await forward.click();
		await expect(page.getByText("Its folder no longer exists.")).toBeVisible();
		await expect(input).toHaveValue("Unsent in the first project");
		await expect(forward).toBeDisabled();
	});

	test("a long session list keeps its place and drafts across session folders", async ({
		page,
	}) => {
		await page.setViewportSize({ width: 1120, height: 630 });
		const fixture = await ahpFixture(page);
		const changesets: string[] = [];
		fixture.resourceObservers.add(({ method, params }, reply) => {
			if (
				!reply &&
				method === "subscribe" &&
				params.channel.startsWith("ahp-changeset:")
			)
				changesets.push(params.channel);
		});
		const folders = [
			await realpath(workspacePath(".")),
			await realpath(process.env.E2E_OTHER_PROJECT!),
		];
		for (let i = 0; i < 40; ++i) {
			const chat = fixture.add(
				"wingman",
				{
					id: "saved-" + i,
					title: "Saved chat " + i,
					updated_at: new Date(2025, 0, 1, 12, 59 - i).toISOString(),
				},
				[{ type: "user", id: "message-" + i, content: "Text from chat " + i }],
			);
			chat.listed = {
				sessionFolder: true,
				project: {
					uri: pathToFileURL(folders[i % 2]).href,
					displayName: "Session files",
				},
			};
		}
		const input = await composer(page);
		await openSessions(page);
		const list = sessionsPanel(page);
		await list.getByRole("button", { name: /^Show 25 more/ }).click();
		const first = sessionRow(page, "saved-22");
		const next = sessionRow(page, "saved-23");
		await first.evaluate((node) => node.scrollIntoView({ block: "center" }));
		await first.click();
		await expectSession(page, "saved-22");
		await input.fill("Only in chat 22");
		const bounds = await next.boundingBox();
		const documentBefore = await page.evaluateHandle(() => document);
		const gate = Promise.withResolvers<void>();
		fixture.beforeChat = async (session) => {
			if (session.id === "saved-23") await gate.promise;
		};
		try {
			await next.click();
			await expect(next.locator('[aria-busy="true"]')).toBeVisible();
			await expect(input).toHaveValue("Only in chat 22");
			await expect(
				page.getByText("Text from chat 22", { exact: true }),
			).toBeVisible();
			expect(await next.boundingBox()).toEqual(bounds);
		} finally {
			gate.resolve();
		}
		await expectSession(page, "saved-23");
		await expect(
			page.getByText("Text from chat 23", { exact: true }),
		).toBeVisible();
		await expect(list.locator("[data-session-row]")).toHaveCount(33);
		expect(await next.boundingBox()).toEqual(bounds);
		await expect(input).toHaveValue("");
		await input.fill("Only in chat 23");
		const back = page.getByRole("button", { name: "Back to previous session" });
		const forward = page.getByRole("button", {
			name: "Forward to next session",
		});
		await back.click();
		await expectSession(page, "saved-22");
		await expect(input).toHaveValue("Only in chat 22");
		await forward.click();
		await expectSession(page, "saved-23");
		await expect(input).toHaveValue("Only in chat 23");
		await expect(forward).toBeDisabled();
		await first.click();
		await expect(input).toHaveValue("Only in chat 22");
		expect(await next.boundingBox()).toEqual(bounds);
		expect(await documentBefore.evaluate((doc) => doc === document)).toBe(true);
		await expect.poll(() => fixture.connections.size).toBe(1);
		expect(changesets).toEqual([]);
		await openView(page, "Changes");
		await expect
			.poll(() => changesets.some((uri) => uri.endsWith("/uncommitted")))
			.toBe(true);
	});

	test("choosing a local chat releases a project connection still starting", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		const other = await realpath(process.env.E2E_OTHER_PROJECT!);
		fixture.add("wingman", {
			id: "connecting",
			title: "Still connecting",
			updated_at: ago(2),
		}).listed = {
			sessionFolder: true,
			project: { uri: pathToFileURL(other).href, displayName: "Session files" },
		};
		fixture.add("wingman", {
			id: "here",
			title: "Local chat",
			updated_at: ago(1),
		});
		await composer(page);
		await openSessions(page);
		// Leave the second connection waiting for its root snapshot.
		await mockResource(page, "initialize", async () => {});
		const pending = sessionRow(page, "connecting");
		await pending.click();
		await expect(pending.locator('[aria-busy="true"]')).toBeVisible();
		await expect.poll(() => fixture.connections.size).toBe(2);
		await sessionRow(page, "here").click();
		await expectSession(page, "here");
		await expect(page).not.toHaveURL(/[?&]project=/);
		await expect.poll(() => fixture.connections.size).toBe(1);
		await expect(pending.locator('[aria-busy="true"]')).toHaveCount(0);
	});

	test("a cross-project switch closes the previous file viewer", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		const other = await realpath(process.env.E2E_OTHER_PROJECT!);
		fixture.add("wingman", {
			id: "other-project",
			title: "Another folder",
			updated_at: ago(5),
		}).listed = {
			project: { uri: pathToFileURL(other).href, displayName: "fleet-other" },
		};
		await composer(page);
		await openSessions(page);
		await openFiles(page);
		await page.getByRole("treeitem", { name: "editable.txt" }).click();
		const viewer = page.locator("[data-source-view]").first();
		const row = sessionRow(page, "other-project");
		await row.click();
		await expectSession(page, "other-project");
		await expect(viewer).toHaveCount(0);
		await expect.poll(() => fixture.connections.size).toBe(1);
	});

	test("switches the window to another project, whose sessions it lists", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		// The server opened this second project as the user would, and names
		// projects by their directory with its links resolved.
		const other = await realpath(process.env.E2E_OTHER_PROJECT ?? "");
		const elsewhere = fixture.add("wingman", {
			id: "fleet-elsewhere",
			title: "Work in another project",
			updated_at: ago(2),
		});
		elsewhere.listed = {
			status: IDLE | READ,
			project: { uri: pathToFileURL(other).href, displayName: "fleet-other" },
		};
		const start = await realpath(workspacePath("."));
		fixture.add("wingman", {
			id: "fleet-here",
			title: "Work in this project",
			updated_at: ago(4),
		}).listed = {
			status: IDLE | READ,
			project: {
				uri: pathToFileURL(start).href,
				displayName: start.split("/").pop() ?? "start",
			},
		};
		await composer(page);
		await openSessions(page);
		// Another project's group starts closed, below the window's own.
		const group = sessionsPanel(page).getByRole("button", {
			name: /^fleet-other/,
		});
		await expect(group).toHaveAttribute("aria-expanded", "false");
		await expect(sessionRow(page, "fleet-here")).toBeVisible();
		await expect(sessionRow(page, "fleet-elsewhere")).toHaveCount(0);
		await group.click();
		const originalWindow = await page.evaluateHandle(() => document);
		const loads: string[] = [];
		page.on("request", (request) => {
			if (
				new URL(request.url()).pathname === "/api/workspace" &&
				request.url().includes("?project=")
			)
				loads.push(request.url());
		});
		await sessionRow(page, "fleet-elsewhere").click();
		// The window moves to that project and opens the session there.
		await expect(page).toHaveURL(/[?&]project=/);
		await expectSession(page, "fleet-elsewhere");
		expect(
			await originalWindow.evaluate((original) => original === document),
		).toBe(true);
		expect(loads).toHaveLength(1);
		// Its files are the other project's, not the first one's.
		await openFiles(page);
		await expect(
			page.getByRole("button", { name: "Browse files in fleet-other" }),
		).toBeVisible();
		await expect(
			page.getByRole("treeitem", { name: /theme-preview\.html/ }),
		).toHaveCount(0);
		await openSessions(page);
		// Now the first project is the other one, and its group opens the window back.
		await expect(
			sessionsPanel(page).getByRole("button", { name: /^Open project / }),
		).toBeVisible();
		await expect(sessionRow(page, "fleet-elsewhere")).toBeVisible();
		// The list looks as the window left it: the project it came from is
		// still open in it.
		await expect(sessionRow(page, "fleet-here")).toBeVisible();
	});

	test("a busy session keeps its project in the tooltip and a failed switch leaves the window here", async ({
		page,
	}) => {
		const fixture = await ahpFixture(page);
		const IN_PROGRESS = 8;
		// A project the host does not know stands for a folder that is gone.
		fixture.add("wingman", {
			id: "fleet-gone",
			title: "Work in a removed folder",
			updated_at: ago(1),
		}).listed = {
			status: IN_PROGRESS | READ,
			project: {
				uri: pathToFileURL("/wingman-e2e/removed-project").href,
				displayName: "removed-project",
			},
		};
		await composer(page);
		await openSessions(page);
		const row = sessionRow(page, "fleet-gone");
		await expect(row.getByRole("img", { name: "Working" })).toBeVisible();
		await expect(row).not.toContainText("removed-project");
		await expect(row.getByRole("button").first()).toHaveAttribute(
			"title",
			/ · removed-project$/,
		);
		await row.click();
		await expect(
			page
				.getByRole("alert")
				.filter({ hasText: "Could not open removed-project" }),
		).toBeVisible();
		await expect(page).not.toHaveURL(/[?&]project=/);
		await expect(
			page.getByPlaceholder("Message Wingman…").filter({ visible: true }),
		).toBeVisible();
		// The window still moves to a project that opens.
		const other = await realpath(process.env.E2E_OTHER_PROJECT ?? "");
		fixture.add("wingman", {
			id: "fleet-elsewhere",
			title: "Work in another project",
			updated_at: ago(2),
		}).listed = {
			status: IN_PROGRESS | READ,
			project: { uri: pathToFileURL(other).href, displayName: "fleet-other" },
		};
		// A project that is slow to open does not hold up the next choice.
		fixture.add("wingman", {
			id: "fleet-slow",
			title: "Work in a slow folder",
			updated_at: ago(3),
		}).listed = {
			status: IN_PROGRESS | READ,
			project: {
				uri: pathToFileURL("/wingman-e2e/slow-project").href,
				displayName: "slow-project",
			},
		};
		await page.route(/\/api\/workspace\?project=.*slow-project/, () => {
			// Never answered: the host is still opening the project.
		});
		await page.reload();
		await openSessions(page);
		await sessionRow(page, "fleet-gone").click();
		await expect(
			page
				.getByRole("alert")
				.filter({ hasText: "Could not open removed-project" }),
		).toBeVisible();
		await sessionRow(page, "fleet-slow").click();
		await expect(
			page.getByRole("status").filter({ hasText: "Opening slow-project" }),
		).toBeVisible();
		await sessionRow(page, "fleet-elsewhere").click();
		await expect(page).toHaveURL(/[?&]project=/);
		await expectSession(page, "fleet-elsewhere");
	});

	test("a link to a project that cannot open offers the way back", async ({
		page,
	}) => {
		await ahpFixture(page);
		await page.goto(
			`/?project=${encodeURIComponent("/wingman-e2e/removed-project")}`,
		);
		const notice = page.getByRole("alert", { name: "Project unavailable" });
		await expect(notice).toContainText("removed-project could not be opened");
		await notice.getByRole("button", { name: "Back to start" }).click();
		await expect(page).not.toHaveURL(/[?&]project=/);
		await expect(
			page.getByPlaceholder("Message Wingman…").filter({ visible: true }),
		).toBeVisible();
	});
});

test.describe("session list on the host", () => {
	// Real windows send their own instance; the suite's would name the start folder.
	test.use({ extraHTTPHeaders: {} });

	/** Sends a first message in a new chat of the window's project and
	 * returns the chat's id in the list. */
	async function startSession(
		page: Page,
		project: string | null,
		text: string,
	) {
		await page.goto(project ? `/?project=${encodeURIComponent(project)}` : "/");
		const input = page
			.getByPlaceholder("Message Wingman…")
			.filter({ visible: true });
		await input.fill(text);
		await input.press("Enter");
		await expect(
			page.getByRole("heading", { name: "Migration result" }),
		).toBeVisible();
		await expect(page).toHaveURL(/\/wingman\/[^/?]+/);
		const id = decodeURIComponent(
			new URL(page.url()).pathname.split("/").filter(Boolean)[1],
		);
		return id;
	}
	const row = (page: Page, id: string) =>
		page.locator(`[data-session-id=${JSON.stringify(id)}]`).filter({
			visible: true,
		});
	async function expectOpen(page: Page, id: string, text: string) {
		await expect
			.poll(() =>
				decodeURIComponent(new URL(page.url()).pathname.split("/")[2] ?? ""),
			)
			.toBe(id);
		await expect(
			page.getByText(text).filter({ visible: true }).first(),
		).toBeVisible();
	}

	test("opens sessions again and again, in the window's project and another", async ({
		page,
	}) => {
		const other = await realpath(process.env.E2E_OTHER_PROJECT ?? "");
		const first = await startSession(page, null, "render markdown first");
		const second = await startSession(page, null, "render markdown second");
		const third = await startSession(page, other, "render markdown third");
		// Back in the start folder, its sessions open one after another.
		await page.goto("/");
		await openSessions(page);
		for (const [id, text] of [
			[first, "render markdown first"],
			[second, "render markdown second"],
			[first, "render markdown first"],
			[second, "render markdown second"],
		]) {
			await row(page, id).click();
			await expectOpen(page, id, text);
		}
		// A session of the other project moves the window there, and back.
		const group = (name: RegExp) =>
			sessionsPanel(page).getByRole("button", { name });
		for (let round = 0; round < 2; round++) {
			if ((await row(page, third).count()) === 0)
				await group(/^fleet-other/).click();
			await row(page, third).click();
			await expect(page).toHaveURL(/[?&]project=/);
			await expectOpen(page, third, "render markdown third");
			await openSessions(page);
			await expect(row(page, first)).toBeVisible();
			await row(page, first).click();
			await expectOpen(page, first, "render markdown first");
			await openSessions(page);
		}
	});
});

test.describe("worktree controls", () => {
	test.use({ extraHTTPHeaders: {} });

	async function chooseWorktrees(page: Page) {
		await page
			.getByRole("button", { name: "More actions", exact: true })
			.click();
		await page
			.getByRole("menuitem", { name: "Worktrees", exact: true })
			.click();
	}

	async function openWorktrees(page: Page) {
		await openView(page, "Changes");
		await chooseWorktrees(page);
		const panel = page.getByRole("region", { name: "Worktrees", exact: true });
		await expect(
			panel.getByRole("button", { name: "New worktree" }),
		).toBeVisible();
		return panel;
	}

	test.describe("phone", () => {
		test.use({
			viewport: { width: 390, height: 700 },
			hasTouch: true,
			isMobile: true,
			colorScheme: "dark",
		});
		test("opens a saved agent diff from Changes", async ({ page }) => {
			const dir = await realpath(process.env.E2E_WORKTREE_PROJECT!);
			await page.goto(`/?project=${encodeURIComponent(dir)}`);
			const panel = await openWorktrees(page);
			await expect(panel.getByText("abcde123-9876")).toBeVisible();
			await panel.getByRole("button", { name: "Review", exact: true }).click();
			await expect(panel.locator("[data-code-rows]")).toBeVisible();
			await expect(
				panel.getByRole("button", { name: "Apply 2 files" }),
			).toBeInViewport();
			await panel.getByRole("button", { name: "Back to worktrees" }).click();
			await panel.getByRole("button", { name: "Back to changes" }).click();
			await expect(panel).toHaveCount(0);
		});
	});

	test("opens worktrees from Changes and the search dialog", async ({
		page,
	}) => {
		const dir = await realpath(process.env.E2E_WORKTREE_PROJECT!);
		await page.goto(`/?project=${encodeURIComponent(dir)}`);
		const menu = await openWorkspaceMenuViews(page);
		await expect(
			menu.getByRole("menuitem", {
				name: /Worktree|Connections|Search in files/,
			}),
		).toHaveCount(0);
		await menu.getByRole("menuitem", { name: "Changes", exact: true }).click();
		await chooseWorktrees(page);
		const panel = page.getByRole("region", { name: "Worktrees", exact: true });
		await expect(
			panel.getByRole("button", { name: "New worktree" }),
		).toBeVisible();
		await expect(page.getByRole("dialog", { name: "Worktrees" })).toHaveCount(
			0,
		);
		await panel.getByRole("button", { name: "Back to changes" }).click();
		await expect(panel).toHaveCount(0);
		await page.keyboard.press("Control+k");
		await page
			.getByRole("combobox", { name: "Search" })
			.fill("Manage worktrees");
		await page.getByRole("option", { name: /Manage worktrees/ }).click();
		await expect(
			panel.getByRole("button", { name: "New worktree" }),
		).toBeVisible();
	});

	test("reviews saved edits, applies one file and discards the rest", async ({
		page,
	}) => {
		const dir = await realpath(process.env.E2E_WORKTREE_PROJECT!);
		await page.goto(`/?project=${encodeURIComponent(dir)}`);
		const panel = await openWorktrees(page);
		await expect(panel.getByText("abcde123-9876")).toBeVisible();
		await panel.getByRole("button", { name: "Review", exact: true }).click();
		await panel.getByRole("checkbox", { name: "Apply notes.txt" }).uncheck();
		await panel.getByRole("button", { name: /readme.txt/ }).click();
		await expect(panel.locator("[data-code-rows]")).toBeVisible();
		await panel
			.getByRole("button", { name: "Apply 1 file", exact: true })
			.click();
		await expect(panel.getByRole("status")).toContainText("Applied 1 file");
		expect(await readFile(join(dir, "readme.txt"), "utf8")).toBe(
			"Updated heading\n",
		);
		expect(await readFile(join(dir, "notes.txt"), "utf8")).toBe(
			"Keep this note\n",
		);
		await panel.getByRole("button", { name: "Review", exact: true }).click();
		await expect(
			panel.getByRole("checkbox", { name: "Apply notes.txt" }),
		).toBeVisible();
		await expect(
			panel.getByRole("checkbox", { name: "Apply readme.txt" }),
		).toHaveCount(0);
		await panel.getByRole("button", { name: "Discard all…" }).click();
		await panel.getByRole("button", { name: "Cancel" }).click();
		await panel.getByRole("button", { name: "Discard all…" }).click();
		await panel.getByRole("button", { name: "Discard changes" }).click();
		await expect(panel.getByRole("status")).toContainText("Discarded");
		await expect(panel.getByText("abcde123-9876", { exact: true })).toHaveCount(
			0,
		);
	});

	test("creates a named branch, reviews it again after an edit, applies, reopens and removes it", async ({
		page,
	}) => {
		const dir = await realpath(process.env.E2E_WORKTREE_PROJECT!);
		await page.goto(`/?project=${encodeURIComponent(dir)}`);
		const panel = await openWorktrees(page);
		await panel.getByRole("button", { name: "New worktree" }).click();
		await panel.getByLabel("Worktree name").fill("../wrong");
		await expect(
			panel.getByRole("button", { name: "Create and open" }),
		).toBeDisabled();
		await panel.getByLabel("Worktree name").fill("login-fix");
		await panel.getByRole("button", { name: "Create and open" }).click();
		await expect(page).toHaveURL(/login-fix/);
		const linked = new URL(page.url()).searchParams.get("project")!;
		const draft = join(linked, "branch-only.txt");
		await writeFile(draft, "first draft\n");
		await openWorktrees(page);
		await expect(
			panel.getByTitle("wingman/login-fix", { exact: true }),
		).toBeVisible();
		await panel.getByRole("button", { name: "Original workspace" }).click();
		await expect
			.poll(() => new URL(page.url()).searchParams.get("project"))
			.toBe(dir);
		await openWorktrees(page);
		await expect(
			panel.getByRole("button", { name: "Remove login-fix" }),
		).toBeDisabled();
		await panel.getByRole("button", { name: "Review login-fix" }).click();
		await expect(
			panel.getByRole("checkbox", { name: "Apply branch-only.txt" }),
		).toBeChecked();
		await writeFile(draft, "revised draft\n");
		const apply = panel.getByRole("button", {
			name: "Apply 1 file",
			exact: true,
		});
		await apply.click();
		await expect(panel.getByRole("alert")).toContainText(
			"changed since the preview",
		);
		await expect(apply).toBeDisabled();
		await expect(readFile(join(dir, "branch-only.txt"))).rejects.toThrow(
			/ENOENT/,
		);
		await panel.getByRole("button", { name: "Refresh worktrees" }).click();
		await expect(apply).toBeEnabled();
		await apply.click();
		await expect(panel.getByRole("status")).toContainText("Applied 1 file");
		expect(await readFile(join(dir, "branch-only.txt"), "utf8")).toBe(
			"revised draft\n",
		);
		expect(await readFile(draft, "utf8")).toBe("revised draft\n");
		await unlink(draft);
		await panel.getByRole("button", { name: "Open", exact: true }).click();
		await expect(page).toHaveURL(/login-fix/);
		await openWorktrees(page);
		await panel.getByRole("button", { name: "Original workspace" }).click();
		await expect
			.poll(() => new URL(page.url()).searchParams.get("project"))
			.toBe(dir);
		await openWorktrees(page);
		await panel.getByRole("button", { name: "Remove login-fix" }).click();
		await panel.getByRole("button", { name: "Remove worktree" }).click();
		await expect(panel.getByRole("status")).toContainText(
			"Removed worktree login-fix",
		);
	});
});

test("line comments collect cards with a draft and send context once", async ({
	page,
}) => {
	await page.emulateMedia({ colorScheme: "dark" });
	const composerInput = await composer(page);
	await composerInput.fill("Unsent draft");
	await openFiles(page);
	await page.getByRole("treeitem", { name: "editable.txt" }).click();
	const first = page.locator('[data-code-row="0"]').first();
	await first.hover();
	await first.getByRole("button", { name: "Add comment on line 1" }).click();
	const comment = page.getByRole("textbox", {
		name: "Tell Wingman what to change",
	});
	await expect(comment).toBeFocused();
	await comment.fill("explain this selected line");
	await page.screenshot({ path: test.info().outputPath("comment.png") });
	await comment.press("Enter");
	await expect(comment).toHaveCount(0);
	await expect(composerInput).toHaveValue("Unsent draft");
	const card = page.locator('[data-chat-composer] [data-line-card="Comment"]');
	await expect(card).toContainText("explain this selected line");
	await expect(card).toContainText("Comment · editable.txt:1");
	await expect(page.locator("[data-line-added]")).toContainText(
		"Line 1 · Added to prompt",
	);
	await page.screenshot({
		path: test.info().outputPath("added-to-prompt.png"),
	});
	await expect(page.locator('[data-entry-id^="user:"]')).toHaveCount(0);
	await composerInput.press("Enter");
	await expect(page.getByText("Received line context.")).toBeVisible();
	await expect(card).toHaveCount(0);
	await expect(page.locator("[data-line-added]")).toHaveCount(0);
	await expect(composerInput).toHaveValue("");
	const entry = page.locator('[data-entry-id^="user:"]');
	await expect(entry).toHaveCount(1);
	await expect(entry.locator("[data-line-card] summary")).toContainText(
		"explain this selected line",
	);
	await expect(entry).not.toContainText("`".repeat(3));
	await expect(entry).toContainText("Unsent draft");
	await page.screenshot({ path: test.info().outputPath("sent-card.png") });
	await page.reload();
	await expect(entry.locator("[data-line-card] summary")).toContainText(
		"Comment · editable.txt:1",
	);
	await entry.locator("summary").click();
	await expect(entry.locator("pre")).toHaveText("original");
	expect(await readFile(workspacePath("editable.txt"), "utf8")).toBe(
		"original\n",
	);
});

test("source actions support ranges, attachment, finding text and disk refresh", async ({
	page,
}) => {
	const input = await composer(page);
	await input.fill("First question");
	await writeFile(
		workspacePath("range.ts"),
		"const start = 1;\nconst end = 2;\n",
	);
	await openFiles(page);
	await page.getByRole("treeitem", { name: "range.ts" }).click();
	const code = page.locator('[data-code-rows="range.ts"]');
	const lines = code.locator("[data-line-text]");
	await expect(lines.first()).toHaveText("const start = 1;");
	await lines.evaluateAll((elements) => {
		const range = document.createRange();
		range.setStart(elements[0], 0);
		range.setEnd(elements[1], elements[1].childNodes.length);
		window.getSelection()!.removeAllRanges();
		window.getSelection()!.addRange(range);
	});
	await lines
		.first()
		.dispatchEvent("contextmenu", { clientX: 600, clientY: 280 });
	await page.getByRole("menuitem", { name: "Attach as context" }).click();
	await expect(input).toHaveValue("First question");
	const card = page.locator('[data-line-card="Context"]');
	await expect(card).toContainText("Context · range.ts:1-2");
	await card.locator("summary").click();
	await expect(card.locator("pre")).toContainText("const end = 2;");
	await page
		.getByRole("region", { name: "Source of range.ts" })
		.press("ControlOrMeta+f");
	await page.getByRole("textbox", { name: "Find in file" }).fill("end");
	await expect(code.locator("mark")).toHaveText("end");
	await lines.first().click({ button: "right" });
	await page.getByRole("menuitem", { name: "Suggest change" }).click();
	const suggestion = page.getByRole("textbox", { name: "Suggest change" });
	await expect(suggestion).toBeFocused();
	await suggestion.fill("const start = 4;");
	await writeFile(workspacePath("range.ts"), "const saved = true;\n");
	await expect(code).toContainText("const saved = true;");
	await expect(code).toContainText(
		"This request includes the original selection",
	);
	await expect(suggestion).toHaveValue("const start = 4;");
	await suggestion.press("Escape");
});
test("shows Mermaid source without fetching a diagram renderer", async ({
	page,
}) => {
	const requests: string[] = [];
	page.on("request", (request) => {
		if (/\/assets\/.*(?:mermaid|elk)/.test(request.url()))
			requests.push(request.url());
	});
	await composer(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: "flow-preview.mmd" }).click();
	await expect(page.locator("[data-code-rows]")).toContainText(
		"Source --> Preview",
	);
	expect(requests).toEqual([]);
});

test("hovering Sessions previews the list and clicking pins it", async ({
	settingsPage: page,
}) => {
	await mockSavedSessions(
		page,
		[
			{
				id: "hover-example",
				title: "Hover example",
				updated_at: "2026-08-14T10:00:00Z",
			},
		],
		[],
	);
	const input = await composer(page);
	await input.fill("A draft");
	const show = page.getByRole("button", { name: "Show sessions" });
	const preview = page.locator("[data-sessions-preview]");
	const idleBackground = await show.evaluate(
		(button) => getComputedStyle(button).backgroundColor,
	);
	const settings = page.getByRole("button", { name: "Settings", exact: true });
	await expect(settings).toHaveCount(0);
	const center = page.locator('[data-layout-panel="center"]');
	const before = await center.boundingBox();
	await show.hover();
	await expect(preview).toBeVisible();
	await expect(settings).toBeVisible();
	const settingsLeft = (await settings.boundingBox())!.x;
	const header = page.locator("[data-sessions-toolbar]");
	const sidebar = preview.locator("[data-sessions-panel]");
	const sidebarColor = await sidebar.evaluate(
		(panel) => getComputedStyle(panel).backgroundColor,
	);
	await expect(header).toHaveCSS("background-color", sidebarColor);
	expect((await header.boundingBox())!.width).toBe(
		(await sidebar.boundingBox())!.width,
	);
	await header.hover({
		position: { x: (await header.boundingBox())!.width - 60, y: 20 },
	});
	await page.waitForTimeout(240);
	await expect(preview).toBeVisible();
	await expect(preview.getByText("Sessions", { exact: true })).toHaveCount(0);
	const newSession = sessionsPanel(page).getByRole("button", {
		name: "New session",
		exact: true,
	});
	const previewTop = (await newSession.boundingBox())!.y;
	await expect(center).toHaveJSProperty(
		"clientWidth",
		Math.round(before!.width),
	);
	await expect(input).toBeFocused();
	await sessionRow(page, "hover-example").hover();
	await expect(preview).toBeVisible();
	await expect(show).toHaveCSS("background-color", idleBackground);
	await preview.getByRole("button", { name: /^Filter and sort / }).click();
	await page.getByRole("menuitem", { name: /^Group by/ }).hover();
	const none = page.getByRole("menuitemradio", { name: "None", exact: true });
	await none.hover();
	// Menu portals extend past the preview's normal 180 ms leave delay.
	await page.waitForTimeout(250);
	await none.click();
	await expect(
		preview.getByRole("heading", { name: "Sessions" }),
	).toBeVisible();
	await page.screenshot({
		path: test.info().outputPath("session-preview.png"),
	});
	await page.mouse.move(650, 350);
	await expect(preview).toBeHidden();
	await show.hover();
	await expect(preview).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(preview).toBeHidden();
	await page.mouse.move(650, 350);
	await show.hover();
	await expect(preview).toBeVisible();
	await show.click();
	await expect(
		page.getByRole("button", { name: "Hide sessions" }),
	).toBeVisible();
	await page.mouse.move(650, 350);
	await expect(preview).toBeHidden();
	await expect(sessionRow(page, "hover-example")).toBeVisible();
	await expect(page.getByRole("button", { name: "Hide sessions" })).toHaveCSS(
		"background-color",
		idleBackground,
	);
	expect((await newSession.boundingBox())!.y).toBe(previewTop);
	expect((await settings.boundingBox())!.x).toBe(settingsLeft);
	await settings.click();
	await expect(page.getByRole("dialog", { name: "Settings" })).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(input).toHaveValue("A draft");
});

test("Settings stays beside the progress indicator in a narrow Mac sidebar", async ({
	page,
}) => {
	await page.addInitScript(() => {
		Object.defineProperty(window, "shell", { value: { platform: "macos" } });
		localStorage.setItem(
			"wingman.sessions",
			JSON.stringify({ open: false, width: 200 }),
		);
	});
	await page.route("**/app/workspaces/new", (route) =>
		route.fulfill({ json: { path: workspacePath(".") } }),
	);
	const listing = Promise.withResolvers<void>();
	await mockResource(page, "resolveSessionConfig", async (route) => {
		if (route.params._meta?.["wingman.listing"]) await listing.promise;
		await route.continue();
	});
	await composer(page);
	await page.evaluate(() => {
		document.documentElement.style.setProperty(
			"--shell-titlebar-inset-left",
			"80px",
		);
		window.dispatchEvent(
			new CustomEvent("shell:command", { detail: "settings" }),
		);
	});
	const dialog = page.getByRole("dialog", { name: "Settings" });
	await expect(dialog).toBeVisible();
	await page.keyboard.press("Escape");
	await openSessions(page);
	const header = page.locator("[data-sessions-toolbar]");
	const settings = header.getByRole("button", { name: "Settings" });
	const loader = header.getByRole("status", { name: /Listing sessions/ });
	let gear;
	try {
		await expect(loader).toBeVisible();
		await expect(header).toHaveCSS("width", "200px");
		gear = (await settings.boundingBox())!;
		const next = (await page
			.getByRole("button", { name: "Forward to next session" })
			.boundingBox())!;
		const spinner = (await loader.boundingBox())!;
		expect(next.x + next.width).toBeLessThanOrEqual(spinner.x);
		expect(spinner.x + spinner.width).toBeLessThanOrEqual(gear.x);
		await settings.click();
		await expect(dialog).toBeVisible();
	} finally {
		listing.resolve();
	}
	await page.keyboard.press("Escape");
	await expect(loader).toBeHidden();
	expect(await settings.boundingBox()).toEqual(gear);
});

test("session rows share their right margin with a scrollbar", async ({
	page,
}) => {
	await mockSavedSessions(
		page,
		Array.from({ length: 18 }, (_, i) => ({
			id: "balance-" + i,
			title: "A long title that uses every available pixel " + i,
			updated_at: new Date(Date.now() - i * 86400000).toISOString(),
		})),
	);
	await composer(page);
	await openSessions(page);
	const panel = sessionsPanel(page);
	const list = panel.locator(".overflow-y-auto");
	const row = sessionRow(page, "balance-0");
	await expect(row).toBeVisible();
	const bounds = (await panel.boundingBox())!;
	const before = (await row.boundingBox())!;
	expect(before.x - bounds.x).toBe(8);
	expect(bounds.x + bounds.width - before.x - before.width).toBe(8);
	// Simulate the gutter on test runners that only have overlay scrollbars.
	await list.evaluate((node: HTMLElement) => {
		if (node.offsetWidth === node.clientWidth) node.style.paddingRight = "8px";
	});
	await row.hover();
	expect(await row.boundingBox()).toEqual(before);
	expect(
		await list.evaluate((node) => node.scrollWidth - node.clientWidth),
	).toBe(0);
});

test("a narrow window keeps the session title clear of navigation when the sidebar collapses", async ({
	page,
}) => {
	await page.setViewportSize({ width: 1240, height: 840 });
	await reviewActive(page);
	await expect(sessionsPanel(page)).toBeVisible();
	await page.setViewportSize({ width: 390, height: 800 });
	await expect(sessionsPanel(page)).toBeHidden();
	const forward = page.getByRole("button", { name: "Forward to next session" });
	const title = page.locator("[data-session-title]");
	await expect(title).toBeVisible();
	const box = (await forward.boundingBox())!;
	expect(box.x + box.width).toBeLessThanOrEqual((await title.boundingBox())!.x);
	const width = await page.evaluate(
		() => JSON.parse(localStorage.getItem("wingman.sessions")!).width,
	);
	expect(width).toBeGreaterThanOrEqual(200);
});

test("pinning a scrolled sidebar keeps the same rows in place", async ({
	page,
}) => {
	await page.setViewportSize({ width: 1120, height: 630 });
	await mockSavedSessions(
		page,
		Array.from({ length: 40 }, (_, i) => ({
			id: "hover-" + i,
			title: "Hover chat " + i,
			updated_at: new Date(2026, 7, 14, 11, 59 - i).toISOString(),
		})),
	);
	await composer(page);
	const show = page.getByRole("button", { name: "Show sessions" });
	await show.hover();
	await sessionsPanel(page)
		.getByRole("button", { name: /^Show 25 more/ })
		.click();
	const row = sessionRow(page, "hover-22");
	await row.evaluate((node) => node.scrollIntoView({ block: "center" }));
	const bounds = await row.boundingBox();
	await show.click();
	await expect(page.locator("[data-sessions-preview]")).toBeHidden();
	await expect(row).toBeInViewport();
	expect(await row.boundingBox()).toEqual(bounds);
	await page.getByRole("button", { name: "Hide sessions" }).click();
	await expect(sessionsPanel(page)).toBeHidden();
});

test("unified search switches types, handles file filters and jumps to a code hit", async ({
	page,
}) => {
	await page.emulateMedia({ colorScheme: "dark" });
	await writeFile(
		workspacePath("peek.ts"),
		"const value = 1;\n// Example Example\n",
	);
	await mockSavedSessions(
		page,
		[
			{
				id: "search-example",
				title: "Test diff with random changes",
				updated_at: "2026-08-14T10:00:00Z",
			},
		],
		[],
	);
	const input = await composer(page);
	await input.fill("Keep my message");
	await page.keyboard.press("Control+k");
	const dialog = page.getByRole("dialog", { name: "Search" });
	const search = dialog.getByRole("combobox");
	await expect(dialog.getByText("Recents")).toBeVisible();
	await expect(
		dialog.getByText("Actions", { exact: true }).last(),
	).toBeVisible();
	await page.screenshot({ path: test.info().outputPath("unified-search.png") });
	await search.press("ArrowRight");
	await expect(dialog.getByRole("tab", { name: "Sessions" })).toHaveAttribute(
		"aria-selected",
		"true",
	);
	await search.fill("diff with random");
	await expect(dialog.getByRole("option", { name: /Test diff/ })).toBeVisible();
	await dialog.getByRole("tab", { name: "Code" }).click();
	await expect(search).toHaveValue("diff with random");
	await dialog.getByRole("button", { name: "Show file filters" }).click();
	await dialog.getByLabel("Files to include").fill("peek.ts");
	await dialog.getByRole("button", { name: "Match case" }).click();
	await search.fill("example");
	await expect(dialog.getByText("No matches")).toBeVisible();
	await search.fill("Example");
	await expect(dialog.getByRole("option")).toHaveCount(2);
	await search.press("ArrowDown");
	await search.press("Enter");
	const pane = page.locator('[data-source-view="peek.ts"]');
	await expect(pane.getByRole("status")).toHaveText("2 of 2");
	await expect(pane.locator("mark").nth(1)).toHaveAttribute(
		"data-current",
		"true",
	);
	await expect(input).toHaveValue("Keep my message");
});

test("question mark searches the tree and highlights each occurrence in the viewer", async ({
	page,
}) => {
	await page.emulateMedia({ colorScheme: "dark" });
	await writeFile(
		workspacePath("match.go"),
		"package demo\n// matchTest matchTest\n",
	);
	await writeFile(workspacePath("match2.go"), "// matchTest\n");
	await composer(page);
	await openFiles(page);
	const filter = page.getByRole("textbox", { name: "Filter files" });
	await filter.fill("? matchTest");
	await expect(page.getByText("3 matches in 2 files")).toBeVisible();
	const second = page.getByTitle("match.go:2:14", { exact: true });
	await expect(second.locator("mark")).toHaveCSS("white-space", "pre");
	await second.click();
	const pane = page.locator('[data-source-view="match.go"]');
	await expect(pane.getByRole("status")).toHaveText("2 of 2");
	await expect(pane.getByRole("textbox", { name: "Find in file" })).toHaveValue(
		"matchTest",
	);
	await page.screenshot({ path: test.info().outputPath("tree-search.png") });
	await pane.getByRole("button", { name: "Next match" }).click();
	await expect(pane.getByRole("status")).toHaveText("1 of 2");
	await pane.getByRole("button", { name: "Use regular expression" }).click();
	await pane.getByRole("textbox", { name: "Find in file" }).fill("matchT.st");
	await expect(pane.locator("mark")).toHaveCount(2);
	await page.getByTitle("match2.go:1:4", { exact: true }).click();
	await expect(page.locator('[data-source-view="match2.go"] mark')).toHaveText(
		"matchTest",
	);
	const results = page.getByRole("group", { name: "Matching lines" });
	await results
		.getByRole("button", { name: "Collapse matches in match.go" })
		.click();
	await expect(results.getByTitle("match.go:2:14")).toHaveCount(0);
	await results.getByTitle("match.go", { exact: true }).click();
	await expect(pane.getByRole("status")).toHaveText("1 of 2");
	await filter.press("Escape");
	await expect(
		page.getByRole("tree", { name: "Workspace files" }),
	).toBeVisible();
});

test("file filter keyboard navigation follows visible results and scrolls to the matched column", async ({
	page,
}) => {
	const sample =
		"const label = 'searchColumn " + "X".repeat(400) + " searchColumn';";
	await writeFile(
		workspacePath("search-column.ts"),
		"// row\n".repeat(250) + sample + "\n",
	);
	await writeFile(workspacePath("search-next.ts"), "// searchColumn\n");
	await composer(page);
	await openFiles(page);
	const list = page.locator('[data-workspace-list="files"]');
	const filter = list.getByRole("textbox", { name: "Filter files" });
	await filter.fill("search-next");
	await expect(
		list.getByRole("button", { name: "search-next.ts", exact: true }),
	).toBeVisible();
	await filter.press("ArrowUp");
	await filter.press("Enter");
	await expect(
		page.locator('[data-source-view="search-next.ts"]'),
	).toBeVisible();
	await page.getByRole("button", { name: "File view settings" }).click();
	await page.getByRole("menuitemcheckbox", { name: "Word wrap" }).click();
	await page.keyboard.press("Escape");
	await filter.fill("? searchColumn");
	await expect(list.getByText("3 matches in 2 files")).toBeVisible();
	await list
		.getByRole("button", { name: "Remove search-next.ts from results" })
		.click();
	await expect(list.getByText("2 matches in 1 file")).toBeVisible();
	await expect(list.locator("mark").last()).toBeInViewport({ ratio: 1 });
	await filter.press("ArrowUp");
	await filter.press("Enter");
	const pane = page.locator('[data-source-view="search-column.ts"]');
	await expect(pane.getByRole("status")).toHaveText("2 of 2");
	const row = pane.locator('[data-code-row="250"]');
	await expect(row.locator("mark[data-current]")).toBeInViewport();
	await expect(row.locator("[data-line-text]")).toHaveText(sample);
	await expect(row.locator('[class^="th-"]').first()).toBeVisible();
	await pane.getByRole("button", { name: "Next match" }).click();
	await expect(pane.getByRole("status")).toHaveText("1 of 2");
	await expect(row.locator("mark[data-current]")).toBeInViewport();
	await list.getByRole("button", { name: "Use regular expression" }).click();
	await filter.fill("? (?i)searchcolumn");
	await expect(list.getByText("3 matches in 2 files")).toBeVisible();
	await list.getByTitle("search-next.ts:1:4", { exact: true }).click();
	await expect(
		page.locator('[data-source-view="search-next.ts"] mark[data-current]'),
	).toHaveText("searchColumn");
});

test("file view settings apply to code, preserve copied text and survive reloads", async ({
	page,
}) => {
	const text = "\tconst    hello = 9;";
	await writeFile(workspacePath("view-options.ts"), text + "\n");
	await composer(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: "view-options.ts" }).click();
	const button = page.getByRole("button", { name: "File view settings" });
	await button.click();
	const menu = page.getByRole("menu", { name: "File view settings" });
	await expect(
		menu.getByRole("menuitem", { name: /File tree position/ }),
	).toHaveCount(0);
	const wrap = menu.getByRole("menuitemcheckbox", { name: "Word wrap" });
	await wrap.click();
	await expect(wrap).toHaveAttribute("aria-checked", "false");
	await menu.getByRole("menuitem", { name: /Tab size/ }).hover();
	await page.getByRole("menuitemradio", { name: "2", exact: true }).click();
	const code = page.locator('[data-code-rows="view-options.ts"]');
	await expect(code).toHaveCSS("tab-size", "2");
	await menu.getByRole("menuitem", { name: "More settings" }).hover();
	const more = page.getByRole("menu", { name: "More settings" });
	await expect(more).toBeVisible();
	await page.screenshot({ path: test.info().outputPath("file-settings.png") });
	for (const name of ["Show whitespace", "Scroll past end", "Preview tabs"])
		await more.getByRole("menuitemcheckbox", { name }).click();
	await expect(
		page.getByRole("tab", { name: /view-options.ts/ }),
	).not.toHaveAttribute("data-tab-preview", "true");
	await expect(code.locator(".code-tab")).toHaveCount(1);
	await expect(code.locator("[data-line-text]").first()).toHaveText(text, {
		useInnerText: true,
	});
	await expect(page.locator("[data-scroll-past-end]")).toBeAttached();
	await page.reload();
	await composer(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: "view-options.ts" }).click();
	await expect(code).toHaveCSS("tab-size", "2");
	await expect(code.locator(".code-tab")).toHaveCount(1);
	await expect(code.locator("[data-line-text]").first()).toHaveCSS(
		"white-space",
		"pre",
	);
	await expect(
		page.getByRole("tab", { name: /view-options.ts/ }),
	).not.toHaveAttribute("data-tab-preview", "true");
});

test("standalone line prompts persist, support multiple comments and remove cleanly", async ({
	page,
}) => {
	const input = await composer(page);
	await openFiles(page);
	await page.getByRole("treeitem", { name: "editable.txt" }).click();
	const add = async (line: number, body: string) => {
		await page
			.getByRole("button", { name: "Add comment on line " + line, exact: true })
			.click();
		const field = page.getByRole("textbox", {
			name: "Tell Wingman what to change",
		});
		await field.fill(body);
		await field.press("Enter");
	};
	await add(1, "explain this selected line");
	await add(2, "Remove the trailing blank");
	const cards = page.locator("[data-chat-composer] [data-line-card]");
	await expect(cards).toHaveCount(2);
	await expect(input).toHaveValue("");
	await page.reload();
	await expect(cards).toHaveCount(2);
	await openFiles(page);
	await page.getByRole("treeitem", { name: "editable.txt" }).click();
	await expect(page.locator("[data-line-added]")).toHaveCount(2);
	await cards.last().getByRole("button", { name: "Remove attachment" }).click();
	await expect(page.locator("[data-line-added]")).toHaveCount(1);
	await input.press("Enter");
	await expect(page.getByText("Received line context.")).toBeVisible();
	await expect(
		page.locator('[data-entry-id^="user:"] [data-line-card]'),
	).toHaveCount(1);
});

test("the design canvas edits artboards on disk and stages comments", async ({
	page,
}) => {
	const folder = join(process.env.E2E_WORKSPACE!, "designs/untitled");
	const source = () => readFile(join(folder, "desktop.html"), "utf8");
	await composer(page);
	const menu = await openWorkspaceMenuViews(page);
	await menu.getByRole("menuitem", { name: "Design", exact: true }).click();
	await page.getByRole("button", { name: "Desktop", exact: true }).click();
	await expect(
		page.locator("[data-chat-composer]").getByText("designs/untitled"),
	).toBeVisible();

	const artboard = page.locator('[data-artboard="desktop"]');
	await expect(artboard.locator("iframe")).toHaveAttribute(
		"sandbox",
		"allow-scripts allow-same-origin",
	);
	const heading = artboard
		.locator("iframe")
		.contentFrame()
		.getByRole("heading");
	const surface = artboard.locator("[data-design-surface]");
	const clickHeading = async (action: "click" | "dblclick") => {
		const box = (await heading.boundingBox())!;
		await page.mouse[action](box.x + 20, box.y + box.height / 2);
	};
	await expect(heading).toHaveText("Heading");
	await clickHeading("click");
	await expect(surface.locator('[data-design-selection="h1"]')).toBeVisible();
	const size = page.getByRole("textbox", { name: "Font size" });
	await size.fill("90");
	await size.press("Enter");
	await expect.poll(source).toContain('<h1 style="font-size: 90px">Heading');

	await clickHeading("dblclick");
	await expect(heading).toBeFocused();
	await page.keyboard.type("Beans & bread");
	await page.keyboard.press("Enter");
	await expect.poll(source).toContain(">Beans &amp; bread</h1>");
	await page.keyboard.press("ControlOrMeta+z");
	await expect.poll(source).toContain(">Heading</h1>");

	await page.keyboard.press("Escape");
	await page.getByRole("button", { name: "Controls and properties" }).click();
	await page.getByRole("slider", { name: /Corners/ }).fill("28");
	await expect
		.poll(() => readFile(join(folder, "tokens.css"), "utf8"))
		.toContain("--radius: 28px;");

	await writeFile(
		join(folder, "desktop.html"),
		(await source()).replace(">Heading<", ">Changed by the agent<"),
	);
	await expect(heading).toHaveText("Changed by the agent");
	await page.keyboard.press("c");
	await clickHeading("click");
	await page
		.getByRole("textbox", { name: "Tell Wingman what to change" })
		.fill("Use a warmer tone");
	await page.keyboard.press("Enter");
	const line = (await source())
		.split("\n")
		.findIndex((text) => text.includes("<h1"));
	await expect(
		page.locator("[data-chat-composer] [data-line-card]"),
	).toContainText(`desktop.html:${line + 1}`);
	await expect(artboard.locator("[data-design-pin]")).toBeVisible();
});

test("importing a CSV starts a data design", async ({ page }) => {
	const chat = await composer(page);
	const menu = await openWorkspaceMenuViews(page);
	await menu.getByRole("menuitem", { name: "Design", exact: true }).click();
	await page.getByRole("button", { name: "Data", exact: true }).click();
	await page.getByLabel("Import data").setInputFiles({
		name: "Orders 2026.csv",
		mimeType: "text/csv",
		buffer: Buffer.from("month,orders\n2026-01,3\n"),
	});
	await expect(chat).toHaveValue(
		"Build a dashboard from data/orders-2026.csv.",
	);
	expect(
		await readFile(
			join(
				process.env.E2E_WORKSPACE!,
				"designs/dashboard/data/orders-2026.csv",
			),
			"utf8",
		),
	).toBe("month,orders\n2026-01,3\n");
});

test("design data imports preserve existing files and colliding names", async ({
	page,
}) => {
	const { source } = await openDesign(page, "imports", {
		"panel.html": "<h1>Report</h1>",
		"data/orders-2026.csv": "original",
	});
	await page.getByLabel("Import data").setInputFiles(
		["Orders 2026.csv", "orders-2026.csv"].map((name, index) => ({
			name,
			mimeType: "text/csv",
			buffer: Buffer.from("import " + index),
		})),
	);
	await page.getByRole("button", { name: "Controls and properties" }).click();
	const panel = page.getByRole("complementary", { name: "Properties" });
	await expect(
		panel.getByRole("button", { name: /orders-2026.*\.csv/ }),
	).toHaveCount(3);
	expect(await source("data/orders-2026.csv")).toBe("original");
	expect(await source("data/orders-2026 copy.csv")).toBe("import 0");
	expect(await source("data/orders-2026 copy 2.csv")).toBe("import 1");
});

async function openDesign(
	page: Page,
	name: string,
	files: Record<string, string>,
) {
	const folder = join(process.env.E2E_WORKSPACE!, "designs", name);
	for (const [file, content] of Object.entries(files)) {
		await mkdir(dirname(join(folder, file)), { recursive: true });
		await writeFile(join(folder, file), content);
	}
	const chat = await composer(page);
	const menu = await openWorkspaceMenuViews(page);
	await menu.getByRole("menuitem", { name: "Design", exact: true }).click();
	await page.getByRole("button", { name, exact: true }).click();
	const content = (board: string) =>
		// A refresh keeps the outgoing frame visible while the next one loads.
		page.locator(`[data-artboard="${board}"] iframe`).last().contentFrame();
	const at = async (
		target: Locator,
		action: "click" | "dblclick" = "click",
	) => {
		const box = (await target.boundingBox())!;
		await page.mouse[action](box.x + 8, box.y + 8);
	};
	return {
		chat,
		content,
		at,
		source: (file: string) => readFile(join(folder, file), "utf8"),
		write: (file: string, text: string) => writeFile(join(folder, file), text),
	};
}

test("design updates replace the visible starter even when an older desktop host is shared", async ({
	page,
}) => {
	// A busy host can outlive the window that started it. Old hosts return
	// the saved page for /preview, so waiting for a layout message hangs.
	await page.route(/\/api\/workspace(?:\?.*)?$/, async (route) => {
		const response = await route.fetch();
		const workspace = await response.json();
		delete workspace.designPreview;
		delete workspace.designFiles;
		await route.fulfill({ response, json: workspace });
	});
	await page.route("**/preview?**", (route) => {
		const url = new URL(route.request().url());
		url.searchParams.delete("design");
		return route.continue({ url: url.href });
	});
	const document = (title: string, text: string) =>
		`<!doctype html><html><head><title>${title}</title><meta name="artboard" content="width=816, height=1056"><link rel="stylesheet" href="tokens.css"></head><body><main><h1>${text}</h1></main></body></html>`;
	const { content, source, write } = await openDesign(page, "event-flyer", {
		"letter.html": document("Letter", "Heading"),
		"tokens.css": "body { background: white }",
	});
	const heading = content("letter").getByRole("heading");
	await expect(heading).toBeVisible();
	await expect(heading).toHaveText("Heading");
	await page.getByRole("button", { name: "Layers", exact: true }).click();
	await Promise.all([
		write("letter.html", document("Invitation", "Happy New Year")),
		write("tokens.css", "body { background: #17102b; color: white }"),
	]);
	const layer = page.getByRole("treeitem", { name: "Happy New Year" });
	await expect(layer).toBeVisible();
	await expect(heading).toHaveText("Happy New Year");
	await expect(heading).toBeVisible();
	const frames = page.locator('[data-artboard="letter"] iframe');
	await expect(frames).toHaveCount(1);
	await expect(frames).toHaveAttribute("sandbox", "allow-scripts");
	await expect(content("letter").locator("body")).toHaveCSS(
		"background-color",
		"rgb(23, 16, 43)",
	);
	await layer.press("Enter");
	await expect(layer).toHaveAttribute("aria-selected", "true");
	await layer.press("Enter");
	await expect(heading).toBeFocused();
	await page.keyboard.type("Welcome");
	await page.keyboard.press("Enter");
	await expect.poll(() => source("letter.html")).toContain("<h1>Welcome</h1>");
	await write("tokens.css", "body { background: #204060; color: white }");
	await expect(content("letter").locator("body")).toHaveCSS(
		"background-color",
		"rgb(32, 64, 96)",
	);
	await expect(heading).toBeVisible();
	await expect(heading).toHaveText("Welcome");
	await expect(frames).toHaveCount(1);
	await page.getByRole("button", { name: "Present Invitation" }).click();
	await expect(
		page
			.locator('iframe[title="Invitation"]')
			.contentFrame()
			.getByRole("heading"),
	).toHaveText("Welcome");
});

test("design titles remain clickable when a nested layer is selected", async ({
	page,
}) => {
	const { content, source, at } = await openDesign(page, "styled-title", {
		"letter.html":
			'<title>Flyer</title><meta name="artboard" content="width=816, height=1056"><style>h1{font-size:49px;margin:150px 60px;text-align:center}span{display:block;font-size:160px}</style><h1>Hello <span>2027!</span></h1>',
		"bad.html": "\u0000binary",
	});
	await expect(
		page.getByText(/Could not open as text.*bad\.html/),
	).toBeVisible();
	await expect(page.locator("[data-artboard]")).toHaveCount(1);
	await page.getByRole("button", { name: "Layers", exact: true }).click();
	const heading = content("letter").getByRole("heading");
	await expect(heading).toBeVisible();
	const year = page.getByRole("treeitem", { name: "2027!" });
	await year.click();
	await expect(year).toHaveAttribute("aria-selected", "true");
	await page.getByRole("button", { name: "Edit text", exact: true }).click();
	await expect(heading.locator("span")).toBeFocused();
	await page.keyboard.type("2028!");
	await page.keyboard.press("Enter");
	await expect
		.poll(() => source("letter.html"))
		.toContain("<h1>Hello <span>2028!</span></h1>");
	await page.getByRole("button", { name: "Edit text", exact: true }).click();
	await expect(heading.locator("span")).toBeFocused();
	await page.keyboard.press("Escape");
	await expect(page.locator('[data-design-selection="span"]')).toBeVisible();
	const box = (await heading.boundingBox())!;
	await page.mouse.dblclick(box.x + box.width / 2, box.y + 8);
	await expect(heading).toBeFocused();
	await page.keyboard.type("Welcome");
	await page.keyboard.press("Enter");
	await expect
		.poll(() => source("letter.html"))
		.toContain("<h1>Welcome <span>2028!</span></h1>");
	await expect(page.locator('[data-design-selection="h1"]')).toBeVisible();
	await at(heading.locator("span"));
	await expect(page.getByRole("treeitem", { name: "2028!" })).toHaveAttribute(
		"aria-selected",
		"true",
	);
	expect(await source("bad.html")).toBe("\u0000binary");
});

test("the design canvas edits headings with markup and leaves data to scripts", async ({
	page,
}) => {
	const { content, at, source, write } = await openDesign(page, "report", {
		"data/sales.csv": "month,sales\n1,120\n",
		"overview.html": `<!doctype html>
<html><head><title>Overview</title>
<meta name="artboard" content="width=600, height=400"></head>
<body>
<h1>Good<br>things <em>today</em></h1>
<p>Total <b id="total"></b></p>
<div id="rows"></div>
<script>
fetch("data/sales.csv").then((response) => response.text()).then((text) => {
	document.querySelector("#total").textContent = text.split(",").at(-1).trim();
	document.querySelector("#rows").innerHTML = '<div style="height: 700px">Rows</div>';
});
</script>
</body></html>`,
	});
	const overview = content("overview");
	await expect(overview.getByText("120")).toBeVisible();
	// The artboard grows with what the script draws.
	await expect
		.poll(async () =>
			page
				.locator('[data-artboard="overview"]')
				.evaluate((element) => (element as HTMLElement).offsetHeight),
		)
		.toBeGreaterThan(700);

	const heading = overview.getByRole("heading");
	await at(heading, "dblclick");
	await expect(heading).toBeFocused();
	// Collapse the initial selection at the end in both WebKit and Chromium.
	await page.keyboard.press("ArrowRight");
	await page.keyboard.type("!");
	await page.keyboard.press("Enter");
	const canvas = page.locator("[data-design-canvas]");
	await page.getByRole("button", { name: "Present", exact: true }).focus();
	await page.keyboard.press("Tab");
	await canvas.focus();
	expect(await canvas.evaluate((el) => el.matches(":focus-visible"))).toBe(
		true,
	);
	await expect(canvas).toHaveCSS("outline-style", "none");
	const saved = async () =>
		/<h1>(.*)<\/h1>/.exec(await source("overview.html"))![1];
	await expect.poll(saved).toContain("!");
	expect((await saved()).replace("!", "")).toBe(
		"Good<br>things <em>today</em>",
	);

	await at(overview.getByText("120"), "dblclick");
	await expect(
		page.getByText("The page fills in this text itself."),
	).toBeVisible();
	expect(await source("overview.html")).toContain('<b id="total"></b>');

	// Another element of the same kind now has the selected element's id.
	await at(heading);
	await expect(page.locator("[data-design-selection]")).toBeVisible();
	await write(
		"overview.html",
		(await source("overview.html")).replace("<h1>", "<h1>New</h1><h1>"),
	);
	await expect(overview.getByRole("heading", { name: "New" })).toBeVisible();
	await expect(page.locator("[data-design-selection]")).toHaveCount(0);
});

test("the design canvas reports broken pages and accepts images", async ({
	page,
}) => {
	const { chat, content, source } = await openDesign(page, "problems", {
		"01-broken.html": `<title>Broken</title><meta name="artboard" content="width=600, height=400"><p style="width: 900px">Wide</p><script>missing()</script>`,
		"02-fine.html": `<title>Fine</title><meta name="artboard" content="width=600, height=400"><a href="#">Link</a>`,
	});
	const problems = page.getByRole("button", { name: "Problems in Broken" });
	await expect(problems).toHaveAttribute(
		"title",
		/missing is not defined|Can't find variable: missing/,
	);
	await expect(problems).toHaveAttribute("title", /wider than the artboard/);
	await expect(
		page.getByRole("button", { name: "Problems in Fine" }),
	).toHaveCount(0);
	await problems.click();
	await expect(chat).toHaveValue(/^Fix these problems in 01-broken\.html:/);

	await page.locator('[data-artboard="02-fine"]').evaluate((element) => {
		const bytes = Uint8Array.from(
			atob(
				"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
			),
			(character) => character.charCodeAt(0),
		);
		const dataTransfer = new DataTransfer();
		dataTransfer.items.add(
			new File([bytes], "My Photo.png", { type: "image/png" }),
		);
		const { x, y } = element.getBoundingClientRect();
		element.dispatchEvent(
			new DragEvent("drop", {
				bubbles: true,
				cancelable: true,
				clientX: x + 30,
				clientY: y + 30,
				dataTransfer,
			}),
		);
	});
	await expect
		.poll(() => source("02-fine.html"))
		.toContain('<img src="images/my-photo.png"');
	await expect
		.poll(() =>
			content("02-fine")
				.locator("img")
				.evaluate((image) => (image as HTMLImageElement).naturalWidth),
		)
		.toBe(1);

	await page
		.locator('[data-artboard="02-fine"]')
		.getByText("Fine", { exact: true })
		.dblclick();
	const name = page.getByRole("textbox", { name: "Artboard name" });
	await expect(name).toBeFocused();
	await name.fill("Better");
	await name.press("Enter");
	await expect(name).toHaveCount(0);
	await expect
		.poll(() => source("02-fine.html"))
		.toContain("<title>Better</title>");

	// The arrow keys still turn pages after a click into the page.
	await page.getByRole("button", { name: "Present Better" }).click();
	const presented = page.locator('iframe[title="Better"]').contentFrame();
	await presented.getByRole("link", { name: "Link" }).click();
	await page.keyboard.press("ArrowLeft");
	await expect(page.locator('iframe[title="Broken"]')).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(page.locator("[data-design-canvas]")).toBeVisible();
});

test("design review stages a request with the chosen artboard and preserves the draft", async ({
	page,
}) => {
	const original = "<title>Checkout</title><main>Confirm order</main>";
	const { chat, source } = await openDesign(page, "review", {
		"01-list.html": "<title>Cart</title><main>Items</main>",
		"02-detail.htm": original,
	});
	await chat.fill("Pay attention to keyboard navigation.");
	await page.getByRole("button", { name: "Checkout actions" }).click();
	await page.getByRole("menuitem", { name: "Review artboard" }).click();
	await expect(chat).toHaveValue(
		/^Pay attention to keyboard navigation\.\nReview "Checkout".*Leave files unchanged\.$/,
	);
	const draft = page.locator("[data-chat-composer]");
	await expect(draft).toContainText("02-detail.htm");
	await expect(draft).toContainText("designs/review");
	expect(await source("02-detail.htm")).toBe(original);
});

test("design text edits keep line breaks and respect an intervening agent edit", async ({
	page,
}) => {
	const { content, at, source, write } = await openDesign(page, "revisions", {
		"page.html": "<h1>Original</h1>",
	});
	const heading = content("page").getByRole("heading");
	await expect(heading).toHaveText("Original");
	await at(heading, "dblclick");
	await expect(heading).toBeFocused();
	await page.keyboard.type("A & B");
	await page.keyboard.press("Shift+Enter");
	await page.keyboard.type("Next");
	await page.keyboard.press("Enter");
	await expect.poll(() => source("page.html")).toContain("A &amp; B<br>Next");
	await expect(heading).toHaveText("A & BNext");
	await at(heading, "dblclick");
	await expect(heading).toBeFocused();
	await page.keyboard.type("Unsaved draft");
	await write("page.html", "<title>Updated</title><h1>Agent edit</h1>");
	await expect(
		page.getByRole("button", { name: "Present Updated" }),
	).toBeVisible();
	await page.keyboard.press("Enter");
	await expect(heading).toHaveText("Agent edit");
	await expect(page.locator("[data-design-surface]")).toBeVisible();
	await expect(
		page.getByText(/just changed, so your edit was not saved/),
	).toBeVisible();
	expect(await source("page.html")).toBe(
		"<title>Updated</title><h1>Agent edit</h1>",
	);
});

test("design rename and delete preserve intervening edits", async ({
	page,
}) => {
	const { source, write } = await openDesign(page, "edit-conflict", {
		"page.html": "<title>Original</title><h1>Before</h1>",
	});
	await page.getByRole("button", { name: "Original actions" }).click();
	await page.getByRole("menuitem", { name: "Rename" }).click();
	const name = page.getByRole("textbox", { name: "Artboard name" });
	await name.fill("User title");
	const edited = "<title>New title</title><h1>After</h1>";
	await write("page.html", edited);
	await expect(
		page.getByRole("button", { name: "New title actions" }),
	).toBeVisible();
	await name.press("Enter");
	await expect(
		page.getByText(/just changed, so your edit was not saved/),
	).toBeVisible();
	expect(await source("page.html")).toBe(edited);

	const openDelete = async () => {
		await page.getByRole("button", { name: "New title actions" }).click();
		await page.getByRole("menuitem", { name: /Delete/ }).click();
		return page
			.getByRole("dialog", { name: "Delete artboard?" })
			.getByRole("button", { name: "Delete" });
	};
	const confirm = await openDelete();
	const latest = edited + "<p>New paragraph</p>";
	await write("page.html", latest);
	await confirm.click();
	await expect(page.getByText(/artboard was not deleted/)).toBeVisible();
	expect(await source("page.html")).toBe(latest);
	await expect(
		page
			.locator("[data-artboard] iframe")
			.last()
			.contentFrame()
			.getByText("New paragraph"),
	).toBeVisible();
	await (await openDelete()).click();
	await expect(page.getByText("Nothing here yet")).toBeVisible();
	await expect(source("page.html")).rejects.toMatchObject({ code: "ENOENT" });
});

test("design movement, undo and duplicate keep artboards separate and in view", async ({
	page,
}) => {
	const artboard = (title: string) =>
		`<title>${title}</title><meta name="artboard" content="width=440, height=300"><h1>${title}</h1>`;
	const { content, source, at } = await openDesign(page, "positions", {
		"first.html": artboard("First"),
		"second.html": artboard("Second"),
	});
	const info = async (name: string) =>
		readArtboard(await source(name + ".html"), name);
	await expect(content("first").getByRole("heading")).toBeVisible();
	await at(content("first").getByRole("heading"), "dblclick");
	await expect(content("first").getByRole("heading")).toBeFocused();
	await page.keyboard.type("Edited");
	await page.keyboard.press("Enter");
	await expect.poll(() => source("first.html")).toContain("<h1>Edited</h1>");
	const name = page.getByRole("button", {
		name: "Select First, artboard 1 of 2",
	});
	const box = (await name.boundingBox())!;
	await page.mouse.move(box.x + 20, box.y + 15);
	await page.mouse.down();
	await page.mouse.move(box.x - 60, box.y - 45, { steps: 5 });
	await page.mouse.up();
	await expect.poll(async () => (await info("first")).x).toBeLessThan(0);
	await expect.poll(async () => (await info("second")).x).toBe(560);
	const canvas = page.locator("[data-pan-zoom-preview]");
	await page.getByRole("button", { name: "Fit to view" }).click();
	const first = page.locator('[data-artboard="first"]');
	await expect
		.poll(async () => (await first.boundingBox())!.x)
		.toBeGreaterThan((await canvas.boundingBox())!.x);
	const root = page.locator("[data-design-canvas]");
	await root.press("ControlOrMeta+z");
	await expect.poll(async () => (await info("first")).x).toBe(0);
	await root.press("ControlOrMeta+Shift+z");
	await expect.poll(async () => (await info("first")).x).toBeLessThan(0);
	await root.press("ControlOrMeta+z");
	await expect.poll(async () => (await info("first")).x).toBe(0);
	await root.press("ControlOrMeta+z");
	await expect.poll(() => source("first.html")).toContain("<h1>First</h1>");
	expect((await info("first")).x).toBe(0);
	await page.getByRole("button", { name: "First actions" }).click();
	await page.getByRole("menuitem", { name: "Duplicate" }).click();
	await expect(content("first-2").getByRole("heading")).toHaveText("First");
	expect((await info("first-2")).x).toBeGreaterThanOrEqual(560 + 440);
});

test("design layers select nested elements and keep the active artboard for export", async ({
	page,
}) => {
	const { content, source } = await openDesign(page, "layers-demo", {
		"01-overview.html":
			'<title>Overview</title><meta name="artboard" content="width=480, height=340"><h1>Overview</h1>',
		"02-detail.html":
			'<title>Detail</title><meta name="artboard" content="width=480, height=340"><style>body{font: 20px/1.4 system-ui;margin:48px}h1{font-weight:500}button{font:inherit;color:white;background:#1545a8;border:0;border-radius:6px;padding:6px 16px}</style><main aria-label="Content"><h1>Order history</h1><button>See orders</button><p>Member status</p></main>',
	});
	const heading = content("02-detail").getByRole("heading");
	await expect(heading).toHaveText("Order history");
	const title = page.getByRole("button", {
		name: "Select Detail, artboard 2 of 2",
	});
	const overview = (await heading.boundingBox())!;
	await title.press("Enter");
	const layers = page.getByRole("tree", { name: "Layers" });
	const parent = layers.getByRole("treeitem", { name: "Content" });
	await expect(parent).toBeFocused();
	const result = await new AxeBuilder({ page })
		.include('[aria-label="Artboard layers"]')
		.withTags(["wcag2a", "wcag2aa"])
		.analyze();
	expect(result.violations).toEqual([]);
	await expect
		.poll(async () => (await heading.boundingBox())!.width)
		.toBeGreaterThan(overview.width);
	await parent.press("ArrowLeft");
	await expect(layers.getByRole("treeitem")).toHaveCount(1);
	await parent.press("ArrowRight");
	await parent.press("ArrowDown");
	const item = layers.getByRole("treeitem", { name: "Order history" });
	await expect(item).toBeFocused();
	await item.press("Enter");
	await expect(item).toHaveAttribute("aria-selected", "true");
	await expect(page.locator('[data-design-selection="h1"]')).toBeVisible();
	await page.screenshot({ path: test.info().outputPath("design-layers.png") });
	await item.press("Enter");
	await expect(heading).toBeFocused();
	await page.keyboard.type("Saved orders");
	await page.keyboard.press("Enter");
	await expect
		.poll(() => source("02-detail.html"))
		.toContain("<h1>Saved orders</h1>");
	const button = layers.getByRole("treeitem", { name: "See orders" });
	await button.click();
	await expect(button).toHaveAttribute("aria-selected", "true");
	await button.press("c");
	const comment = page.getByRole("textbox", {
		name: "Tell Wingman what to change",
	});
	await comment.fill("Use a clearer action");
	await comment.press("Enter");
	const card = page.locator("[data-chat-composer] [data-line-card]");
	await card.locator("summary").click();
	await expect(card.locator("pre")).toHaveText("<button>See orders</button>");
	await expect(card).toContainText("Detail · <button> at");
	await page.getByRole("button", { name: "Export", exact: true }).click();
	const downloading = page.waitForEvent("download");
	await page.getByRole("menuitem", { name: /^Download HTML/ }).click();
	expect((await downloading).suggestedFilename()).toBe("02-detail.html");
	await page.getByRole("button", { name: "Present", exact: true }).click();
	await expect(
		page.locator('iframe[title="Detail"]').contentFrame().getByRole("heading"),
	).toHaveText("Saved orders");
});

test("exported designs work without their folder", async ({
	page,
	context,
}) => {
	await context.addInitScript(() => {
		window.print = () => {};
	});
	const { content, write } = await openDesign(page, "shareable", {
		"tokens.css": '@import "./theme/colors.css";',
		"theme/colors.css": ":root { --accent: rgb(1, 2, 3); }",
		"data/sales.csv": "month,sales\n1,120\n",
		"data/internal.csv": "other dashboard data",
		"notes.md": "unpublished notes",
		"sales.js": `fetch("data/sales.csv").then((response) => response.text()).then((text) => {
	document.querySelector("#total").textContent = "Total " + text.split(",").at(-1).trim();
});`,
		"01-sales.html": `<!doctype html><html><head><title>Sales</title><meta name="artboard" content="width=600, height=400"><link rel="stylesheet" href="tokens.css"><script src="sales.js" defer></script></head><body><p id="total" style="color: var(--accent)">Loading</p></body></html>`,
	});
	await expect(content("01-sales").getByText("Total 120")).toBeVisible();

	const menu = page.getByRole("button", { name: "Export" });
	await menu.click();
	const download = page.waitForEvent("download");
	await page.getByRole("menuitem", { name: /^Download HTML/ }).click();
	const shared = await context.newPage();
	const file = join(process.env.E2E_WORKSPACE!, "shared-design.html");
	await (await download).saveAs(file);
	const bytes = await readFile(file, "utf8");
	expect(bytes).not.toContain("other dashboard data");
	expect(bytes).not.toContain("unpublished notes");
	await shared.goto(pathToFileURL(file).href);
	const total = shared.getByText("Total 120");
	await expect(total).toBeVisible();
	await expect(total).toHaveCSS("color", "rgb(1, 2, 3)");
	await shared.close();

	await menu.click();
	await page.getByRole("menuitem", { name: /^Print or save as PDF/ }).click();
	const printed = page
		.locator('iframe[aria-hidden="true"]')
		.contentFrame()
		.locator("iframe")
		.contentFrame();
	await expect(printed.locator("#total")).toHaveText("Total 120");

	await write(
		"sales.js",
		'document.querySelector("#total").textContent = "New script";',
	);
	await expect(content("01-sales").getByText("New script")).toBeVisible();
});

test("designs are found by their tag without delaying the start screen", async ({
	page,
}) => {
	const workspace = process.env.E2E_WORKSPACE!;
	const tagged = (title: string) =>
		`<!doctype html><html><head><title>${title}</title><meta\n  name="artboard"\n  content="width=600, height=400"\n><link rel="stylesheet" href="mock.css"></head><body><h1>${title}</h1></body></html>`;
	for (const [file, content] of Object.entries({
		"designs/old-logos/logo.png": "png",
		"docs/mockups/checkout.html": tagged("Checkout mockup"),
		"docs/mockups/mock.css": "h1 { color: rgb(1, 2, 3); }",
		"docs/mockups/notes.html": "<title>Notes</title><p>Ordinary page</p>",
		"docs/mockups/unrelated.txt": "text",
		"docs/plain/index.html": "<title>Plain</title><p>No tag</p>",
		"docs/forms/index.html": '<form><input name="artboard"></form>',
		"docs/samples/sample.html": '<!-- <meta name="artboard"> -->',
		"docs/scripts/preview.html":
			"<script>const tag = '<meta name=\"artboard\">'</script>",
		"node_modules/kit/demo/page.html": tagged("Package demo"),
	})) {
		await mkdir(dirname(join(workspace, file)), { recursive: true });
		await writeFile(join(workspace, file), content);
	}
	let release = () => {};
	const held = new Promise<void>((resolve) => (release = resolve));
	let scans = 0;
	await page.route("**/api/workspace/artboards", async (route) => {
		scans++;
		await held;
		await route.continue();
	});
	const { content } = await openDesign(page, "found-at-once", {
		"page.html": "<title>Untagged</title><h1>Untagged</h1>",
	});
	// Opened while the search was still waiting.
	await expect(content("page").getByRole("heading")).toHaveText("Untagged");
	expect(scans).toBe(1);

	await page.getByRole("button", { name: "found-at-once" }).last().click();
	await page.getByRole("menuitem", { name: "All designs" }).click();
	const start = page.getByRole("button", { name: "mockups docs" });
	await expect(
		page.getByRole("button", { name: "found-at-once", exact: true }),
	).toBeVisible();
	await expect(start).toHaveCount(0);
	await expect.poll(() => scans).toBe(2);
	release();
	await expect(start).toBeVisible();
	for (const name of [
		/old-logos/,
		/^plain/,
		/^demo/,
		/^forms docs/,
		/^samples docs/,
		/^scripts docs/,
	])
		await expect(page.getByRole("button", { name })).toHaveCount(0);

	await start.click();
	const heading = content("checkout").getByRole("heading");
	await expect(heading).toHaveCSS("color", "rgb(1, 2, 3)");
	await expect(page.locator("[data-artboard]")).toHaveCount(1);
	await writeFile(
		join(workspace, "docs/mockups/mock.css"),
		"h1 { color: rgb(4, 5, 6); }",
	);
	await expect(heading).toHaveCSS("color", "rgb(4, 5, 6)");
	await page.getByRole("button", { name: "mockups", exact: true }).click();
	await expect(
		page.getByRole("menuitem", { name: "All designs" }),
	).toBeVisible();
	await expect(page.getByRole("menuitem", { name: "Rename" })).toHaveCount(0);
	await page.getByRole("menuitem", { name: "All designs" }).click();
	await expect(start).toBeVisible();
	expect(scans).toBe(2);
	await writeFile(join(workspace, "docs/mockups/checkout.html"), "<p>Done</p>");
	await page.getByRole("button", { name: "Refresh designs" }).click();
	await expect(start).toHaveCount(0);
	expect(scans).toBe(3);
});

test("Design scans only while open and checks unchanged files without reading them", async ({
	page,
}) => {
	const folder = join(process.env.E2E_WORKSPACE!, "guide", "examples");
	await mkdir(folder, { recursive: true });
	const board = '<META NAME="Artboard"><h1>Example</h1>';
	await writeFile(join(folder, "article.HTM"), board);
	await writeFile(join(folder, "other.html"), "<h1>Other</h1>");
	await writeFile(join(folder, "article-2.html"), "Existing page");
	const reads: string[] = [];
	page.on("websocket", (socket) => {
		if (!/\/ahp\?/.test(socket.url())) return;
		socket.on("framesent", ({ payload }) => {
			const { method, params } = JSON.parse(payload.toString());
			if (
				["resourceRead", "resourceResolve"].includes(method) &&
				params.uri.includes("/guide/examples/")
			)
				reads.push(method + " " + params.uri.split("/").pop());
		});
	});
	let scans = 0,
		checks = 0,
		searches = 0;
	page.on("request", (request) => {
		const path = new URL(request.url()).pathname;
		if (path === "/api/workspace/artboards") scans++;
		if (path === "/api/workspace/design-files") checks++;
		if (path === "/api/workspace/search") searches++;
	});
	await page.clock.install();
	await composer(page);
	await openWorkspace(page);
	expect(scans).toBe(0);
	await openView(page, "Design");
	const examples = page.getByRole("button", { name: "examples guide" });
	await expect(examples).toBeVisible();
	await page.clock.fastForward(61_000);
	await page.getByRole("button", { name: "Hide workspace" }).click();
	await openWorkspace(page);
	await expect(examples).toBeVisible();
	await examples.click();
	await expect(
		page.locator("[data-artboard] iframe").contentFrame().getByRole("heading"),
	).toHaveText("Example");
	await page.clock.fastForward(2_000);
	await expect.poll(() => checks).toBeGreaterThan(1);
	expect(reads).toEqual([
		"resourceResolve article.HTM",
		"resourceRead article.HTM",
	]);
	await page.getByRole("button", { name: "Hide workspace" }).click();
	const hidden = checks;
	await writeFile(join(folder, "other.html"), board);
	await page.clock.fastForward(61_000);
	expect(checks).toBe(hidden);
	await openWorkspace(page);
	await expect(page.locator("[data-artboard]")).toHaveCount(2);
	await page.getByRole("button", { name: "article actions" }).click();
	await page.getByRole("menuitem", { name: "Duplicate" }).click();
	await expect(page.locator('[data-artboard="article-3"]')).toBeVisible();
	expect(await readFile(join(folder, "article-2.html"), "utf8")).toBe(
		"Existing page",
	);
	expect(scans).toBe(1);
	expect(searches).toBe(0);
});

test("design slides copy project tokens and present in file order", async ({
	page,
}) => {
	const workspace = process.env.E2E_WORKSPACE!;
	const system = join(workspace, "designs/design-system");
	const slides = join(workspace, "designs/slides");
	const tokens = ":root { --text: #305070; }";
	await mkdir(system, { recursive: true });
	await writeFile(join(system, "tokens.css"), tokens);
	await writeFile(join(system, "overview.html"), "<h1>Project styles</h1>");
	await writeFile(join(workspace, "DESIGN.md"), "Use the project colors.");
	await composer(page);
	await openView(page, "Design");
	await expect(
		page.getByRole("button", { name: "Refresh designs" }),
	).toBeEnabled();
	await expect(
		page.getByRole("button", { name: /design[- ]system/i }),
	).toHaveCount(0);
	await page.getByRole("button", { name: "Slides", exact: true }).click();
	await page.getByRole("button", { name: "Widescreen" }).click();
	const first = page.locator('[data-artboard="01-slide"] iframe').last();
	await expect(first.contentFrame().getByRole("heading")).toHaveCSS(
		"color",
		"rgb(48, 80, 112)",
	);
	expect(await readFile(join(slides, "tokens.css"), "utf8")).toBe(tokens);
	await page.getByRole("button", { name: "Add artboard" }).click();
	await page.getByRole("menuitem", { name: /Classic/ }).click();
	await expect(page.locator('[data-artboard="02-slide"]')).toBeVisible();
	await page.getByRole("button", { name: "Present Widescreen" }).click();
	await expect(page.getByText("1 / 2", { exact: true })).toBeVisible();
	await page.keyboard.press("ArrowRight");
	await expect(page.locator('iframe[title="Classic"]')).toBeVisible();
	await expect(page.getByText("2 / 2", { exact: true })).toBeVisible();
	await page.keyboard.press("Escape");
	await expect(page.locator("[data-artboard]")).toHaveCount(2);
	await page.getByRole("button", { name: "Controls and properties" }).click();
	await expect(page.getByRole("button", { name: "DESIGN.md" })).toBeVisible();
});
