import type { CSSProperties } from "react";
import { createStoredSettings, savedFields } from "../utils/storedSettings.ts";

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

const store = createStoredSettings(key, (value): ChatSettings => {
	const settings = { ...chatDefaults };
	const saved = savedFields(value);
	if (chatFontSizes.includes(saved.chatFontSize as number))
		settings.chatFontSize = saved.chatFontSize as number;
	if (codeFontSizes.includes(saved.codeFontSize as number))
		settings.codeFontSize = saved.codeFontSize as number;
	if (typeof saved.codeFont === "string") settings.codeFont = saved.codeFont;
	if (typeof saved.scrollOnSend === "boolean")
		settings.scrollOnSend = saved.scrollOnSend;
	if (typeof saved.virtualize === "boolean")
		settings.virtualize = saved.virtualize;
	return settings;
});
export const useChatSettings = store.use;
export function changeChatSettings(patch: Partial<ChatSettings>) {
	store.set({ ...store.get(), ...patch });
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
