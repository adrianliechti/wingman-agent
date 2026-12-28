import { createStoredSettings, savedFields } from "../utils/storedSettings.ts";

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

const store = createStoredSettings(key, (value): Settings => {
	const settings = { ...defaults };
	const saved = savedFields(value);
	for (const name of Object.keys(defaults) as (keyof Settings)[]) {
		const field = saved[name];
		if (name === "tabSize") {
			if (tabSizes.includes(field as number))
				settings.tabSize = field as number;
		} else if (typeof field === "boolean") settings[name] = field;
	}
	return settings;
});
export const useFileSettings = store.use;
export function changeFileSettings(patch: Partial<Settings>) {
	store.set({ ...store.get(), ...patch });
}
