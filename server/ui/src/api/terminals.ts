import { queryOptions } from "@tanstack/react-query";
import type {
	TerminalState,
	TerminalClaim,
	TerminalInfo,
} from "@microsoft/agent-host-protocol";
import { RpcError } from "@microsoft/agent-host-protocol/client";
import type { TerminalEntry } from "../types/protocol";
import { queryKeys } from "./query.ts";
import { APIError, fetchJSON } from "./http.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { ActionType } from "../state/ahpValues.ts";

// Other clients name their terminals with their own schemes, such as VS Code's agenthost-terminal.
export const terminalURI = (id: string) =>
	/^[a-z][a-z0-9+.-]*:\//i.test(id)
		? id
		: `ahp-terminal:/${workspaceClient().scope.namespace}/${id}`;
export function terminalEntry(
	uri: string,
	state: TerminalInfo | TerminalState,
): TerminalEntry {
	return {
		id: uri,
		title: state.title,
		shell: "",
		cols: "cols" in state ? (state.cols ?? 80) : 80,
		rows: "rows" in state ? (state.rows ?? 24) : 24,
		busy: false,
	};
}
// The host holds terminals it created and those whose owner disconnected.
export const hostTerminalClientId = "wingman-host";

export function ownTerminalClaim(): TerminalClaim {
	return {
		kind: "client",
		clientId: workspaceClient().ahp.clientId,
	} as TerminalClaim;
}
export const terminalQueries = {
	list: () =>
		queryOptions({
			queryKey: queryKeys.terminals.list,
			queryFn: async ({ signal }) => {
				const ahp = workspaceClient().ahp;
				await ahp.ready();
				// The root lists the terminals of every project the host runs.
				const own = new Set(
					await fetchJSON<string[]>("/api/workspace/terminals", { signal }),
				);
				return (ahp.root.terminals ?? [])
					.filter((item) => own.has(item.resource))
					.map((item) => terminalEntry(item.resource, item));
			},
		}),
};

/** The tab needs an ID before the pane can measure the shell's initial size.
 * Closing the tab and connecting the pane both wait for the same request. */
export class TerminalLaunch {
	readonly uri = `ahp-terminal:/${crypto.randomUUID()}`;
	request?: Promise<unknown>;

	start(size: { cols: number; rows: number }) {
		const ahp = workspaceClient().ahp;
		return (this.request ??= ahp.request("createTerminal", {
			channel: this.uri,
			claim: ownTerminalClaim(),
			...size,
			...(ahp.directory ? { cwd: ahp.directory } : {}),
		}));
	}
}

export async function getTerminal(id: string): Promise<TerminalEntry | null> {
	const uri = terminalURI(id);
	try {
		const [state, status] = await Promise.all([
			workspaceClient().ahp.read<TerminalState>(uri),
			fetchJSON<{ busy: boolean }>(
				`/api/workspace/terminals/${encodeURIComponent(uri)}/status`,
			),
		]);
		return { ...terminalEntry(uri, state), busy: status.busy };
	} catch (error) {
		if (error instanceof RpcError && error.code === -32008) return null;
		if (error instanceof APIError && error.status === 404) return null;
		throw error;
	}
}
export async function deleteTerminal(id: string): Promise<void> {
	const ahp = workspaceClient().ahp,
		uri = terminalURI(id);
	try {
		const state = await ahp.read<TerminalState>(uri);
		if (state.claim.kind !== "client" || state.claim.clientId !== ahp.clientId)
			try {
				await ahp.dispatch(uri, {
					type: ActionType.TerminalClaimed,
					claim: ownTerminalClaim(),
				});
			} catch {
				return; // another open window owns it; only this tab closes
			}
		await ahp.request("disposeTerminal", { channel: uri });
	} catch (error) {
		if (!(error instanceof RpcError && error.code === -32008)) throw error;
	}
}
