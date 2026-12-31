import { Component } from "react";
import type { Phase } from "../../types/protocol";
import type { ChatSettings } from "../../hooks/useChatSettings";
import type { useChatScroll } from "./useChatScroll";

interface Props {
	phase: Phase;
	settings: ChatSettings;
	scroll: ReturnType<typeof useChatScroll>;
}

interface Anchor {
	element: HTMLElement;
	top: number;
}

type Snapshot = "end" | Anchor[] | null;

// Finishing a turn removes the working indicator and can add a summary, which
// moves the end of the chat. Preserve the first visible entry that survives the update.
export class ScrollSnapshot extends Component<Props> {
	getSnapshotBeforeUpdate(previous: Props): Snapshot {
		const { phase, settings, scroll } = this.props;
		const el = scroll.container.current;
		const content = scroll.content.current;
		const finished = previous.phase !== "idle" && phase === "idle";
		if (!el || !content || (!finished && settings === previous.settings))
			return null;
		// Removing the working indicator can clamp scrollTop mid-commit,
		// before the summary is inserted. Capture the reader's intent first.
		if (scroll.following.current && el.scrollTop === scroll.lastTop.current)
			return "end";
		const viewport = el.getBoundingClientRect();
		const anchors: Anchor[] = [];
		for (const element of content.querySelectorAll<HTMLElement>(
			"[data-entry-id]",
		)) {
			const rect = element.getBoundingClientRect();
			if (rect.top >= viewport.bottom) break;
			if (rect.bottom > viewport.top) anchors.push({ element, top: rect.top });
		}
		return anchors;
	}

	componentDidUpdate(
		_previous: Props,
		_previousState: unknown,
		snapshot: Snapshot,
	) {
		const { scroll } = this.props;
		const el = scroll.container.current;
		if (!el || !snapshot) return;
		if (snapshot === "end") {
			scroll.writeTop(el.scrollHeight);
			return;
		}
		// A thought may still be mounted, but if its entire remaining height
		// is above the viewport it no longer anchors anything the user sees.
		const top = el.getBoundingClientRect().top;
		const anchor = snapshot.find(
			({ element, top: before }) =>
				element.isConnected &&
				before + element.getBoundingClientRect().height > top,
		);
		if (anchor) {
			scroll.following.current = false;
			scroll.writeTop(
				el.scrollTop + anchor.element.getBoundingClientRect().top - anchor.top,
			);
		}
	}

	render() {
		return null;
	}
}
