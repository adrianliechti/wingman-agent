import { createContext, type Dispatch, type SetStateAction } from "react";
import type { LineTarget } from "./lineRequest";
export interface LineChat {
	scope: string;
	attach: (text: string) => void;
	send: (text: string) => Promise<boolean>;
}
export const LineRequestContext = createContext<
	| (LineChat & {
			drafts: ReadonlyMap<string, Draft>;
			setDrafts: Dispatch<SetStateAction<ReadonlyMap<string, Draft>>>;
	  })
	| null
>(null);

export interface Draft {
	target: LineTarget;
	index: number;
	suggestion: boolean;
	text: string;
	pending?: boolean;
	failed?: boolean;
	anchor: number;
}
