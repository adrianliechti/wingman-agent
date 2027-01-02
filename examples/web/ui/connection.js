// The page's end of the worker: an ACP client, and requests about files.

export class Connection {
	#worker = new Worker("worker.js", { type: "module" });
	#pending = new Map();
	#nextId = 1;
	#handlers;

	// Handlers are named after ACP methods, or events of the worker. Those for
	// requests return the response. A handler gets an AbortSignal, which fires
	// when the agent no longer wants an answer.
	constructor(handlers) {
		this.#handlers = handlers;
		this.#worker.addEventListener("message", ({ data }) => this.#receive(data));
		this.#worker.addEventListener("error", ({ message }) => handlers.failed({ message }));
	}

	// Sends an ACP request and returns its result.
	call(method, params) {
		return this.#send((id) => JSON.stringify({ jsonrpc: "2.0", id, method, params }));
	}

	notify(method, params) {
		this.#worker.postMessage(JSON.stringify({ jsonrpc: "2.0", method, params }));
	}

	// Asks the worker itself; see requests in worker.js.
	files(request, parameters) {
		return this.#send((id) => ({ id, request, ...parameters }));
	}

	#send(message) {
		const id = this.#nextId++;
		return new Promise((resolve, reject) => {
			this.#pending.set(id, { resolve, reject });
			this.#worker.postMessage(message(id));
		});
	}

	#receive(data) {
		const message = typeof data === "string" ? JSON.parse(data) : data;
		if (message.event) {
			this.#handlers[message.event]?.(message);
		} else if (message.method === "$/cancel_request") {
			this.#answering.get(message.params.requestId ?? message.params.id)?.abort();
		} else if (message.method && message.id !== undefined) {
			this.#answer(message);
		} else if (message.method) {
			this.#handlers[message.method]?.(message.params);
		} else {
			const { resolve, reject } = this.#pending.get(message.id) ?? {};
			this.#pending.delete(message.id);
			if (message.error) {
				reject?.(new Error(message.error.message ?? message.error));
			} else {
				resolve?.(message.result);
			}
		}
	}

	#answering = new Map();

	async #answer({ id, method, params }) {
		const reply = (body) => this.#worker.postMessage(JSON.stringify({ jsonrpc: "2.0", id, ...body }));
		const handler = this.#handlers[method];
		if (!handler) {
			reply({ error: { code: -32601, message: `unknown method ${method}` } });
			return;
		}
		const controller = new AbortController();
		this.#answering.set(id, controller);
		try {
			reply({ result: await handler(params, controller.signal) });
		} catch (error) {
			reply({ error: { code: -32603, message: error.message } });
		} finally {
			this.#answering.delete(id);
		}
	}
}
