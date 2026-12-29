/** Opens the browser's print dialog, which can also save a PDF. */
export async function printPage(html: string) {
	const frame = document.createElement("iframe");
	frame.setAttribute("aria-hidden", "true");
	frame.style.cssText =
		"position: fixed; left: -100000px; width: 1px; height: 1px; border: 0";
	const loaded = new Promise((resolve) =>
		frame.addEventListener("load", resolve, { once: true }),
	);
	frame.srcdoc = html;
	document.body.append(frame);
	await loaded;
	// Charts are drawn shortly after their page has loaded.
	await new Promise((resolve) => window.setTimeout(resolve, 500));
	const page = frame.contentWindow!;
	page.addEventListener("afterprint", () => frame.remove(), { once: true });
	page.focus();
	page.print();
}
