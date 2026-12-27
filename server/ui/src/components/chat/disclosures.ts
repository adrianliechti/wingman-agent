import { createContext, useContext, useMemo, useState } from "react";

// Keep only explicit choices in the transcript. Virtualizing an open tool
// should discard its DOM, not the user's choice or the row's measured height.
type Choices = ReadonlyMap<string, boolean>;
export type DisclosureCache = Map<string, Choices>;

export function useTurnDisclosures(turn: string, cache?: DisclosureCache) {
	const [choices, setChoices] = useState<Choices>(
		() => cache?.get(turn) ?? new Map(),
	);
	return useMemo(
		() => ({
			choices,
			set(name: string, open: boolean) {
				const next = new Map(choices);
				next.set(name, open);
				// Don't fold a tool the user opened when the answer completes.
				if (open && name.startsWith("detail:")) next.set("steps", true);
				cache?.set(turn, next);
				setChoices(next);
			},
		}),
		[choices, cache, turn],
	);
}

export const Disclosures = createContext<ReturnType<
	typeof useTurnDisclosures
> | null>(null);

export function useDisclosure(name: string, defaultOpen = false) {
	const state = useContext(Disclosures)!;
	return [
		state.choices.get(name) ?? defaultOpen,
		(open: boolean) => state.set(name, open),
	] as const;
}
