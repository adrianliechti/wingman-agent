import { createStoredSettings, savedFields } from "../utils/storedSettings";
export const listPositions = ["Automatic", "Left", "Right"] as const;
const settings = createStoredSettings("wingman.changes", (saved) => {
	const fields = savedFields(saved);
	return {
		sideBySide: fields.sideBySide === true,
		hideWhitespace: fields.hideWhitespace === true,
		listPosition:
			listPositions.find((item) => item === fields.listPosition) ?? "Automatic",
	};
});
export const useReviewSettings = settings.use;
export function changeReviewSettings(
	patch: Partial<ReturnType<typeof useReviewSettings>>,
) {
	settings.set({ ...settings.get(), ...patch });
}
