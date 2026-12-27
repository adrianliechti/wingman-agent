import { queryOptions, useQuery } from "@tanstack/react-query";
import { createWorkspaceHTTP } from "./http.ts";

export type Device = {
	id: string;
	name: string;
	kind: "computer" | "client" | "worker" | "key";
	this?: boolean;
	online?: boolean;
	platform?: string;
	agents: { id: string; name: string }[];
	error?: string;
};
export type Devices = {
	joined: boolean;
	relay?: string;
	name: string;
	/** The others cannot use this computer. */
	client?: boolean;
	error?: string;
	devices: Device[];
};
export type Folders = {
	path: string;
	parent?: string;
	folders: { name: string; path: string }[];
	recent: string[];
};

// This computer keeps the list, also for a window that shows another one.
const http = createWorkspaceHTTP();
const post = <T>(path: string, body: object = {}, signal?: AbortSignal) =>
	http.fetchJSON<T>(path, {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(body),
		signal,
	});

// Each project has a query client of its own; the list outlives them.
let latest: Devices | undefined;
export const devicesQuery = queryOptions({
	queryKey: ["devices"],
	queryFn: async ({ signal }) =>
		(latest = await http.fetchJSON<Devices>("/api/devices", { signal })),
	placeholderData: () => latest,
	staleTime: 0,
	retry: false,
});

/** The user's computers. Only the desktop app connects to them. */
export function useDevices(enabled = true, refetchInterval?: number) {
	return useQuery({
		...devicesQuery,
		enabled: enabled && !!window.shell,
		refetchInterval,
	});
}

export const newDevicePassword = () =>
	post<{ password: string }>("/api/devices/password");
export const joinDevices = (request: {
	relay: string;
	password: string;
	name: string;
	client: boolean;
}) => post<Devices>("/api/devices/join", request);
export const removeDevice = (id: string, password: string) =>
	post<Devices>(`/api/devices/${encodeURIComponent(id)}/remove`, { password });

const folders = (device: string) =>
	`/api/devices/${encodeURIComponent(device)}/folders`;
export const deviceFoldersQuery = (device: string, path = "") =>
	queryOptions({
		queryKey: ["devices", device, "folders", path],
		queryFn: ({ signal }) =>
			http.fetchJSON<Folders>(
				`${folders(device)}?path=${encodeURIComponent(path)}`,
				{ signal },
			),
		staleTime: 0,
		retry: false,
	});
/** The project of a folder on another computer: a new one for a session without a path. */
export async function openDeviceFolder(
	device: string,
	path = "",
	signal?: AbortSignal,
): Promise<string> {
	return (await post<{ project: string }>(folders(device), { path }, signal))
		.project;
}
