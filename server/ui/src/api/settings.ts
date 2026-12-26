import { fetchOK } from "./http.ts";

export async function setWindowSidebarPosition(
	position: "left" | "right",
): Promise<void> {
	await fetchOK("/api/settings/window.sidebar.position", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ "window.sidebar.position": position }),
	});
}
