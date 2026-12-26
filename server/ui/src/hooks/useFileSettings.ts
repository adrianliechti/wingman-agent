import { useSyncExternalStore } from "react";
import { readStored, writeStored } from "../utils/storage";

const key = "wingman.fileView";
const defaults = {
	wordWrap: true,
	tabSize: 4,
	previewTabs: true,
	indentGuides: true,
	showWhitespace: false,
	scrollPastEnd: false,
};
type Settings = typeof defaults;
export const tabSizes = [2, 4, 8];

function readSettings(): Settings {
	const settings = { ...defaults };
	try {
		const saved = JSON.parse(readStored("local", key) ?? "{}");
		for (const name of Object.keys(defaults) as (keyof Settings)[]) {
			if (name === "tabSize") {
				if (tabSizes.includes(saved[name])) settings[name] = saved[name];
			} else if (typeof saved[name] === "boolean") settings[name] = saved[name];
		}
	} catch {
		return defaults;
	}
	return settings;
}

let settings = readSettings();
const listeners = new Set<() => void>();
function subscribe(listener: () => void) {
	listeners.add(listener);
	return () => {
		listeners.delete(listener);
	};
}
export function useFileSettings() {
	return useSyncExternalStore(subscribe, () => settings);
}
export function changeFileSettings(patch: Partial<Settings>) {
	settings = { ...settings, ...patch };
	writeStored("local", key, JSON.stringify(settings));
	for (const notify of listeners) notify();
}
