import { queryOptions } from "@tanstack/react-query";
import { fetchJSON } from "./http.ts";
import { queryKeys } from "./query.ts";

type Settings = Record<string, unknown>;

export const settingsQuery = queryOptions({
	queryKey: queryKeys.settings,
	queryFn: ({ signal }) => fetchJSON<Settings>("/api/settings", { signal }),
	// Windows showing another computer receive that computer's events.
	refetchOnWindowFocus: "always",
});

export function patchSettings(patch: Settings) {
	return fetchJSON<Settings>("/api/settings", {
		method: "PATCH",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(patch),
		keepalive: true,
	});
}
