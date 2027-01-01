import {
	useEffect,
	useEffectEvent,
	useRef,
	useState,
	type PointerEvent,
} from "react";

// Hover is transient. Only the panel's explicit toggle/resize saves a layout.
export function useSessionsPreview(enabled: boolean) {
	const [visible, setVisible] = useState(false);
	const timer = useRef<number>(undefined);
	const [pinned, setPinned] = useState(false);
	const cancel = () => {
		window.clearTimeout(timer.current);
		timer.current = undefined;
	};
	function close() {
		cancel();
		setVisible(false);
		setPinned(false);
	}
	function toggle() {
		if (pinned) close();
		else {
			cancel();
			setPinned(true);
			setVisible(true);
		}
	}
	function enter(event: PointerEvent) {
		if (!enabled || event.pointerType !== "mouse" || event.buttons !== 0)
			return;
		cancel();
		setVisible(true);
	}
	function leave() {
		if (pinned) return;
		cancel();
		// Leave time to cross the small gap between title bar and list.
		timer.current = window.setTimeout(close, 180);
	}
	if (!enabled && visible) {
		setVisible(false);
		setPinned(false);
	}
	const onLeave = useEffectEvent(leave);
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
				onLeave();
		}
		function outside(event: globalThis.PointerEvent) {
			if (
				pinned &&
				event.target instanceof Element &&
				!event.target.closest(
					'[data-sessions-preview], [data-titlebar-sessions], [role="menu"], [role="dialog"]',
				)
			)
				close();
		}
		window.addEventListener("pointerdown", outside);
		window.addEventListener("blur", close);
		window.addEventListener("keydown", onKey);
		window.addEventListener("pointermove", onMove);
		return () => {
			cancel();
			window.removeEventListener("pointerdown", outside);
			window.removeEventListener("blur", close);
			window.removeEventListener("keydown", onKey);
			window.removeEventListener("pointermove", onMove);
		};
	}, [visible, enabled, pinned]);
	return { visible: visible && enabled, enter, leave, cancel, close, toggle };
}
