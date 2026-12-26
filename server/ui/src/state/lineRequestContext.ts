import { createContext, type Dispatch, type SetStateAction } from "react";
import type { LineTarget } from "./lineRequest";
import type { ComposerDraft } from "./composerDraft";
import type { MessageAttachment } from "@microsoft/agent-host-protocol";
export interface LineChat {
	scope: string;
	composer: ComposerDraft;
	showSession: () => void;
}
export const LineRequestContext = createContext<
	| (LineChat & {
			attachments?: MessageAttachment[];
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
	anchor: number;
}
