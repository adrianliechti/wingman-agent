// Shows the updates of a session: messages, thoughts, tool calls and plans.

import DOMPurify from "dompurify";
import { marked } from "marked";
import { element } from "./dom.js";

DOMPurify.addHook("afterSanitizeAttributes", (node) => {
	if (node.tagName === "A") {
		node.setAttribute("target", "_blank");
		node.setAttribute("rel", "noreferrer");
	}
});

const markdown = (text) => DOMPurify.sanitize(marked.parse(text), { USE_PROFILES: { html: true }, FORBID_TAGS: ["style", "form", "input", "button"] });

const blockText = (block) => (block.type === "text" ? block.text : block.type === "resource_link" ? block.uri : `[${block.type}]`);

export class Log {
	#container;
	#items = new Map();

	constructor(container) {
		this.#container = container;
	}

	clear() {
		this.#items.clear();
		this.#container.replaceChildren();
	}

	// Adds an item, or returns the one that is there already.
	#item(key, create) {
		let item = this.#items.get(key);
		if (!item) {
			item = create();
			this.#items.set(key, item);
			this.#append(item.view);
		}
		return item;
	}

	#append(view) {
		this.#keepEnd(() => this.#container.append(view));
	}

	// Follows the end of the log unless the reader has scrolled away from it.
	#keepEnd(change) {
		const box = this.#container;
		const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
		change();
		if (atEnd) {
			box.scrollTop = box.scrollHeight;
		}
	}

	notice(text, severity = "info") {
		this.#append(element("p", { class: `notice ${severity}` }, text));
	}

	update(update) {
		const { sessionUpdate: kind } = update;
		const [, role, chunk] = /^(user_message|agent_message|agent_thought)(_chunk)?$/.exec(kind) ?? [];
		if (role) {
			this.#message(role, update, chunk !== undefined);
		} else if (kind === "tool_call_update") {
			this.#toolCall(update);
		} else if (kind === "plan_update") {
			this.#plan(update.plan);
		} else if (kind === "notice") {
			this.notice([update.title, update.description].filter(Boolean).join(": "), update.severity);
		} else if (kind === "state_update" && update.error) {
			this.notice(update.error.message, "error");
		}
	}

	#message(role, { messageId, content }, append) {
		if (content === undefined) {
			return;
		}
		const item = this.#item(`${role} ${messageId}`, () => {
			const body = element("div", { class: "body" });
			const view = role === "agent_thought" ? element("details", { class: role }, element("summary", {}, "Thinking"), body) : element("article", { class: role }, body);
			return { view, body, text: "" };
		});
		const text = [content ?? []].flat().map(blockText).join("");
		item.text = append ? item.text + text : text;
		item.view.hidden = item.text.trim() === "";
		// Text arrives in many small pieces; draw them together.
		item.drawing ??= requestAnimationFrame(() => {
			item.drawing = undefined;
			this.#keepEnd(() => {
				if (role === "user_message") {
					item.body.textContent = item.text;
				} else {
					item.body.innerHTML = markdown(item.text);
				}
			});
		});
	}

	#toolCall({ toolCallId, title, status, content, locations, _meta }) {
		const item = this.#item(`tool ${toolCallId}`, () => {
			const status = element("span", { class: "status" });
			const title = element("span", { class: "title" });
			const subject = element("code");
			const body = element("div", { class: "body" });
			return { view: element("details", { class: "tool" }, element("summary", {}, status, title, subject), body), status, title, subject, body, hint: "", locations: [], content: [] };
		});
		this.#keepEnd(() => {
			if (title) {
				item.title.textContent = title;
			}
			if (status) {
				item.view.dataset.status = status;
				item.status.title = status.replace("_", " ");
			}
			item.hint = _meta?.["wingman/hint"] ?? item.hint;
			item.locations = locations ?? item.locations;
			item.content = content ?? item.content;
			const files = item.locations.map(({ path }) => path.replace(/^\/workspace\//, ""));
			item.subject.textContent = files.join(" ") || item.hint.split("\n")[0];
			const parts = item.content.flatMap((part) => {
				if (part.type === "diff") {
					return part.patch?.text ? [diff(part.patch.text)] : [];
				}
				return part.type === "content" ? [element("pre", {}, blockText(part.content))] : [];
			});
			item.body.replaceChildren(...(item.hint && files.length === 0 ? [element("pre", { class: "command" }, item.hint)] : []), ...parts);
		});
	}

	#plan(plan) {
		if (plan.type !== "items") {
			return;
		}
		const { view } = this.#item(`plan ${plan.planId}`, () => ({ view: element("ul", { class: "plan" }) }));
		this.#keepEnd(() => view.replaceChildren(...plan.entries.map(({ content, status }) => element("li", { "data-status": status }, content))));
	}
}

function diff(patch) {
	const kinds = { "+": "added", "-": "removed", "@": "position" };
	return element("pre", { class: "diff" }, patch.split("\n").filter((line) => !/^(diff|index|---|\+\+\+) ?/.test(line)).map((line) => element("span", { class: kinds[line[0]] ?? "" }, line + "\n")));
}
