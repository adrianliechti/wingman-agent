import { createStoredSettings, savedFields } from "../utils/storedSettings";
import type { ColorScheme } from "./useColorScheme";

export const cursorShapes = ["Block", "Bar", "Underline"] as const;
export const historySizes = [1000, 5000, 10000] as const;

export const terminalSettings = createStoredSettings(
	"wingman.terminal",
	(saved) => {
		const fields = savedFields(saved);
		return {
			cursor: cursorShapes.find((item) => item === fields.cursor) ?? "Block",
			blink: fields.blink !== false,
			copy: fields.copy === true,
			lines: historySizes.find((item) => item === fields.lines) ?? 10000,
		};
	},
);

export function useTerminalConfig(scheme: ColorScheme) {
	const { cursor, blink, copy, lines } = terminalSettings.use();
	if (!window.shell) return scheme;
	return (
		scheme +
		"?" +
		new URLSearchParams({
			cursor: cursor.toLowerCase(),
			blink: blink ? "1" : "0",
			copy: copy ? "1" : "0",
			lines: String(lines),
		})
	);
}
