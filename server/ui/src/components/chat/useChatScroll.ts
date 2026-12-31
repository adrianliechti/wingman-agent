import {
	useCallback,
	useContext,
	useEffectEvent,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import type { ChatEntry } from "../../types/session";
import type { ChatSettings } from "../../hooks/useChatSettings";
import { TurnReviewsContext } from "./turnReviewContext";

// scrollHeight and clientHeight are integers, but scrollTop can be fractional.
const END_TOLERANCE = 1;

export function useChatScroll(
	visible: boolean,
	latest: ChatEntry | undefined,
	{ chatFontSize, codeFontSize }: ChatSettings,
) {
	const container = useRef<HTMLDivElement>(null);
	const content = useRef<HTMLDivElement>(null);
	const onOffset = useRef<((top: number) => void) | null>(null);
	const following = useRef(true);
	const lastTop = useRef(0);
	const lastEnd = useRef(0);
	const lastWidth = useRef(0);
	const lastHeight = useRef(0);
	const reading = useRef<{ element: HTMLElement; offset: number } | null>(null);
	const interaction = useRef(0);
	const textWidth = useRef(762);
	const { reviews } = useContext(TurnReviewsContext);
	const [pausedAt, setPausedAt] = useState<ChatEntry>();
	const [metrics, setMetrics] = useState({
		width: 762,
		chatFontSize,
		codeFontSize,
		reviews,
	});
	const [showJump, setShowJump] = useState(false);

	// Also record the virtualizer's corrections for measurements above the
	// viewport. An echo of a write is not a reader scrolling away. A timeout
	// here would swallow the first gesture after every streaming update.
	const writeTop = useCallback((top: number) => {
		const el = container.current;
		if (!el) return;
		el.scrollTop = top;
		lastTop.current = el.scrollTop;
	}, []);

	// A chapter jump can unmount the row being read. Release that anchor
	// before virtual measurements arrive, and keep the destination in view.
	const navigate = (jump: () => void) => {
		interaction.current++;
		reading.current = null;
		following.current = false;
		jump();
		const el = container.current;
		const atEnd =
			!el || el.scrollHeight - el.clientHeight - el.scrollTop <= END_TOLERANCE;
		following.current = atEnd;
		setPausedAt(atEnd ? undefined : latest);
		setShowJump(!atEnd);
	};

	const jumpToLatest = useCallback(() => {
		following.current = true;
		reading.current = null;
		const el = container.current;
		if (el) writeTop(el.scrollHeight);
		setPausedAt(undefined);
		setShowJump(false);
	}, [writeTop]);

	const sync = useEffectEvent((paintedEnd?: number, scrolled = false) => {
		const el = container.current;
		if (!el || !el.clientHeight) return;
		const end = el.scrollHeight - el.clientHeight;
		const resized =
			el.clientWidth !== lastWidth.current ||
			el.clientHeight !== lastHeight.current;
		// WebKit can clamp the offset to a temporary, shorter layout before
		// delivering either observer. A change of scrollTop during reflow is
		// not by itself evidence of a gesture.
		const moved = el.scrollTop !== lastTop.current;
		const userScroll = scrolled && moved && !resized && end === lastEnd.current;
		if (userScroll) interaction.current++;
		const anchor = reading.current;
		if (resized && !following.current && anchor?.element.isConnected) {
			const offset =
				anchor.element.getBoundingClientRect().top -
				el.getBoundingClientRect().top;
			writeTop(el.scrollTop + offset - anchor.offset);
		}
		const top = el.scrollTop;
		const distance = end - top;
		// A ResizeObserver can run before the scroll event for a gesture.
		// Growth moves the end alone. A gesture also changes the actual offset.
		const reachedPreviousEnd =
			top > lastTop.current &&
			(Math.abs(top - lastEnd.current) <= END_TOLERANCE ||
				(paintedEnd !== undefined &&
					Math.abs(top - paintedEnd) <= END_TOLERANCE));
		if (distance <= END_TOLERANCE || reachedPreviousEnd)
			following.current = true;
		else if (userScroll) following.current = false;
		lastTop.current = top;
		lastEnd.current = end;
		lastWidth.current = el.clientWidth;
		lastHeight.current = el.clientHeight;
		if (following.current) reading.current = null;
		if (following.current && distance > END_TOLERANCE) writeTop(end);
		// Re-estimating unmounted history for a new width or font halfway
		// through a chat can move the visible turn right out of the window.
		// While reading, let only real row measurements update the layout.
		const width = textWidth.current;
		if (
			following.current &&
			(metrics.width !== width ||
				metrics.reviews !== reviews ||
				metrics.chatFontSize !== chatFontSize ||
				metrics.codeFontSize !== codeFontSize)
		)
			setMetrics({ width, chatFontSize, codeFontSize, reviews });
		const paused = !following.current;
		setPausedAt((previous) => (paused ? (previous ?? latest) : undefined));
		setShowJump(paused && distance > END_TOLERANCE);
	});

	useLayoutEffect(() => {
		const el = container.current;
		const body = content.current;
		if (!visible || !el || !body) return;
		// Activity detaches the effects while the workspace covers the chat.
		// A browser can clamp the hidden pane, but no gesture took place there.
		lastTop.current = el.scrollTop;
		let paintedEnd = el.scrollHeight - el.clientHeight;
		let frame = 0;
		let readFrame = 0;
		const rememberPosition = () => {
			// The virtualizer mounts newly visible rows after the scroll event.
			cancelAnimationFrame(readFrame);
			readFrame = requestAnimationFrame(() => {
				if (following.current || !el.clientHeight) return;
				const top = el.getBoundingClientRect().top;
				for (const element of body.querySelectorAll<HTMLElement>(
					"[data-entry-id]",
				)) {
					const rect = element.getBoundingClientRect();
					if (rect.bottom > top) {
						reading.current = { element, offset: rect.top - top };
						break;
					}
				}
			});
		};
		const observer = new ResizeObserver((changes) => {
			for (const { target, contentRect } of changes) {
				if (target === body && contentRect.width)
					textWidth.current = Math.round(contentRect.width);
			}
			sync(paintedEnd);
			// A gesture can reach the last painted bottom just before new text
			// arrives. Keep that limit through the next scroll event, which can
			// be delivered one frame after this resize.
			const end = el.scrollHeight - el.clientHeight;
			cancelAnimationFrame(frame);
			frame = requestAnimationFrame(() => {
				paintedEnd = end;
			});
		});
		observer.observe(el);
		observer.observe(body);
		onOffset.current = (top) => {
			if (top !== lastTop.current) sync(paintedEnd, true);
			if (!following.current) rememberPosition();
		};
		// WebKit can coalesce an upward wheel step with a follow write in
		// the same frame. Respect that gesture even if the scroll event only
		// echoes the write. Leave scrolling itself to the browser.
		const onWheel = (event: WheelEvent) => {
			if (
				!following.current ||
				event.deltaY >= 0 ||
				event.ctrlKey ||
				event.shiftKey ||
				event.defaultPrevented ||
				el.scrollTop <= 0
			)
				return;
			let target = event.target instanceof Element ? event.target : null;
			while (target && target !== el) {
				if (
					target.scrollHeight > target.clientHeight &&
					/auto|scroll/.test(getComputedStyle(target).overflowY)
				)
					return;
				target = target.parentElement;
			}
			following.current = false;
			interaction.current++;
		};
		// The reader just asked to see what is inside this row. Following its
		// bottom would scroll the disclosure and the start of its text away.
		const onExpand = (event: MouseEvent) => {
			if (
				event.target instanceof Element &&
				event.target.closest(
					'button[aria-expanded="false"], details:not([open]) > summary',
				)
			) {
				following.current = false;
				interaction.current++;
				rememberPosition();
			}
		};
		body.addEventListener("click", onExpand, true);
		el.addEventListener("wheel", onWheel, { passive: true });
		return () => {
			onOffset.current = null;
			observer.disconnect();
			cancelAnimationFrame(frame);
			cancelAnimationFrame(readFrame);
			body.removeEventListener("click", onExpand, true);
			el.removeEventListener("wheel", onWheel);
		};
	}, [visible]);

	// Follow the streamed row in the same commit. A frame can start before
	// ResizeObserver runs, leaving the last line below the viewport for that
	// frame. While paused, leave the offset for the scroll/resize handlers:
	// they know the last painted end a downward gesture could have reached.
	// Still observe later changes such as images and pane resizing.
	useLayoutEffect(() => {
		if (visible && following.current) sync();
	}, [visible, latest, reviews, chatFontSize, codeFontSize]);

	return {
		container,
		onOffset,
		metrics,
		content,
		following,
		interaction,
		lastTop,
		writeTop,
		navigate,
		jumpToLatest,
		showJump,
		unread: pausedAt !== latest,
	};
}
