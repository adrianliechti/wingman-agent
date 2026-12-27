import type { TurnReview } from "../../api/turnReviews.ts";
import type { ChatEntry } from "../../types/session.ts";
import { visibleFiles } from "./turnReviewContext.ts";
import type { Turn } from "./turns.ts";

// CJK glyphs occupy roughly twice the width of an average Latin character.
function textColumns(text: string) {
	return (
		text.length +
		(text.match(/[\u2e80-\u9fff\uac00-\ud7af\uf900-\ufaff\uff01-\uff60]/g)
			?.length ?? 0)
	);
}

// Estimate the space for unmounted history without parsing Markdown or
// rendering hidden DOM. One fixed estimate makes the scroll thumb grow or
// shrink on every page of short replies or large code blocks.
export function turnHeightEstimator(width: number, font: number, code: number) {
	const lineHeight = font * 1.5;
	const columns = Math.max(1, Math.floor(width / (font * 0.5)));
	const bubble = Math.min(width * (width < 460 ? 0.92 : 0.84), 608);
	const userColumns = Math.max(1, Math.floor((bubble - 32) / (font * 0.5)));
	const detail = Math.max(12, font - 2) * 1.5 + 6;
	// The streamed answer changes frequently, while older entries are immutable.
	const cache = new WeakMap<ChatEntry, number>();

	function markdownHeight(text: string) {
		let height = 0;
		let fence = "";
		let paragraph = 0;
		// Markdown joins a paragraph's soft line breaks. Treating every source
		// line as a displayed row can overestimate a wrapped reply many times.
		const flush = () => {
			if (!paragraph) return;
			height += (height ? 8 : 0) + Math.ceil(paragraph / columns) * lineHeight;
			paragraph = 0;
		};
		for (const source of text.split("\n")) {
			const line = source.trim();
			if (fence) {
				if (line.startsWith(fence)) fence = "";
				else height += code * 1.55;
			} else if (line.startsWith("```") || line.startsWith("~~~")) {
				flush();
				fence = line.slice(0, 3);
				height += 34 + 10; // Code header, padding and margin
			} else if (!line) {
				flush();
			} else if (line.startsWith("|") && line.includes("|", 1)) {
				flush();
				if (!/^[|:\s-]+$/.test(line)) height += lineHeight + 11;
			} else if (/^(?:[-+*]|\d+[.)]|#{1,6})\s/.test(line)) {
				flush();
				height += Math.ceil(textColumns(line) / columns) * lineHeight + 2;
			} else {
				paragraph += (paragraph ? 1 : 0) + textColumns(line);
			}
		}
		flush();
		return height;
	}

	function estimateEntry(entry: ChatEntry) {
		const known = cache.get(entry);
		if (known !== undefined) return known;
		let height = 0;
		if (entry.type === "user") {
			height = 24 + 36; // Bubble padding and space before the answer
			for (const line of entry.content.split("\n"))
				height +=
					Math.max(1, Math.ceil(textColumns(line) / userColumns)) * lineHeight;
			if (entry.files?.length || entry.attachments?.length) height += 28;
		} else if (entry.type === "assistant") {
			height = 20 + markdownHeight(entry.content);
		} else {
			height = detail + (entry.type === "tool" ? 0 : 12);
		}
		if (entry.images?.length) height += 168;
		cache.set(entry, height);
		return height;
	}

	return (turn: Turn, review?: TurnReview) => {
		let height = turn.user ? estimateEntry(turn.user) : 0;
		if (turn.reply.length && turn.working.some((e) => e.type === "tool"))
			height += detail + 16; // Completed tool runs fold into one row
		else for (const entry of turn.working) height += estimateEntry(entry);
		for (const entry of turn.reply) height += estimateEntry(entry);
		if (review) {
			height += 24; // Space after the card
			const count = review.files.length;
			// File list header and padding, then one row per visible file
			// and a disclosure for the remaining files.
			if (count) height += 54.5 + 31.5 * Math.min(count, visibleFiles + 1);
			if (review.checks.length) height += 32;
			else if (
				review.outcome === "incomplete" ||
				review.validation !== "not_run"
			)
				height += 24;
		}
		return height;
	};
}
