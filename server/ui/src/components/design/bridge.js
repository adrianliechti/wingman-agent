// Runs in the head of an artboard and answers the canvas around it.
{
	const { origin } = document.currentScript.dataset;
	const post = (message) => parent.postMessage(message, origin);
	const find = (id) => document.querySelector(`[data-w="${Number(id)}"]`);
	const inline =
		"a, abbr, b, br, cite, code, em, i, mark, q, s, small, span, strong, sub, sup, u, wbr";
	const markup = (element) => {
		const copy = element.cloneNode(true);
		for (const child of copy.querySelectorAll("[data-w]"))
			child.removeAttribute("data-w");
		return copy.innerHTML;
	};
	const describe = (element) => {
		if (!element) return null;
		const box = element.getBoundingClientRect();
		const style = getComputedStyle(element);
		const px = (...names) =>
			names.reduce((sum, name) => sum + (parseFloat(style[name]) || 0), 0);
		const content = style.boxSizing === "content-box";
		const text =
			!!element.textContent.trim() && !element.querySelector(`:not(${inline})`);
		return {
			id: Number(element.dataset.w),
			tag: element.localName,
			text: text ? markup(element) : "",
			x: box.x + scrollX,
			y: box.y + scrollY,
			width: box.width,
			height: box.height,
			insetX: content
				? px(
						"paddingLeft",
						"paddingRight",
						"borderLeftWidth",
						"borderRightWidth",
					)
				: 0,
			insetY: content
				? px(
						"paddingTop",
						"paddingBottom",
						"borderTopWidth",
						"borderBottomWidth",
					)
				: 0,
			style: Object.fromEntries(
				[
					"position",
					"display",
					"left",
					"top",
					"translate",
					"color",
					"background-color",
					"font-size",
					"font-weight",
					"font-style",
					"text-decoration-line",
					"text-align",
					"line-height",
					"letter-spacing",
					"padding",
					"gap",
					"border-radius",
					"opacity",
				].map((name) => [name, style.getPropertyValue(name)]),
			),
		};
	};
	const at = (x, y) =>
		document
			.elementFromPoint(x - scrollX, y - scrollY)
			?.closest("[data-w]:not(body)");
	const edit = (element) => {
		const original = element.innerHTML;
		const before = markup(element);
		let cancelled = false;
		element.contentEditable = "plaintext-only";
		element.focus();
		getSelection().selectAllChildren(element);
		const key = (event) => {
			event.stopPropagation();
			if (event.isComposing) return;
			if (event.key === "Escape") cancelled = true;
			if (event.key !== "Escape" && event.key !== "Enter") return;
			event.preventDefault();
			if (event.shiftKey) document.execCommand("insertLineBreak");
			else element.blur();
		};
		element.addEventListener("keydown", key);
		element.addEventListener(
			"blur",
			() => {
				element.removeEventListener("keydown", key);
				element.removeAttribute("contenteditable");
				if (cancelled) element.innerHTML = original;
				const text = markup(element);
				post({
					type: "text",
					id: Number(element.dataset.w),
					text,
					changed: text !== before,
				});
				report();
			},
			{ once: true },
		);
	};

	const errors = new Set();
	let loaded = false;
	let reported = "";
	const report = () => {
		if (!loaded) return;
		const page = document.documentElement;
		const extra = page.scrollWidth - innerWidth;
		const cut = [page, document.body].some((element) =>
			/hidden|clip/.test(getComputedStyle(element).overflowX),
		);
		const problems = [...errors];
		if (extra > 1 && !cut)
			problems.push(`The content is ${extra}px wider than the artboard.`);
		const layout = { type: "layout", height: page.scrollHeight, problems };
		if (JSON.stringify(layout) === reported) return;
		reported = JSON.stringify(layout);
		post(layout);
	};
	const fail = (problem) => {
		// Browsers report this harmless notice as an error.
		if (/^ResizeObserver loop/.test(problem) || errors.size >= 5) return;
		errors.add(String(problem).slice(0, 200));
		report();
	};
	addEventListener(
		"error",
		({ target, message }) =>
			fail(
				target === window
					? message
					: `${target.getAttribute("src") ?? target.getAttribute("href")} could not be loaded.`,
			),
		true,
	);
	addEventListener("unhandledrejection", ({ reason }) =>
		fail(reason?.message ?? reason),
	);
	addEventListener("load", () => {
		loaded = true;
		report();
		// Pages often draw their data after they have loaded.
		let timer;
		const later = () => {
			clearTimeout(timer);
			timer = setTimeout(report, 50);
		};
		new MutationObserver(later).observe(document.documentElement, {
			childList: true,
			characterData: true,
			subtree: true,
		});
		addEventListener("load", later, true);
	});

	addEventListener("message", ({ source, origin: from, data }) => {
		if (source !== parent || from !== origin || !data) return;
		const element =
			data.type === "at" ? at(data.x, data.y) : data.id && find(data.id);
		if (data.type === "style" && element)
			for (const [name, value] of Object.entries(data.style))
				if (value === null) element.style.removeProperty(name);
				else element.style.setProperty(name, value);
		if (data.type === "variable")
			document.documentElement.style.setProperty(data.name, data.value);
		if (data.type === "edit" && element) edit(element);
		if (data.request)
			post({
				type: "element",
				request: data.request,
				element: describe(element),
			});
		if (data.type === "style" || data.type === "variable") report();
	});
}
