import { fetchJSON, fetchOK } from "./http.ts";

export type MCPScope = "global" | "project";
export type MCPTransport = "http" | "sse" | "stdio";

export interface MCPServer {
	name: string;
	transport?: MCPTransport;
	target?: string;
	scope?: MCPScope | "plugin";
	state:
		| "pending"
		| "connecting"
		| "connected"
		| "failed"
		| "unapproved"
		| "login_required"
		| "disconnected"
		| "disabled"
		| "stopped";
	error?: string;
	tools: { name: string; description?: string }[];
	config?: {
		url?: string;
		command?: string;
		args?: string[];
		env?: string[];
		headers?: string[];
	};
}

export interface MCPServerInput {
	name: string;
	scope: MCPScope;
	create: boolean;
	transport: MCPTransport;
	url?: string;
	command?: string;
	args?: string[];
	/** null keeps the stored value. */
	env?: Record<string, string | null>;
	headers?: Record<string, string | null>;
}

const path = "/api/workspace/mcp";

function post(action: string, body: object, signal?: AbortSignal) {
	return fetchOK(`${path}/${action}`, {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(body),
		signal,
	});
}

export const listMCPServers = (signal?: AbortSignal) =>
	fetchJSON<MCPServer[]>(path, { signal });
export const saveMCPServer = (server: MCPServerInput) => post("save", server);
export const removeMCPServer = (name: string, scope: MCPScope) =>
	post("remove", { name, scope });
export const enableMCPServer = (name: string, enabled: boolean) =>
	post("enable", { name, enabled });
export const reloadMCPServers = () => post("reload", {});
export const loginMCPServer = (name: string, signal: AbortSignal) =>
	post("login", { name }, signal);
