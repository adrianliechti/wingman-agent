import { expect, type Locator } from "@playwright/test";
import type { ChatEntry } from "../src/types/session.ts";

export function earlierTurns(count: number): ChatEntry[] {
	return Array.from({ length: count }, (_, i) => [
		{ id: `q-${i}`, type: "user" as const, content: `Question ${i}` },
		{
			id: `a-${i}`,
			type: "assistant" as const,
			content: `Answer ${i}. ` + "Some prior work. ".repeat((i % 7) ** 2),
		},
	]).flat();
}

// A mounted (even "visible") last turn may be entirely offscreen. Check both
// the native limit and the actual message, after virtual rows have remeasured.
export async function expectChatEnd(history: Locator) {
	await expect
		.poll(() =>
			history.evaluate(async (el) => {
				for (let frame = 0; frame < 3; frame++) {
					await new Promise(requestAnimationFrame);
					const last = Array.from(
						el.querySelectorAll(
							"[data-entry-id], [data-chat-working], [data-turn-review]",
						),
					).at(-1);
					if (!last) return "missing last entry";
					const bottom =
						el.getBoundingClientRect().bottom -
						last.getBoundingClientRect().bottom;
					const gap = el.scrollHeight - el.clientHeight - el.scrollTop;
					if (Math.abs(gap) > 1 || bottom < -1 || bottom > 40)
						return { gap, bottom };
				}
				return null;
			}),
		)
		.toBeNull();
}
