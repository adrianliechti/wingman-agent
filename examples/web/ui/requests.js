// What the agent asks the user: permissions and forms. Each function shows a
// card in the container and returns the ACP response once it is answered.

import { element } from "./dom.js";

function ask(container, signal, abandoned, content) {
	return new Promise((resolve) => {
		const finish = (answer) => {
			card.remove();
			resolve(answer);
		};
		const card = content(finish);
		signal.addEventListener("abort", () => finish(abandoned));
		container.append(card);
		// Not a button, which a key meant for something else would press.
		(card.querySelector("input") ?? card).focus();
	});
}

export function askPermission(container, { title, description, options }, signal) {
	// The command or file, and then why it needs the user.
	const [subject, ...reasons] = [title, description].filter(Boolean).join("\n\n").split("\n\n");
	return ask(container, signal, { outcome: { outcome: "cancelled" } }, (finish) =>
		element(
			"section",
			{ class: "request", "aria-label": "Permission", tabindex: -1 },
			element("p", { class: "question" }, subject),
			reasons.map((reason) => element("p", { class: "hint" }, reason)),
			element(
				"div",
				{ class: "actions" },
				options.map(({ optionId, name, kind }) =>
					element("button", { type: "button", class: kind.startsWith("allow") ? "primary" : "", onclick: () => finish({ outcome: { outcome: "selected", optionId } }) }, name),
				),
			),
		),
	);
}

export function askForm(container, { mode, message, requestedSchema }, signal) {
	if (mode !== "form") {
		return { action: "cancel" };
	}
	const { properties = {}, required = [] } = requestedSchema;
	return ask(container, signal, { action: "cancel" }, (finish) => {
		const fields = Object.entries(properties).map(([name, schema]) => createField(name, schema, required.includes(name)));
		const submit = (event) => {
			event.preventDefault();
			const content = {};
			for (const { name, value } of fields) {
				const answer = value();
				if (answer !== undefined) {
					content[name] = answer;
				}
			}
			finish({ action: "accept", content });
		};
		return element(
			"form",
			{ class: "request", "aria-label": "Question", tabindex: -1, onsubmit: submit },
			!fields.some(({ title }) => title === message) && element("p", { class: "question" }, message),
			fields.map(({ view }) => view),
			element(
				"div",
				{ class: "actions" },
				element("button", { type: "submit", class: "primary" }, "Answer"),
				element("button", { type: "button", onclick: () => finish({ action: "decline" }) }, "Decline"),
			),
		);
	});
}

// Returns the view of a form field and a function that reads its answer, which
// is undefined if there is none.
function createField(name, schema, required) {
	const suggestions = Object.entries(schema._meta ?? {}).find(([key]) => key.endsWith("/suggestions"))?.[1];
	const choices = schema.oneOf ?? schema.items?.anyOf ?? (schema.enum ?? schema.items?.enum)?.map((value) => ({ const: value, title: value })) ?? suggestions?.options;
	let title = schema.title ?? name;
	let description = suggestions ? suggestions.description : schema.description;
	// A question may come twice: shortened as the title, and in full.
	if (description?.startsWith(title.replace(/…$/, ""))) {
		[title, description] = [description, undefined];
	}
	const initial = [schema.default ?? []].flat().map(String);
	const heading = [title, required && element("span", { class: "required", title: "required" }, " *")];
	const hint = description && element("span", { class: "hint" }, description);

	if (schema.type === "boolean") {
		const input = element("input", { type: "checkbox", checked: schema.default === true });
		return { name, title, value: () => input.checked, view: element("div", { class: "field" }, element("label", { class: "choice" }, input, element("span", {}, heading, hint))) };
	}
	if (!choices) {
		const numeric = schema.type === "number" || schema.type === "integer";
		const types = { email: "email", uri: "url", date: "date", "date-time": "datetime-local" };
		const input = element("input", {
			type: numeric ? "number" : (types[schema.format] ?? "text"),
			step: schema.type === "integer" ? 1 : numeric ? "any" : undefined,
			min: schema.minimum, max: schema.maximum, minlength: schema.minLength, maxlength: schema.maxLength,
			value: initial[0], required,
		});
		const value = () => {
			if (input.value === "") {
				return undefined;
			}
			if (schema.format === "date-time") {
				return new Date(input.value).toISOString();
			}
			return numeric ? input.valueAsNumber : input.value;
		};
		return { name, title, value, view: element("div", { class: "field" }, element("label", {}, element("span", { class: "title" }, heading), hint, input)) };
	}

	const multiple = schema.type === "array";
	const inputs = choices.map((choice) =>
		element("input", { type: multiple ? "checkbox" : "radio", name, value: choice.const, checked: initial.includes(choice.const), required: required && !multiple && !suggestions }),
	);
	const rows = choices.map((choice, i) =>
		element("label", { class: "choice" }, inputs[i], element("span", {}, choice.title, choice.description && element("span", { class: "hint" }, choice.description))),
	);
	let other;
	if (suggestions) {
		other = element("input", { type: "text", placeholder: "Something else", "aria-label": `Other answer for ${title}`, oninput: () => inputs.forEach((input) => (input.checked = false)) });
		inputs.forEach((input) => input.addEventListener("change", () => (other.value = "")));
		const check = () => other.setCustomValidity(required && !other.value && !inputs.some(({ checked }) => checked) ? "Choose an answer or write one." : "");
		[other, ...inputs].forEach((input) => input.addEventListener("input", check));
		check();
	}
	const value = () => {
		const chosen = inputs.filter(({ checked }) => checked).map((input) => input.value);
		if (multiple) {
			return chosen;
		}
		return other?.value || chosen[0];
	};
	return { name, title, value, view: element("fieldset", { class: "field" }, element("legend", { class: "title" }, heading), hint, rows, other) };
}
