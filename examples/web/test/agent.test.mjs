// Runs the built agent with a scripted model. Needs "npm run build".

import assert from "node:assert/strict";
import { createServer } from "node:http";
import { once } from "node:events";
import test from "node:test";
import { Worker } from "node:worker_threads";

// Answers each request of the conversation with the next output of the script,
// which can be a function of the request. Others, such as for a title, have no
// tools.
async function scriptedModel(t, script) {
	const requests = [];
	const server = createServer(async (request, response) => {
		if (request.url === "/v1/models") {
			response.setHeader("content-type", "application/json");
			response.end(JSON.stringify({ object: "list", data: [{ id: "scripted", object: "model" }] }));
			return;
		}
		const body = JSON.parse(Buffer.concat(await request.toArray()));
		let step = say("Title");
		if (body.tools?.length) {
			requests.push(body);
			step = script.shift() ?? say("nothing left to say");
		}
		const next = typeof step === "function" ? await step(body) : step;
		const output = [next].flat().map((item, i) => ({ id: `item_${requests.length}_${i}`, status: "completed", ...item }));
		response.setHeader("content-type", "text/event-stream");
		const event = (data) => response.write(`data: ${JSON.stringify(data)}\n\n`);
		output.forEach((item, output_index) => event({ type: "response.output_item.done", output_index, item }));
		event({ type: "response.completed", response: { output, usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } });
		response.end();
	});
	server.listen(0, "127.0.0.1");
	await once(server, "listening");
	t.after(() => server.close());
	return { requests, url: `http://127.0.0.1:${server.address().port}` };
}

let calls = 0;
const say = (text) => ({ type: "message", role: "assistant", phase: "final_answer", content: [{ type: "output_text", text, annotations: [] }] });
const use = (name, input) => ({ type: "function_call", call_id: `call_${++calls}`, name, arguments: JSON.stringify(input) });

// The output of the last tool call that a model request carries.
const lastOutput = ({ input }) => JSON.stringify(input.findLast(({ type }) => type === "function_call_output").output);

async function startAgent(t, script, handlers, files) {
	const model = await scriptedModel(t, script);
	const worker = new Worker(new URL("agent-thread.mjs", import.meta.url), { workerData: { files, env: { WINGMAN_URL: model.url, WINGMAN_MODEL: "scripted" } } });
	t.after(() => worker.terminate());
	const pending = new Map();
	const updates = [];
	let idle = () => {};
	let content;
	worker.on("error", (error) => pending.forEach(({ reject }) => reject(error)));
	worker.on("message", async (message) => {
		if (typeof message !== "string") {
			content?.(message.content);
			return;
		}
		const { id, method, params, result, error } = JSON.parse(message);
		if (method === "session/update") {
			updates.push(params.update);
			if (params.update.sessionUpdate === "state_update" && params.update.state === "idle") {
				idle();
			}
		} else if (method) {
			worker.postMessage(JSON.stringify({ jsonrpc: "2.0", id, result: await handlers[method](params) }));
		} else {
			const { resolve, reject } = pending.get(id);
			error ? reject(new Error(error.message)) : resolve(result);
		}
	});
	let nextId = 1;
	const call = (method, params) =>
		new Promise((resolve, reject) => {
			pending.set(nextId, { resolve, reject });
			worker.postMessage(JSON.stringify({ jsonrpc: "2.0", id: nextId++, method, params }));
		});
	await call("initialize", { protocolVersion: 2, info: { name: "test", version: "1" }, capabilities: { elicitation: { form: {} } } });
	const { sessionId } = await call("session/new", { cwd: "/workspace" });
	return {
		...model,
		updates,
		async prompt(text) {
			const done = new Promise((resolve) => (idle = resolve));
			await call("session/prompt", { sessionId, prompt: [{ type: "text", text }] });
			return done;
		},
		cancel: () => worker.postMessage(JSON.stringify({ jsonrpc: "2.0", method: "session/cancel", params: { sessionId } })),
		read(path) {
			const result = new Promise((resolve) => (content = resolve));
			worker.postMessage({ read: path });
			return result;
		},
	};
}

test("the agent asks, edits files, runs commands and respects a refusal", { timeout: 60_000 }, async (t) => {
	const asked = [];
	const agent = await startAgent(
		t,
		[
			use("elicit", { questions: [{ question: "Which colour?", options: [{ label: "Red", description: "Warm" }, { label: "Blue", description: "Cold" }] }] }),
			use("exec", { command: "sed -i s/world/blue/ greeting.txt && awk '{ print NR, $0 }' greeting.txt | tee numbered.txt; cat missing" }),
			use("read", { file_path: "numbered.txt" }),
			use("exec", { command: "rm -rf ." }),
			say("All done."),
		],
		{
			"elicitation/create": (request) => {
				asked.push(request);
				const [name] = Object.keys(request.requestedSchema.properties);
				return { action: "accept", content: { [name]: "Blue" } };
			},
			"session/request_permission": (request) => {
				asked.push(request);
				return { outcome: { outcome: "selected", optionId: request.options.find(({ kind }) => kind === "reject_once").optionId } };
			},
		},
	);
	await agent.prompt("Paint it.");

	const [form, permission] = asked;
	assert.equal(form.message, "Which colour?");
	const [field] = Object.values(form.requestedSchema.properties);
	assert.deepEqual(field._meta["wingman/suggestions"].options.map(({ title, description }) => [title, description]), [["Red", "Warm"], ["Blue", "Cold"]]);
	assert.match(permission.title, /rm -rf \./);

	const [first, answered, ran, read, refused] = agent.requests;
	t.diagnostic(`tools: ${first.tools.map(({ name }) => name).join(" ")}`);
	assert.match(JSON.stringify(first), /simulated in the browser/);
	assert.match(lastOutput(answered), /Blue/);
	assert.match(lastOutput(ran), /1 hello\\+n2 blue/);
	assert.match(lastOutput(ran), /missing: No such file/);
	assert.match(lastOutput(read), /2 blue/);
	assert.match(lastOutput(refused), /declined|denied|reject/i);
	assert.equal(await agent.read("/workspace/greeting.txt"), "hello\nblue\n");
	assert.match(JSON.stringify(agent.updates), /All done\./);
	assert.ok(agent.updates.some(({ _meta }) => _meta?.["wingman/hint"] === "rm -rf ."));
});

test("deleting a file prunes empty directories and keeps their siblings", { timeout: 60_000 }, async (t) => {
	const agent = await startAgent(
		t,
		[
			use("read", { file_path: "docs/old/note.txt" }),
			use("delete", { file_paths: ["docs/old/note.txt"] }),
			use("exec", { command: "test ! -d docs/old && cat docs/keep.txt" }),
			say("Done."),
		],
		{},
		{ "/workspace/docs/old/note.txt": "discard", "/workspace/docs/keep.txt": "still here" },
	);
	await agent.prompt("Delete the obsolete note.");
	assert.equal(await agent.read("/workspace/docs/old/note.txt"), null);
	assert.match(lastOutput(agent.requests.at(-1)), /still here/);
});

test("a command outlives a stopped turn until it is killed", { timeout: 60_000 }, async (t) => {
	const agent = await startAgent(
		t,
		[
			use("exec", { command: "sleep 3; touch late.txt" }),
			({ input }) => use("exec_session", { session_id: Number(/session_id (\d+)/.exec(JSON.stringify(input))[1]), kill: true }),
			say("Killed."),
		],
		{},
	);
	const waiting = agent.prompt("Wait.");
	while (!agent.updates.some(({ status }) => status === "in_progress")) {
		await new Promise((resolve) => setTimeout(resolve, 20));
	}
	const start = performance.now();
	agent.cancel();
	await waiting;
	await agent.prompt("Kill it.");
	assert.ok(performance.now() - start < 2000);
	assert.match(lastOutput(agent.requests.at(-1)), /killed/);
	await new Promise((resolve) => setTimeout(resolve, 3500));
	assert.equal(await agent.read("/workspace/late.txt"), null);
});

test("a helper agent works in a Git worktree of its own", { timeout: 60_000 }, async (t) => {
	let shared;
	const agent = await startAgent(
		t,
		[
			use("exec", { command: "mkdir notes; printf 'one\\ntwo\\n' > notes/plan.txt" }),
			use("agent", { agent_type: "general-purpose", description: "Change the plan", prompt: "Change two to 2.", isolation: "worktree" }),
			// The helper.
			use("exec", { command: "pwd; sed -i s/two/2/ notes/plan.txt; rm greeting.txt; echo new > notes/added.txt" }),
			async () => {
				shared = await agent.read("/workspace/notes/plan.txt");
				return say("Changed it.");
			},
			// The main agent again.
			({ input }) => use("agent_apply", { id: /using id ([\w-]+)/.exec(JSON.stringify(input))[1] }),
			say("Applied."),
		],
		{},
	);
	await agent.prompt("Let a helper do it.");

	const [, , helper, done, reported, applied] = agent.requests;
	assert.match(JSON.stringify(helper.input), /Change two to 2\./);
	assert.match(lastOutput(done), /worktrees?\//);
	assert.equal(shared, "one\ntwo\n");
	for (const change of [/M notes\/plan\.txt/, /D greeting\.txt/, /A notes\/added\.txt/]) {
		assert.match(lastOutput(reported), change);
	}
	assert.match(lastOutput(applied), /Applied the changes/);
	assert.equal(await agent.read("/workspace/notes/plan.txt"), "one\n2\n");
	assert.equal(await agent.read("/workspace/notes/added.txt"), "new\n");
	assert.equal(await agent.read("/workspace/greeting.txt"), null);
});

test("hooks run in the same shell", { timeout: 60_000 }, async (t) => {
	const agent = await startAgent(
		t,
		[use("exec", { command: "echo größe > secret.txt" }), use("exec", { command: "echo fine > public.txt" }), say("Done.")],
		{},
		{
			"/home/user/guard.sh": `#!/bin/bash
input=$(cat)
if jq -e '.tool_input.command | contains("größe > secret")' <<< "$input" > /dev/null; then
	echo "secret.txt is off limits" >&2
	exit 2
fi
jq -r '"\\(.hook_event_name) in \\(.cwd)"' <<< "$input" >> ~/seen.txt
`,
			"/home/user/.codex/hooks.json": JSON.stringify({
				hooks: {
					PreToolUse: [{ hooks: [{ type: "command", command: "bash ~/guard.sh" }] }],
					UserPromptSubmit: [{ hooks: [{ type: "command", command: "echo Speak like a pirate." }] }],
				},
			}),
		},
	);
	await agent.prompt("Write both.");

	const [first, blocked, allowed] = agent.requests;
	assert.match(JSON.stringify(first.input), /Speak like a pirate\./);
	assert.match(lastOutput(blocked), /secret\.txt is off limits/);
	assert.equal(await agent.read("/workspace/secret.txt"), null);
	assert.match(lastOutput(allowed), /completed/);
	assert.equal(await agent.read("/workspace/public.txt"), "fine\n");
	assert.equal(await agent.read("/home/user/seen.txt"), "PreToolUse in /workspace\n");
});
