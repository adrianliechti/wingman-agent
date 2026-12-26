import { useEffect, useRef, useState, type PointerEvent } from "react";

// Hover is transient. Only the panel's explicit toggle/resize saves a layout.
export function useSessionsPreview(enabled: boolean) {
	const [visible, setVisible] = useState(false);
	const timer = useRef<number>(undefined);
	const cancel = () => window.clearTimeout(timer.current);
	function close() {
		cancel();
		setVisible(false);
	}
	function enter(event: PointerEvent) {
		if (!enabled || event.pointerType !== "mouse" || event.buttons !== 0)
			return;
		cancel();
		setVisible(true);
	}
	function leave() {
		if (!visible || !enabled) return;
		cancel();
		// Leave time to cross the small gap between title bar and list.
		timer.current = window.setTimeout(close, 180);
	}
	if (!enabled && visible) setVisible(false);
	useEffect(() => {
		if (!visible || !enabled) return;
		function onKey(event: KeyboardEvent) {
			if (event.key === "Escape" && !event.defaultPrevented) close();
		}
		window.addEventListener("blur", close);
		window.addEventListener("keydown", onKey);
		return () => {
			cancel();
			window.removeEventListener("blur", close);
			window.removeEventListener("keydown", onKey);
		};
	}, [visible, enabled]);
	return { visible: visible && enabled, enter, leave, cancel, close };
}
