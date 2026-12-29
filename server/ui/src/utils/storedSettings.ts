import { useSyncExternalStore } from "react";
import { readStored, writeStored } from "./storage.ts";

/**
 * Settings the browser keeps for every window of the site. A window follows
 * what another one saves, so it never writes back values it read earlier.
 * parse gets the saved value, or undefined where there is no usable one.
 */
export function createStoredSettings<T>(
	key: string,
	parse: (saved: unknown) => T,
) {
	const read = () => {
		const text = readStored("local", key);
		if (text === null) return parse(undefined);
		try {
			return parse(JSON.parse(text));
		} catch {
			return parse(undefined);
		}
	};
	let value = read();
	const listeners = new Set<() => void>();
	const update = (next: T) => {
		value = next;
		for (const notify of listeners) notify();
	};
	if (typeof window !== "undefined")
		window.addEventListener("storage", (event) => {
			// A null key means that everything was cleared.
			if (event.key === key || event.key === null) update(read());
		});
	const subscribe = (listener: () => void) => {
		listeners.add(listener);
		return () => {
			listeners.delete(listener);
		};
	};
	const get = () => value;
	return {
		get,
		set(next: T) {
			writeStored("local", key, JSON.stringify(next));
			update(next);
		},
		use: () => useSyncExternalStore(subscribe, get, get),
	};
}

/** The saved value as an object to read fields from. */
export function savedFields(saved: unknown): Record<string, unknown> {
	return typeof saved === "object" && saved !== null
		? (saved as Record<string, unknown>)
		: {};
}
