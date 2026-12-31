import {
	defaultRangeExtractor,
	observeElementOffset,
	useVirtualizer,
} from "@tanstack/react-virtual";
import type { DisclosureCache } from "./disclosures";
import {
	type Ref,
	useImperativeHandle,
	useLayoutEffect,
	useMemo,
	useState,
} from "react";
import { turnHeightEstimator } from "./turnHeight";
import type { ChatSettings } from "../../hooks/useChatSettings";
import type { Phase } from "../../types/protocol";
import { TurnView } from "./TurnView";
import type { Turn } from "./turns";
import type { useChatScroll } from "./useChatScroll";

// Include the space above the first message in the virtualizer's coordinate
// system, or a partially visible turn can be mistaken for one above the fold.
const TOP_PADDING = 32;

export function VirtualTurns({
	turns,
	settings,
	phase,
	scroll,
	navigateRef,
	onOpenFile,
}: {
	turns: Turn[];
	settings: ChatSettings;
	phase: Phase;
	navigateRef?: Ref<(index: number) => void>;
	scroll: ReturnType<typeof useChatScroll>;
	onOpenFile?: (path: string, line?: number) => void;
}) {
	"use no memo";
	const topPadding = navigateRef ? 48 : TOP_PADDING;
	const { width, chatFontSize, codeFontSize, reviews } = scroll.metrics;
	const windowed = settings.virtualize && turns.length > 80;
	const estimate = useMemo(
		() => turnHeightEstimator(width, chatFontSize, codeFontSize),
		[width, chatFontSize, codeFontSize],
	);
	const options = useMemo(
		() => ({
			getItemKey: (index: number) => turns[index].key,
			estimateSize: (index: number) => {
				const turn = turns[index];
				const actions =
					navigateRef && turn.rows.some((row) => row.type === "assistant")
						? 36
						: 0;
				return estimate(turn, reviews.get(turn.user?.inputId ?? "")) + actions;
			},
		}),
		[turns, estimate, reviews, navigateRef],
	);
	const [disclosures] = useState<DisclosureCache>(() => new Map());
	const last = turns.length - 1;
	// Keep measurements across the transition to a windowed history, so the
	// first 80 turns don't suddenly change from real heights to estimates.
	// oxlint-disable-next-line react/incompatible-library -- Virtualizer state is read directly; compiler memoization is disabled.
	const virtual = useVirtualizer({
		count: turns.length,
		paddingStart: topPadding,
		getScrollElement: () => scroll.container.current,
		// The virtualizer's scroll-end timer can see a new position before
		// the browser delivers its scroll event. Record the movement before
		// either path mounts rows and changes the scroll range.
		observeElementOffset: (list, report) =>
			observeElementOffset(list, (top, scrolling) => {
				scroll.onOffset.current?.(top);
				report(top, scrolling);
			}),
		// Mount the tail on the very first render, before the scroll element has
		// a measured size. Otherwise the browser can clamp to an empty sizer.
		initialRect: { width: 0, height: 1 },
		initialOffset: (list) => (windowed ? list.getTotalSize() : 0),
		...options,
		overscan: 5,
		measureElement: (el, entry) =>
			entry?.borderBoxSize[0]?.blockSize ?? el.getBoundingClientRect().height,
		scrollToFn: (offset, { adjustments = 0 }) =>
			scroll.writeTop(offset + adjustments),
		rangeExtractor: (range) => {
			const indices = defaultRangeExtractor(range);
			if (indices.at(-1) !== last) indices.push(last);
			return indices;
		},
	});
	useLayoutEffect(() => {
		// Preserve the reading position in both scroll directions, even when
		// all mounted rows reflow at once. A turn crossing the top edge can
		// grow below it (streaming); only compensate turns fully above it.
		virtual.shouldAdjustScrollPositionOnItemSizeChange = (item, _, list) =>
			windowed && item.end <= (list.scrollOffset ?? 0) + 1;
	}, [virtual, windowed]);
	useImperativeHandle(navigateRef, () => (index) => {
		scroll.navigate(() => {
			if (index === 0) return scroll.writeTop(0);
			if (windowed) return virtual.scrollToIndex(index, { align: "start" });
			const el = scroll.container.current;
			const row = scroll.content.current?.querySelector(
				`[data-index="${index}"]`,
			);
			if (el && row)
				scroll.writeTop(
					el.scrollTop +
						row.getBoundingClientRect().top -
						el.getBoundingClientRect().top,
				);
		});
	});
	const items = windowed
		? virtual.getVirtualItems()
		: turns.map(({ key }, index) => ({ key, index, start: topPadding }));
	// Only earlier turns use estimated positions. The newest one stays in
	// normal flow, so the native scroll limit always ends at its real bottom,
	// even before the virtualizer measures a streaming or collapsing reply.
	return (
		<div
			data-virtual-transcript={windowed || undefined}
			className="relative"
			style={{ paddingTop: items.at(-1)?.start ?? virtual.getTotalSize() }}
		>
			{items.map((item) => (
				<div
					key={item.key}
					data-index={item.index}
					ref={virtual.measureElement}
					className="flow-root"
					style={
						windowed && item.index !== last
							? {
									position: "absolute",
									top: item.start,
									left: 0,
									width: "100%",
								}
							: undefined
					}
				>
					<TurnView
						cache={disclosures}
						turn={turns[item.index]}
						phase={phase}
						isActive={item.index === last && phase !== "idle"}
						onOpenFile={onOpenFile}
					/>
				</div>
			))}
		</div>
	);
}
