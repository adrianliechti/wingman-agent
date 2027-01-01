import { createStoredSettings, savedFields } from "../utils/storedSettings";
import type { ColorScheme } from "./useColorScheme";

const settings = createStoredSettings("wingman.terminal", (saved) => {
	const fields = savedFields(saved);
	return {
		blink: fields.blink !== false,
		copy: fields.copy === true,
	};
});

export const useTerminalSettings = settings.use;

export function toggleTerminalSetting(
	key: keyof ReturnType<typeof useTerminalSettings>,
) {
	const current = settings.get();
	settings.set({ ...current, [key]: !current[key] });
}

export function useTerminalConfig(scheme: ColorScheme) {
	const { blink, copy } = useTerminalSettings();
	if (!window.shell) return scheme;
	return (
		scheme +
		"?" +
		new URLSearchParams({
			blink: blink ? "1" : "0",
			copy: copy ? "1" : "0",
		})
	);
}
