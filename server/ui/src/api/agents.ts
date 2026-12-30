import type { LoginMethod } from "../state/sessionStore.ts";
import { fetchJSON, fetchOK } from "./http.ts";

/** The sign-ins to offer, or none unless the agent says it is signed out. */
export const missingLogin = (agent: string, signal: AbortSignal) =>
	fetchJSON<LoginMethod[]>(
		`/api/workspace/agents/login?agent=${encodeURIComponent(agent)}`,
		{ signal },
	);

/** Resolves once the user has finished the agent's own sign-in. */
export const loginAgent = (
	agent: string,
	method: string,
	signal: AbortSignal,
) =>
	fetchOK("/api/workspace/agents/login", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ agent, method }),
		signal,
	});
