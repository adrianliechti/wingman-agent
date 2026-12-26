import { useLayoutEffect, useRef, useState } from "react";

// A resize of the session list or workspace divider can change the layout
// without a window resize. Ignore zero while the panel is hidden.
export function useNarrowPanel(threshold: number) {
	const ref = useRef<HTMLDivElement>(null);
	const [narrow, setNarrow] = useState(false);
	useLayoutEffect(() => {
		const panel = ref.current;
		if (!panel) return;
		const measure = () => {
			if (panel.clientWidth) setNarrow(panel.clientWidth < threshold);
		};
		const observer = new ResizeObserver(measure);
		measure();
		observer.observe(panel);
		return () => observer.disconnect();
	}, [threshold]);
	return [ref, narrow] as const;
}
