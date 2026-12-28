import { useSyncExternalStore } from "react";
import { readStored, writeStored } from "../utils/storage";

export type ColorScheme = "dark" | "light";

type Theme = "system" | ColorScheme;
const key = "wingman.theme";
function readTheme(): Theme {
	const saved = readStored("local", key);
	return saved === "light" || saved === "dark" ? saved : "system";
}
let preference = readTheme();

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

// Another window changed the theme.
if (typeof window !== "undefined")
	window.addEventListener("storage", (event) => {
		if (event.key !== key && event.key !== null) return;
		preference = readTheme();
		notify();
	});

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
