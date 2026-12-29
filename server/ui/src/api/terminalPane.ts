import { workspaceURL } from "./http.ts";

/** What a pane tells: its state, input for the program, and wishes. */
export type PaneEvent =
	| { type: "connected" }
	| {
			type: "state";
			cols: number;
			rows: number;
			matches: number;
			more: boolean;
			current: number;
	  }
	| { type: "input"; text: string }
	| { type: "menu"; selected: boolean; link: string }
	| { type: "open"; uri: string }
	| { type: "copy"; text: string }
	| { type: "paste" }
	| { type: "badQuery"; message: string };

/** The page's half of a terminal: pane.js of github.com/adrianliechti/terminal,
 * which the server has in the version of its other half. */
export interface TerminalPane {
	set(properties: { visible?: boolean; covered?: boolean }): void;
	update(): void;
	focus(): void;
	configure(name: string): void;
	write(text: string, replay?: boolean): void;
	command(name: string, more?: object): void;
	send(message: object): void;
	close(): void;
}

interface PaneModule {
	Pane: new (
		element: HTMLElement,
		options: {
			url: string;
			config: string;
			text: boolean;
			keydown: (event: KeyboardEvent, pane: TerminalPane) => boolean;
			on: (event: PaneEvent, pane: TerminalPane) => void;
		},
	) => TerminalPane;
}

// The desktop app shows terminals in the process of its windows, on native
// surfaces. In a browser they show on a canvas.
const base = window.shell ? "/app/terminal" : "/api/terminal";

export function loadPane(): Promise<PaneModule> {
	return import(/* @vite-ignore */ workspaceURL(`${base}/pane.js`));
}

export function paneURL(): string {
	const id = window.shell && sessionStorage.getItem("wingman.window");
	return workspaceURL(id ? `${base}?window=${encodeURIComponent(id)}` : base);
}
