import { useSyncExternalStore, type CSSProperties } from "react";
import { readStored, writeStored } from "../utils/storage";

const key = "wingman.chat";
export const chatFontSizes = [13, 14, 15, 16, 17, 18, 20];
export const codeFontSizes = [11, 12, 13, 14, 15, 16, 17, 18];
export const chatDefaults = {
	chatFontSize: 15,
	codeFontSize: 13,
	codeFont: "",
	scrollOnSend: true,
	virtualize: true,
};
export type ChatSettings = typeof chatDefaults;

function readSettings(): ChatSettings {
	const settings = { ...chatDefaults };
	try {
		const saved = JSON.parse(readStored("local", key) ?? "{}");
		if (chatFontSizes.includes(saved.chatFontSize))
			settings.chatFontSize = saved.chatFontSize;
		if (codeFontSizes.includes(saved.codeFontSize))
			settings.codeFontSize = saved.codeFontSize;
		if (typeof saved.codeFont === "string") settings.codeFont = saved.codeFont;
		if (typeof saved.scrollOnSend === "boolean")
			settings.scrollOnSend = saved.scrollOnSend;
		if (typeof saved.virtualize === "boolean")
			settings.virtualize = saved.virtualize;
	} catch {
		return chatDefaults;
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
export function useChatSettings() {
	return useSyncExternalStore(subscribe, () => settings);
}
export function changeChatSettings(patch: Partial<ChatSettings>) {
	settings = { ...settings, ...patch };
	writeStored("local", key, JSON.stringify(settings));
	for (const notify of listeners) notify();
}

export function chatStyle({
	chatFontSize,
	codeFontSize,
	codeFont,
}: ChatSettings) {
	return {
		"--chat-size": `${chatFontSize}px`,
		"--chat-code-size": `${codeFontSize}px`,
		"--chat-code-font": codeFont.trim()
			? `${JSON.stringify(codeFont.trim())}, var(--font-mono)`
			: undefined,
	} as CSSProperties;
}
