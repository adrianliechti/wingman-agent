import { useSyncExternalStore } from "react";
import { readStored, writeStored } from "../utils/storage";

export type ColorScheme = "dark" | "light";

type Theme = "system" | ColorScheme;
const key = "wingman.theme";
const saved = readStored("local", key);
let preference: Theme =
	saved === "light" || saved === "dark" ? saved : "system";

export function useThemePreference() {
	return useSyncExternalStore(subscribe, () => preference);
}
export function setTheme(theme: Theme) {
	preference = theme;
	writeStored("local", key, theme === "system" ? null : theme);
	notify();
}

const QUERY = "(prefers-color-scheme: light)";
const listeners = new Set<() => void>();
let mediaQuery: MediaQueryList | undefined;

function query(): MediaQueryList {
	mediaQuery ??= window.matchMedia(QUERY);
	return mediaQuery;
}

function currentScheme(): ColorScheme {
	if (preference !== "system") return preference;
	if (typeof window === "undefined") return "dark";
	return query().matches ? "light" : "dark";
}

function applyScheme(scheme: ColorScheme) {
	const root = document.documentElement;
	root.dataset.theme = scheme;
	root.style.colorScheme = scheme;
	root.classList.toggle("dark", scheme === "dark");
}

function notify() {
	applyScheme(currentScheme());
	for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
	if (listeners.size === 0) {
		query().addEventListener("change", notify);
	}
	listeners.add(listener);
	return () => {
		listeners.delete(listener);
		if (listeners.size === 0) {
			query().removeEventListener("change", notify);
		}
	};
}

export function useColorScheme(): ColorScheme {
	return useSyncExternalStore(subscribe, currentScheme, () => "dark");
}
