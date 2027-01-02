// Runs the agent and its shell next to the page, so neither stops it from
// responding. Strings that go between the two are ACP messages; objects are
// the few requests about files that the page has.

import { startAgent } from "./agent.js";
import { Files } from "./files.js";
import { createShell } from "./shell.js";
import { openStore } from "./store.js";

const HOME = "/home/user";
const WORKSPACE = "/workspace";

const files = new Files();
const waiting = [];
let receive = (message) => waiting.push(message);
let store;

function tree(path) {
	const shown = files.list(path).filter(({ name }) => name !== ".git");
	return shown.map(({ name, type, size }) => {
		const at = `${path}/${name}`;
		return { name, path: at, type, size, entries: type === "directory" ? tree(at) : undefined };
	});
}

const requests = {
	tree: () => tree(WORKSPACE),
	read: ({ path }) => files.readFile(path),
	write({ path, content }) {
		const target = `${WORKSPACE}/${path}`;
		files.mkdirAll(target.slice(0, target.lastIndexOf("/")));
		files.writeFile(target, content);
	},
	flush: () => store?.flush(),
	async erase() {
		await (await navigator.storage.getDirectory()).removeEntry("wingman", { recursive: true });
	},
};

addEventListener("message", async ({ data }) => {
	if (typeof data === "string") {
		receive(data);
		return;
	}
	const { id, request, ...parameters } = data;
	try {
		postMessage({ id, result: await requests[request](parameters) });
	} catch (error) {
		postMessage({ id, error: error.message });
	}
});

// Only one page can keep the files, because each has its own copy of them.
async function claimStorage() {
	return new Promise((resolve) => {
		navigator.locks.request("wingman", { ifAvailable: true }, (lock) => {
			resolve(lock !== null);
			return lock && new Promise(() => {});
		});
	});
}

async function start() {
	const config = await (await fetch("config.json")).json();
	if (await claimStorage()) {
		store = await openStore(files, [HOME, WORKSPACE], {
			onError: (error) => postMessage({ event: "notice", message: `Files could not be saved: ${error.message}` }),
		});
	} else {
		postMessage({ event: "notice", message: "Wingman is open in another tab. This one starts empty and saves nothing." });
	}
	for (const path of [HOME, WORKSPACE, "/tmp"]) {
		files.mkdirAll(path);
	}

	let scheduled;
	files.onChange(() => {
		scheduled ??= setTimeout(() => {
			scheduled = undefined;
			postMessage({ event: "files" });
		}, 100);
	});
	postMessage({ event: "files" });

	await import(new URL("wasm_exec.js", location.href).href);
	const agent = await startAgent({
		files,
		shell: createShell(files, { home: HOME, cwd: WORKSPACE }),
		cwd: WORKSPACE,
		env: { HOME, WINGMAN_URL: location.origin, WINGMAN_TOKEN: "-", ...config.env },
		instantiate: async (imports) => (await WebAssembly.instantiateStreaming(fetch("agent.wasm"), imports)).instance,
		send: (message) => postMessage(message),
		log: (text) => console.log(text.trimEnd()),
	});
	receive = agent.receive;
	waiting.splice(0).forEach(receive);
	await agent.ended;
}

start().catch((error) => postMessage({ event: "failed", message: String(error.message ?? error) }));
