/** Native surfaces of the desktop app sit above the web view. While one of
 * these shows, a tab with a surface must draw into the page instead. */
export const overlaysOpen = () =>
	!!document.querySelector(
		'body > [aria-live="polite"] > *, [role="dialog"], [role="menu"], [role="listbox"], [data-workspace-stack]',
	);

/** Calls fn whenever an overlay may have come or gone. */
export function watchOverlays(fn: () => void): () => void {
	const observer = new MutationObserver(fn);
	observer.observe(document.body, {
		childList: true,
		subtree: true,
		attributeFilter: ["role", "data-workspace-stack"],
	});
	return () => observer.disconnect();
}
