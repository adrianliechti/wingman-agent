export const IS_MAC =
	window.shell?.platform === "macos" ||
	(!window.shell && /Mac|iPhone|iPad/.test(navigator.platform));
