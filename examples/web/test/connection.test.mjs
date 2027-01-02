import assert from "node:assert/strict";
import test from "node:test";
import { Connection } from "../ui/connection.js";

class WorkerStub extends EventTarget {
	sent = [];
	postMessage(message) {
		this.sent.push(message);
	}
	deliver(data) {
		this.dispatchEvent(new MessageEvent("message", { data }));
	}
	terminate() {
		this.stopped = true;
	}
}

test("worker failure settles every request and dismisses pending questions", async () => {
	const worker = new WorkerStub();
	let question;
	const failures = [];
	const client = new Connection({
		"session/request_permission"(_, signal) {
			question = signal;
			return new Promise((resolve) => signal.addEventListener("abort", resolve));
		},
		failed: ({ message }) => failures.push(message),
	}, worker);
	const initializing = client.call("initialize", {});
	const listing = client.files("tree");
	worker.deliver(JSON.stringify({ id: 1, method: "session/request_permission" }));
	assert.equal(question.aborted, false);
	worker.deliver({ event: "failed", message: "load failed" });
	worker.dispatchEvent(new Event("error"));
	await assert.rejects(initializing, /load failed/);
	await assert.rejects(listing, /load failed/);
	await assert.rejects(client.files("flush"), /load failed/);
	assert.equal(question.aborted, true);
	assert.deepEqual(failures, ["load failed"]);
	assert.equal(worker.stopped, true);
	assert.equal(worker.sent.length, 2);
});

test("file and ACP replies stay paired when delivered out of order", async () => {
	const worker = new WorkerStub();
	const client = new Connection({}, worker);
	const session = client.call("session/new", { cwd: "/workspace" });
	const read = client.files("read", { path: "/workspace/data" });
	const [request, file] = worker.sent;
	worker.deliver({ id: file.id, error: "missing file" });
	worker.deliver(JSON.stringify({ id: JSON.parse(request).id, result: { sessionId: "s" } }));
	await assert.rejects(read, /missing file/);
	assert.deepEqual(await session, { sessionId: "s" });
});
