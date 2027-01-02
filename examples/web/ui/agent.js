// Starts the WebAssembly agent on a filesystem and a shell in JavaScript.

import { createGoHost } from "./gofs.js";

// Runs the agent in this realm, which then belongs to it: package os uses the
// global fs, process and path. Needs the Go class of wasm_exec.js.
//
// instantiate gets the imports of the module and returns its instance. send
// receives ACP messages of the agent, and log what it prints. The result has
// receive, which takes ACP messages for it, and ended, which rejects when the
// agent stops.
export async function startAgent({ files, shell, cwd, env, instantiate, send, log }) {
	const settings = { USER: "user", HOME: "/home/user", LANG: "C.UTF-8", TMPDIR: "/tmp", ...env };
	for (const path of [settings.HOME, settings.TMPDIR, cwd]) {
		files.mkdirAll(path);
	}
	Object.assign(globalThis, createGoHost(files, { cwd, log }));
	const ready = new Promise((resolve) => {
		// Turn synchronous exceptions from a custom shell into rejected promises.
		const run = async (...args) => shell.run(...args);
		globalThis.wingman = { shell: { description: shell.description, run }, send, ready: resolve };
	});
	const go = new globalThis.Go();
	go.env = settings;
	const instance = await instantiate(go.importObject);
	const ended = go.run(instance).then(() => {
		throw new Error("the agent has ended");
	});
	return { receive: await Promise.race([ready, ended]), ended };
}
