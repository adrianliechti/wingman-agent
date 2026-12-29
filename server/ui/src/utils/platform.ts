export const IS_MAC =
	window.shell?.platform === "macos" ||
	(!window.shell && /Mac|iPhone|iPad/.test(navigator.platform));

export const IS_WINDOWS =
	window.shell?.platform === "windows" ||
	(!window.shell && /Win/.test(navigator.platform));
