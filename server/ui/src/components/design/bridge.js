// Runs inside an artboard. The canvas sends one request at a time per id.
{
	const { origin } = document.currentScript.dataset;
	const post = (message) => parent.postMessage(message, origin);
	const find = (id) => document.querySelector(`[data-w="${Number(id)}"]`);
	const describe = (element) => {
		if (!element) return null;
		const box = element.getBoundingClientRect();
		const style = getComputedStyle(element);
		const px = (...names) =>
			names.reduce((sum, name) => sum + (parseFloat(style[name]) || 0), 0);
		const content = style.boxSizing === "content-box";
		return {
			id: Number(element.dataset.w),
			tag: element.localName,
			text: !element.children.length && !!element.textContent.trim(),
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
		const before = element.textContent;
		let cancelled = false;
		element.contentEditable = "plaintext-only";
		element.focus();
		getSelection().selectAllChildren(element);
		const key = (event) => {
			event.stopPropagation();
			if (event.isComposing) return;
			if (event.key === "Escape") cancelled = true;
			if (event.key === "Escape" || event.key === "Enter") {
				event.preventDefault();
				element.blur();
			}
		};
		element.addEventListener("keydown", key);
		element.addEventListener(
			"blur",
			() => {
				element.removeEventListener("keydown", key);
				element.removeAttribute("contenteditable");
				if (cancelled) element.textContent = before;
				post({
					type: "text",
					id: Number(element.dataset.w),
					text: element.textContent,
					changed: element.textContent !== before,
				});
			},
			{ once: true },
		);
	};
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
	});
	const ready = () =>
		post({ type: "ready", height: document.documentElement.scrollHeight });
	if (document.readyState === "complete") ready();
	else addEventListener("load", ready, { once: true });
}
