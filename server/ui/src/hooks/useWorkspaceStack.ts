import { useLayoutEffect, useRef, useState } from "react";

// A desktop window below the split minimum keeps both full-height pages.
// Starting on the workspace lets the user scroll up to the chat and back
// without closing a view, dropping a draft or interrupting a live shell.
export function useWorkspaceStack(active: boolean) {
	const viewport = useRef<HTMLElement>(null);
	const [onSession, setOnSession] = useState(false);
	if (!active && onSession) setOnSession(false);
	function showSession(session: boolean) {
		const element = viewport.current;
		if (!active || !element) return;
		element.scrollTop = session ? 0 : element.clientHeight;
		setOnSession(session);
	}
	useLayoutEffect(() => {
		const element = viewport.current;
		if (!active || !element) return;
		let height = element.clientHeight;
		element.scrollTop = height;
		const scroll = () => {
			if (height === element.clientHeight)
				setOnSession(element.scrollTop < height / 2);
		};
		const observer = new ResizeObserver(() => {
			const next = element.clientHeight;
			if (next === height || !next) return;
			const session = element.scrollTop < Math.min(height, next) / 2;
			height = next;
			element.scrollTop = session ? 0 : next;
			scroll();
		});
		observer.observe(element);
		element.addEventListener("scroll", scroll);
		return () => {
			observer.disconnect();
			element.removeEventListener("scroll", scroll);
			element.scrollTop = 0;
		};
	}, [active]);
	return { viewport, onSession, showSession };
}
