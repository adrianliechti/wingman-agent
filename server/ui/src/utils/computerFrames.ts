export interface ComputerStep {
	type: string;
	label: string;
	keys?: string[];
	/** Fractions of the screenshot the step was aimed at. */
	points?: [number, number][];
}

export interface ComputerCall {
	id?: string;
	time?: string;
	target?: string;
	recipient?: string;
	steps?: ComputerStep[];
	/** The step that is running or failed. */
	index?: number;
	error?: string;
	screenshot?: boolean;
	/** A live screenshot. Saved ones load from the session's history. */
	src?: string;
	/** What the user picked, before the agent took its own first look. */
	preview?: boolean;
	running?: boolean;
}

/** A screenshot with what the agent did on it before it looked again. */
export interface ComputerFrame {
	id: string;
	time: number;
	target: string;
	src?: string;
	preview?: boolean;
	recipient?: string;
	steps: ComputerStep[];
	/** How many of the steps finished. */
	done: number;
	running?: boolean;
	error?: string;
}

const timeOf = (call: ComputerCall) => Date.parse(call.time ?? "") || 0;

/** Live calls win over their saved copy, which has no local screenshot. */
export function mergeCalls(saved: ComputerCall[], live: ComputerCall[]) {
	const ids = new Set(live.map((call) => call.id));
	return [...saved.filter((call) => !ids.has(call.id)), ...live].sort(
		(a, b) => timeOf(a) - timeOf(b),
	);
}

const looksOnly = new Set(["screenshot", "wait"]);

/**
 * Each call acts on the screenshot of the call before it and ends with a new
 * one, so its steps belong to the previous frame.
 */
export function buildFrames(
	calls: ComputerCall[],
	screenshotURL: (id: string) => string,
): ComputerFrame[] {
	const frames: ComputerFrame[] = [];
	for (const call of calls) {
		const id = call.id ?? call.time ?? "";
		const steps = call.steps ?? [];
		const acted = steps.some((step) => !looksOnly.has(step.type));
		const last = frames.at(-1);
		if (acted || call.error) {
			const outcome = {
				recipient: call.recipient,
				steps: acted ? steps.filter((step) => step.type !== "screenshot") : [],
				done: steps
					.slice(0, call.index ?? 0)
					.filter((step) => step.type !== "screenshot").length,
				running: call.running,
				error: call.error,
			};
			if (acted && last?.src && !last.steps.length)
				Object.assign(last, outcome);
			else
				frames.push({
					id: `${id}:steps`,
					time: timeOf(call),
					target: call.target ?? "",
					...outcome,
				});
		}
		if (!call.screenshot) continue;
		if (frames.at(-1)?.preview) frames.pop();
		frames.push({
			id,
			time: timeOf(call),
			target: call.target ?? "",
			src: call.src ?? screenshotURL(id),
			preview: call.preview,
			steps: [],
			done: 0,
		});
	}
	return frames;
}

/** Where the last pointer action since a moment left the pointer. */
export function pointerPosition(frames: ComputerFrame[], since: number) {
	for (const frame of frames.toReversed()) {
		if (frame.time < since) return;
		const reached = frame.steps.slice(0, frame.done + (frame.running ? 1 : 0));
		const point = reached.findLast((step) => step.points?.length)?.points;
		if (point) return point.at(-1);
	}
}

const symbols: Record<string, string> = {
	cmd: "⌘",
	ctrl: "⌃",
	alt: "⌥",
	shift: "⇧",
	enter: "↩",
	tab: "⇥",
	escape: "Esc",
	space: "Space",
	backspace: "⌫",
	delete: "⌦",
	home: "↖",
	end: "↘",
	pageup: "⇞",
	pagedown: "⇟",
	left: "←",
	right: "→",
	up: "↑",
	down: "↓",
};
const names: Record<string, string> = {
	ctrl: "Ctrl",
	alt: "Alt",
	shift: "Shift",
	enter: "Enter",
	tab: "Tab",
	backspace: "Backspace",
	delete: "Del",
	home: "Home",
	end: "End",
	pageup: "PgUp",
	pagedown: "PgDn",
};
export const keySymbol = (key: string, mac: boolean) =>
	(!mac && names[key]) || (symbols[key] ?? key.toUpperCase());
