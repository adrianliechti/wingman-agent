import { Connection } from "./connection.js";
import { element } from "./dom.js";
import { Log } from "./log.js";
import { askForm, askPermission } from "./requests.js";

const WORKSPACE = "/workspace";

const find = (id) => document.getElementById(id);
const [options, newChat, requests, composer, prompt, send, upload, fileList, viewer] = ["options", "new-chat", "requests", "composer", "prompt", "send", "upload", "files", "viewer"].map(find);
const log = new Log(find("log"));
const add = find("add");

let session;
let running = false;
let stopped = false;
let stateVersion = 0;

function report(error) {
	if (!stopped) {
		log.notice(error.message, "error");
	}
}

const agent = new Connection({
	"session/update"({ sessionId, update }) {
		if (sessionId !== session) {
			return;
		}
		if (update.sessionUpdate === "state_update") {
			setRunning(update.state !== "idle");
		} else if (update.sessionUpdate === "config_option_update") {
			showOptions(update.configOptions);
		} else if (update.sessionUpdate === "session_info_update" && update.title) {
			document.title = `${update.title} – Wingman`;
		}
		log.update(update);
	},
	"session/request_permission": (request, signal) => askPermission(requests, request, signal),
	"elicitation/create": (request, signal) => askForm(requests, request, signal),
	files: () => showFiles().catch(report),
	notice: ({ message }) => log.notice(message, "warning"),
	failed({ message }) {
		stopped = true;
		log.notice(`The agent stopped: ${message}`, "error");
		prompt.disabled = send.disabled = newChat.disabled = add.disabled = true;
		options.replaceChildren();
		prompt.placeholder = "Reload the page to start again";
	},
});

async function setRunning(value) {
	const version = ++stateVersion;
	if (running && !value) {
		// Once the page shows the turn is complete, reloading should replay it.
		await agent.files("flush").catch(report);
		if (version !== stateVersion || stopped) {
			return;
		}
	}
	running = value;
	send.textContent = running ? "Stop" : "Send";
	send.classList.toggle("stop", running);
	newChat.disabled = stopped || running || prompt.disabled;
}

function showOptions(list) {
	options.replaceChildren(
		...(list ?? [])
			.filter(({ type }) => type === "select")
			.map(({ configId, name, currentValue, options }) => {
				const choices = options.flatMap((option) => option.options ?? option);
				const change = async ({ target }) => {
					const sessionId = session;
					target.disabled = true;
					try {
						const { configOptions } = await agent.call("session/set_config_option", { sessionId, type: "id", configId, value: target.value });
						if (session === sessionId) {
							showOptions(configOptions);
						}
					} catch (error) {
						target.value = currentValue;
						target.disabled = false;
						report(error);
					}
				};
				const select = element("select", { onchange: change }, choices.map(({ value, name, description }) => element("option", { value, title: description, selected: value === currentValue }, name)));
				return element("label", {}, element("span", {}, name), select);
			}),
	);
}

async function startChat() {
	if (session) {
		// Closing the last session releases the worker's workspace and its
		// background tasks before the next chat opens a fresh one.
		await agent.call("session/close", { sessionId: session });
		session = undefined;
		options.replaceChildren();
	}
	const { sessionId, configOptions } = await agent.call("session/new", { cwd: WORKSPACE });
	session = sessionId;
	setRunning(false);
	showOptions(configOptions);
	document.title = "Wingman";
}

// Continues the latest chat, whose messages the agent then sends again.
async function resumeChat() {
	const { sessions } = await agent.call("session/list", { cwd: WORKSPACE });
	const [latest] = sessions.toSorted((a, b) => (b.updatedAt ?? "").localeCompare(a.updatedAt ?? ""));
	if (!latest) {
		return false;
	}
	session = latest.sessionId;
	const { configOptions } = await agent.call("session/resume", { sessionId: session, cwd: WORKSPACE, replayFrom: { type: "start" } });
	showOptions(configOptions);
	return true;
}

async function start() {
	await agent.call("initialize", { protocolVersion: 2, info: { name: "wingman-web", version: "0.0.0" }, capabilities: { elicitation: { form: {} } } });
	if (!(await resumeChat().catch((error) => {
		session = undefined;
		report(new Error(`The last chat could not be opened: ${error.message}`));
	}))) {
		await startChat();
	}
	add.disabled = prompt.disabled = send.disabled = false;
	newChat.disabled = running;
	prompt.placeholder = "Ask the agent to build, change or explain something";
	prompt.focus();
}

async function submit() {
	if (send.disabled) {
		return;
	}
	if (running) {
		agent.notify("session/cancel", { sessionId: session });
		return;
	}
	const text = prompt.value.trim();
	if (!text) {
		return;
	}
	prompt.value = "";
	setRunning(true);
	try {
		await agent.call("session/prompt", { sessionId: session, prompt: [{ type: "text", text }] });
	} catch (error) {
		setRunning(false);
		report(error);
		prompt.value ||= text;
	}
}

composer.addEventListener("submit", (event) => {
	event.preventDefault();
	submit();
});
prompt.addEventListener("keydown", (event) => {
	if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
		event.preventDefault();
		if (!running) {
			submit();
		}
	}
});
newChat.addEventListener("click", async () => {
	prompt.disabled = send.disabled = newChat.disabled = true;
	try {
		await startChat();
		log.clear();
	} catch (error) {
		report(error);
	} finally {
		prompt.disabled = send.disabled = stopped || !session;
		newChat.disabled = stopped || running;
		prompt.focus();
	}
});
document.addEventListener("visibilitychange", () => {
	if (document.hidden) {
		agent.files("flush").catch(report);
	}
});

const closed = new Set([".git", "node_modules"]);

async function showFiles() {
	const view = (entries) =>
		element(
			"ul",
			{},
			entries
				.toSorted((a, b) => (b.type === "directory") - (a.type === "directory"))
				.map(({ name, path, type, size, entries }) => {
					if (type !== "directory") {
						return element("li", {}, element("button", { type: "button", title: `${size} bytes`, onclick: () => openFile(name, path).catch(report) }, name));
					}
					const toggle = ({ target }) => (target.open ? closed.delete(path) : closed.add(path));
					return element("li", {}, element("details", { open: !closed.has(path) && !closed.has(name), ontoggle: toggle }, element("summary", {}, name), view(entries)));
				}),
		);
	const entries = await agent.files("tree");
	fileList.replaceChildren(entries.length > 0 ? view(entries) : element("p", { class: "hint" }, "Files that the agent writes appear here, and stay in this browser."));
}

let opened;

async function openFile(name, path) {
	const content = await agent.files("read", { path });
	opened = { name, content };
	viewer.querySelector("h2").textContent = path.slice(WORKSPACE.length + 1);
	viewer.querySelector("pre").textContent = content.includes(0) ? `${content.length} bytes that are not text` : new TextDecoder().decode(content);
	viewer.showModal();
}

viewer.addEventListener("click", ({ target }) => {
	if (target.value === "download") {
		const url = URL.createObjectURL(new Blob([opened.content]));
		element("a", { href: url, download: opened.name }).click();
		setTimeout(() => URL.revokeObjectURL(url));
	} else if (target.value === "close" || target === viewer) {
		viewer.close();
	}
});
add.addEventListener("click", () => upload.click());
upload.addEventListener("change", async () => {
	try {
		for (const file of upload.files) {
			await agent.files("write", { path: file.name, content: await file.bytes() });
		}
	} catch (error) {
		report(error);
	} finally {
		upload.value = "";
	}
});

start().catch(report);
