import { useEffect, useRef, useState, type PointerEvent } from "react";

// Hover is transient. Only the panel's explicit toggle/resize saves a layout.
export function useSessionsPreview(enabled: boolean) {
	const [visible, setVisible] = useState(false);
	const timer = useRef<number>(undefined);
	const cancel = () => {
		window.clearTimeout(timer.current);
		timer.current = undefined;
	};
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
		// Selecting a menu item removes its portal under the pointer. There
		// is no pointerleave in that case, so notice the next move outside.
		function onMove(event: globalThis.PointerEvent) {
			if (
				timer.current === undefined &&
				event.pointerType === "mouse" &&
				event.target instanceof Element &&
				!event.target.closest(
					'[data-sessions-preview], [data-titlebar-sessions], [role="menu"]',
				)
			)
				leave();
		}
		window.addEventListener("blur", close);
		window.addEventListener("keydown", onKey);
		window.addEventListener("pointermove", onMove);
		return () => {
			cancel();
			window.removeEventListener("blur", close);
			window.removeEventListener("keydown", onKey);
			window.removeEventListener("pointermove", onMove);
		};
	}, [visible, enabled]);
	return { visible: visible && enabled, enter, leave, cancel, close };
}
