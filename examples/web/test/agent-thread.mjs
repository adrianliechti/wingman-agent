// The worker of agent.test.mjs: the agent and its shell as in ui/worker.js, on
// files that are not stored. The agent takes over the globals of this thread.

import { readFileSync } from "node:fs";
import { parentPort, workerData } from "node:worker_threads";
import { startAgent } from "../ui/agent.js";
import { Files } from "../ui/files.js";
import { createShell } from "../ui/shell.js";

await import("../dist/wasm_exec.js");
const wasm = readFileSync(new URL("../dist/agent.wasm", import.meta.url));

const files = new Files();
for (const path of ["/home/user", "/workspace", "/tmp"]) {
	files.mkdirAll(path);
}
for (const [path, content] of Object.entries({ "/workspace/greeting.txt": "hello\nworld\n", ...workerData.files })) {
	files.mkdirAll(path.slice(0, path.lastIndexOf("/")));
	files.writeFile(path, new TextEncoder().encode(content));
}
const agent = await startAgent({
	files,
	shell: createShell(files, { home: "/home/user", cwd: "/workspace" }),
	cwd: "/workspace",
	env: { HOME: "/home/user", WINGMAN_TOKEN: "-", ...workerData.env },
	instantiate: async (imports) => (await WebAssembly.instantiate(wasm, imports)).instance,
	send: (message) => parentPort.postMessage(message),
	log: (text) => parentPort.postMessage({ log: text }),
});
parentPort.on("message", (message) => {
	if (typeof message === "string") {
		agent.receive(message);
	} else {
		parentPort.postMessage({ content: files.exists(message.read) ? new TextDecoder().decode(files.readFile(message.read)) : null });
	}
});
