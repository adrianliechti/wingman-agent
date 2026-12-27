import { useVirtualizer } from "@tanstack/react-virtual";
import { useLayoutEffect, useMemo, useRef } from "react";
import { useChatSettings } from "../../hooks/useChatSettings";

export function VirtualOutput({
	text,
	lineClass,
}: {
	text: string;
	lineClass?: (line: string) => string;
}) {
	"use no memo";
	const scroll = useRef<HTMLDivElement>(null);
	const lines = useMemo(() => text.split("\n"), [text]);
	// Most output rows are exactly one line. Keep the same fractional height
	// for unmounted rows and let the virtualizer measure wrapped lines.
	const lineHeight = useChatSettings().codeFontSize * 1.625;
	// oxlint-disable-next-line react/incompatible-library -- Virtualizer state is read directly; compiler memoization is disabled.
	const virtual = useVirtualizer({
		count: lines.length,
		getScrollElement: () => scroll.current,
		estimateSize: () => lineHeight,
		measureElement: (el, entry) =>
			entry?.borderBoxSize[0]?.blockSize ?? el.getBoundingClientRect().height,
		overscan: 8,
	});
	useLayoutEffect(() => virtual.measure(), [virtual, lineHeight]);
	return (
		<div
			data-virtual-output
			ref={scroll}
			className="max-h-[45vh] overflow-auto overscroll-contain"
			style={{ lineHeight: `${lineHeight}px` }}
			tabIndex={0}
			aria-label="Tool output"
		>
			<div style={{ height: virtual.getTotalSize(), position: "relative" }}>
				{virtual.getVirtualItems().map((row) => (
					<div
						key={row.key}
						data-index={row.index}
						ref={virtual.measureElement}
						className={lineClass?.(lines[row.index])}
						style={{
							position: "absolute",
							top: 0,
							left: 0,
							width: "100%",
							minHeight: lineHeight,
							transform: `translateY(${row.start}px)`,
						}}
					>
						{lines[row.index] || " "}
					</div>
				))}
			</div>
		</div>
	);
}
