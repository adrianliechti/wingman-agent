import {
	ChevronDown,
	ChevronUp,
	ClipboardPaste,
	Copy,
	Eraser,
	Search,
	SquareDashedMousePointer,
	X,
} from "lucide-react";
import {
	type Ref,
	useCallback,
	useEffect,
	useEffectEvent,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { TerminalMenu } from "./TerminalMenu";
import { useTerminalConfig } from "../hooks/useTerminalConfig";
import type { TerminalState } from "@microsoft/agent-host-protocol";
import { defaultFindOptions } from "../api/search.ts";
import {
	loadPane,
	paneURL,
	type PaneEvent,
	type TerminalPane,
} from "../api/terminalPane.ts";
import {
	hostTerminalClientId,
	terminalURI,
	ownTerminalClaim,
	type TerminalLaunch,
} from "../api/terminals.ts";
import { useColorScheme } from "../hooks/useColorScheme";
import type { ChannelUpdate } from "../state/ahpConnection.ts";
import { ActionType } from "../state/ahpValues.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { overlaysOpen, watchOverlays } from "../utils/nativeSurface.ts";
import { IS_MAC, IS_WINDOWS } from "../utils/platform.ts";
import { FindButtons } from "./FindOptions";
import {
	FloatingMenu,
	menuClass,
	MenuItem,
	MenuSeparator,
} from "./ui/Floating";

interface Props {
	toolbar?: HTMLElement | null;
	id: string;
	launch?: TerminalLaunch;
	placement?: "split" | "fullscreen";
	onExit: (error?: unknown) => void;
	onTitle: (id: string, title: string) => void;
}

type Matches = Pick<
	Extract<PaneEvent, { type: "state" }>,
	"matches" | "more" | "current"
>;
const noMatches: Matches = { matches: 0, more: false, current: 0 };
interface FindQuery {
	text: string;
	case: boolean;
	word: boolean;
	regexp: boolean;
}

/** Shows a terminal channel of the host. The page dispatches what the user
 * types and writes the output to a pane, which has the terminal's screen and
 * history and draws them. */
export function TerminalView({
	toolbar,
	id,
	launch,
	placement,
	onExit,
	onTitle,
}: Props) {
	const pending = useRef(launch);
	const hostRef = useRef<HTMLDivElement>(null);
	const paneRef = useRef<TerminalPane | null>(null);
	const pointer = useRef({ x: 0, y: 0 });
	const focusWanted = useRef(false);
	const scheme = useTerminalConfig(useColorScheme());
	const schemeRef = useRef(scheme);
	const [status, setStatus] = useState("");
	const [menu, setMenu] = useState<{
		x: number;
		y: number;
		selected: boolean;
		link: string;
	} | null>(null);
	const [finding, setFinding] = useState(false);
	const findInput = useRef<HTMLInputElement>(null);
	const activeQuery = useRef<FindQuery | null>(null);
	const [matches, setMatches] = useState<Matches>(noMatches);
	const [invalid, setInvalid] = useState("");

	const handleTitle = useEffectEvent(onTitle);
	const handleExit = useEffectEvent(onExit);

	const paste = useCallback(() => {
		// Only the desktop app reaches the clipboard from outside the page.
		if (window.shell) paneRef.current?.command("paste");
		else
			void navigator.clipboard
				.readText()
				.then((text) => paneRef.current?.send({ type: "paste", text }))
				.catch(() => setStatus("The browser does not allow to paste."));
	}, []);

	useEffect(() => {
		const host = hostRef.current;
		if (!host) return;
		const ahp = workspaceClient().ahp,
			uri = terminalURI(id);
		let pane: TerminalPane | undefined;
		let size = { cols: 0, rows: 0 };
		let owned = false,
			exited = false,
			sawRunning = false,
			claiming = false,
			known = false,
			stopped = false;
		let early = ""; // typed before the channel's state is here
		const report = (error: unknown) => {
			if (!stopped)
				setStatus(error instanceof Error ? error.message : String(error));
		};
		const resize = () => {
			if (owned && !exited && size.cols && ahp.getConnected())
				void ahp
					.dispatch(uri, { type: ActionType.TerminalResized, ...size })
					.catch(report);
		};
		const input = (data: string) => {
			if (data && owned && !exited && ahp.getConnected())
				void ahp
					.dispatch(uri, { type: ActionType.TerminalInput, data })
					.catch(report);
		};
		let release = () => {};
		const attach = () => {
			function onUpdate(event: ChannelUpdate) {
				const state = event.state as TerminalState;
				const wasOwned = owned,
					wasExited = exited;
				owned =
					state.claim.kind === "client" &&
					state.claim.clientId === ahp.clientId;
				exited = state.lifecycle.status === "exited";
				if (event.snapshot) {
					pane?.command("reset");
					// Queries in replayed output must not answer into the live shell.
					pane?.write(
						state.content
							.map((part) =>
								part.type === "command" ? part.output : part.value,
							)
							.join(""),
						true,
					);
					// A reconnected pane has lost its search as well as its screen.
					if (activeQuery.current)
						pane?.send({ type: "find", ...activeQuery.current });
					if (state.cols !== size.cols || state.rows !== size.rows) resize();
				} else if (event.action?.action.type === "terminal/data")
					pane?.write(event.action.action.data);
				else if (event.action?.action.type === "terminal/cleared")
					pane?.command("reset");
				if (!known) {
					known = true;
					input(early);
				}
				// A host-created or handed-over terminal takes this client's size.
				if (owned && !wasOwned && !event.snapshot) resize();
				if (!exited) sawRunning = true;
				else if (sawRunning && !wasExited) handleExit();
				if (
					event.snapshot ||
					event.action?.action.type === "terminal/titleChanged"
				)
					handleTitle(id, state.title);
				setStatus(
					exited
						? `Exited${state.lifecycle.status === "exited" && state.lifecycle.exitCode !== undefined ? ` (${state.lifecycle.exitCode})` : ""}`
						: owned
							? ""
							: "Read only · owned by another client",
				);
				const handedOver =
					event.action?.action.type === "terminal/claimed" &&
					state.claim.kind === "client" &&
					state.claim.clientId === hostTerminalClientId;
				if (!owned && !claiming && (event.snapshot || handedOver)) {
					claiming = true;
					void ahp
						.dispatch(uri, {
							type: ActionType.TerminalClaimed,
							claim: ownTerminalClaim(),
						})
						.catch(() => {})
						.finally(() => {
							claiming = false;
						});
				}
			}
			// A new pane is empty: it gets all that the channel has.
			const previous = release;
			release = ahp.watch(uri, onUpdate, (error) => report(error));
			previous();
		};
		const receive = (event: PaneEvent) => {
			if (stopped) return;
			switch (event.type) {
				case "connected":
					if (!pending.current) attach();
					break;
				case "open":
					if (/^(https?|mailto):/i.test(event.uri))
						window.open(event.uri, "_blank", "noopener");
					break;
				case "state":
					setMatches((current) =>
						current.matches === event.matches &&
						current.more === event.more &&
						current.current === event.current
							? current
							: {
									matches: event.matches,
									more: event.more,
									current: event.current,
								},
					);
					if (event.matches) setInvalid("");
					if (event.cols !== size.cols || event.rows !== size.rows) {
						const first = !size.cols;
						size = { cols: event.cols, rows: event.rows };
						if (first && pending.current) {
							// zsh writes a full row before the first prompt. A wider
							// default PTY would wrap that row and leave a stray %.
							void pending.current.start(size).then(
								() => {
									pending.current = undefined;
									if (!stopped) attach();
								},
								(error) => {
									if (!stopped) handleExit(error);
								},
							);
						} else resize();
					}
					break;
				case "input":
					if (known) input(event.text);
					else early += event.text;
					break;
				case "menu":
					setMenu({
						...pointer.current,
						selected: event.selected,
						link: event.link,
					});
					break;
				case "copy":
					void navigator.clipboard.writeText(event.text).catch(() => {});
					break;
				case "paste":
					paste();
					break;
				case "badQuery":
					setInvalid(event.message);
					break;
			}
		};
		void loadPane()
			.then(({ Pane }) => {
				if (stopped) return;
				pane = paneRef.current = new Pane(host, {
					url: paneURL(),
					config: schemeRef.current,
					text: true,
					keydown: (event, pane) => {
						const key = event.key.toLowerCase();
						if (IS_MAC) {
							// The menu bar copies and pastes.
							if (
								!event.metaKey ||
								event.altKey ||
								event.ctrlKey ||
								event.shiftKey ||
								key !== "a"
							)
								return false;
							pane.command("selectAll");
							return true;
						}
						if (!event.ctrlKey || event.altKey || event.metaKey) return false;
						if (key === "v" && (event.shiftKey || IS_WINDOWS)) paste();
						else if (!event.shiftKey) return false;
						else if (key === "c") pane.command("copy");
						else if (key === "a") pane.command("selectAll");
						else return false;
						return true;
					},
					on: receive,
				});
				if (focusWanted.current && !findInput.current) pane.focus();
			})
			.catch((error) => {
				if (stopped) return;
				if (pending.current) handleExit(error);
				else report(error);
			});

		const releaseConnection = ahp.subscribeConnection(() => {
			if (!ahp.getConnected())
				setStatus(
					ahp.getReplaced()
						? "Workspace changed. Reload to reconnect."
						: "Reconnecting terminal…",
				);
		});
		const onPointer = (event: MouseEvent) => {
			pointer.current = { x: event.clientX, y: event.clientY };
		};
		host.addEventListener("mousedown", onPointer, true);
		// What the terminal took is no shortcut of the page.
		const onKey = (event: KeyboardEvent) => {
			if (event.defaultPrevented) event.stopPropagation();
		};
		host.addEventListener("keydown", onKey);

		return () => {
			stopped = true;
			release();
			releaseConnection();
			host.removeEventListener("mousedown", onPointer, true);
			host.removeEventListener("keydown", onKey);
			pane?.close();
			paneRef.current = null;
		};
	}, [id, paste]);

	useEffect(() => {
		schemeRef.current = scheme;
		paneRef.current?.configure(scheme);
	}, [scheme]);

	useEffect(() => {
		focusWanted.current = !!placement;
		if (!placement) return;
		// Without a pane yet, keys must not go on to the chat.
		const handle = window.setTimeout(
			() => (findInput.current ?? paneRef.current ?? hostRef.current)?.focus(),
			0,
		);
		return () => window.clearTimeout(handle);
	}, [placement]);

	// A native surface follows the element, and goes while the page has to
	// draw above it.
	const pageCovers = !!status || !!menu;
	useEffect(() => {
		if (!window.shell || !placement) return;
		let animation = 0,
			check = true,
			covered = false;
		const release = watchOverlays(() => {
			check = true;
		});
		const track = () => {
			if (check) {
				check = false;
				covered = overlaysOpen();
			}
			paneRef.current?.set({ covered: covered || pageCovers });
			animation = requestAnimationFrame(track);
		};
		track();
		return () => {
			release();
			cancelAnimationFrame(animation);
		};
	}, [placement, pageCovers]);

	function openFind() {
		setMenu(null);
		setFinding(true);
		// autoFocus handles the first mount. Find can already be open while
		// the shell or one of the search buttons has focus.
		findInput.current?.focus();
		findInput.current?.select();
	}
	function closeFind() {
		activeQuery.current = null;
		setFinding(false);
		setInvalid("");
		paneRef.current?.send({ type: "find", text: "" });
		paneRef.current?.focus();
	}
	const run = (command: string) => () => {
		setMenu(null);
		paneRef.current?.command(command);
		paneRef.current?.focus();
	};
	const commandKey = (key: string) =>
		IS_MAC ? `⌘${key}` : `Ctrl+Shift+${key}`;

	return (
		<div
			className="relative flex h-full w-full flex-col bg-bg"
			onKeyDownCapture={(event) => {
				// Handle Find in both the pane and the search field, before the
				// pane can send the keystroke to the program.
				if (
					!IS_MAC ||
					!event.metaKey ||
					event.ctrlKey ||
					event.altKey ||
					event.nativeEvent.isComposing
				)
					return;
				const key = event.key.toLowerCase();
				if (key === "f" && !event.shiftKey) openFind();
				else if (key === "g" && finding)
					paneRef.current?.command("match", { dir: event.shiftKey ? -1 : 1 });
				else return;
				event.preventDefault();
				event.stopPropagation();
			}}
		>
			{toolbar &&
				placement &&
				createPortal(
					<TerminalMenu onFind={openFind} onClear={run("clear")} />,
					toolbar,
				)}
			{finding && (
				<TerminalFind
					ref={findInput}
					matches={matches}
					invalid={invalid}
					find={(query) => {
						activeQuery.current = query;
						setInvalid("");
						paneRef.current?.send({ type: "find", ...query });
					}}
					step={(dir) => paneRef.current?.command("match", { dir })}
					close={closeFind}
				/>
			)}
			<div className="relative min-h-0 flex-1">
				<div
					ref={hostRef}
					data-terminal
					tabIndex={-1}
					className="size-full outline-none"
				/>
				{status && (
					<div
						role="status"
						className="absolute top-2 right-2 rounded bg-bg-elevated px-2 py-1 text-[11px] text-fg-muted"
					>
						{status}
					</div>
				)}
			</div>
			<FloatingMenu
				open={!!menu}
				onOpenChange={(open) => !open && setMenu(null)}
				reference={menu}
				gap={0}
				label="Terminal"
				className={menuClass}
				returnFocus={false}
			>
				<MenuItem
					icon={<Copy size={14} />}
					label="Copy"
					hint={commandKey("C")}
					disabled={!menu?.selected}
					onClick={run("copy")}
				/>
				<MenuItem
					icon={<ClipboardPaste size={14} />}
					label="Paste"
					hint={commandKey("V")}
					onClick={() => {
						setMenu(null);
						paste();
						paneRef.current?.focus();
					}}
				/>
				{menu?.link && (
					<MenuItem
						icon={<Copy size={14} />}
						label="Copy Link"
						onClick={() => {
							setMenu(null);
							paneRef.current?.command("copyText", { text: menu.link });
							paneRef.current?.focus();
						}}
					/>
				)}
				<MenuItem
					icon={<SquareDashedMousePointer size={14} />}
					label="Select All"
					hint={IS_MAC ? "⌘A" : undefined}
					onClick={run("selectAll")}
				/>
				<MenuSeparator />
				<MenuItem
					icon={<Search size={14} />}
					label="Find…"
					hint={IS_MAC ? "⌘F" : undefined}
					onClick={openFind}
				/>
				<MenuItem
					icon={<Eraser size={14} />}
					label="Clear"
					onClick={run("clear")}
				/>
			</FloatingMenu>
		</div>
	);
}

function TerminalFind({
	ref,
	matches,
	invalid,
	find,
	step,
	close,
}: {
	ref: Ref<HTMLInputElement>;
	matches: Matches;
	invalid: string;
	find: (query: FindQuery) => void;
	step: (dir: number) => void;
	close: () => void;
}) {
	const [query, setQuery] = useState({ ...defaultFindOptions, query: "" });
	const count = matches.matches;
	const change = (next: typeof query) => {
		setQuery(next);
		find({
			text: next.query,
			case: next.case_sensitive,
			word: next.whole_word,
			regexp: next.regex,
		});
	};
	return (
		<div
			role="search"
			onKeyDown={(event) => {
				if (event.key === "Escape" && !event.nativeEvent.isComposing) {
					event.stopPropagation();
					close();
				}
			}}
			className="flex shrink-0 flex-wrap items-center justify-end gap-1 border-b border-border bg-bg-surface px-2 py-1 text-[13px] text-fg-dim"
		>
			<div className="flex h-7 min-w-0 max-w-sm flex-1 basis-56 items-center rounded-lg bg-bg-input pr-1 focus-within:ring-1 focus-within:ring-info">
				<input
					ref={ref}
					type="text"
					aria-label="Find in terminal"
					placeholder="Find in terminal"
					autoFocus
					spellCheck={false}
					autoComplete="off"
					autoCapitalize="none"
					autoCorrect="off"
					className="h-7 min-w-0 flex-1 bg-transparent px-2 text-fg outline-none"
					value={query.query}
					onChange={(event) => change({ ...query, query: event.target.value })}
					onKeyDown={(event) => {
						if (event.nativeEvent.isComposing) return;
						if (event.key === "Enter") {
							event.preventDefault();
							// Newer output is below: Enter goes back in time.
							step(event.shiftKey ? 1 : -1);
						}
					}}
				/>
				<FindButtons
					value={query}
					onChange={(options) => change({ ...query, ...options })}
				/>
			</div>
			<div className="flex items-center gap-1">
				<span role="status" className="min-w-14 truncate text-center text-xs">
					{invalid
						? "Invalid"
						: query.query &&
							`${matches.current} of ${count}${matches.more ? "+" : ""}`}
				</span>
				<button
					type="button"
					className="toolbar-button"
					disabled={!count}
					aria-label="Previous match"
					onMouseDown={(event) => event.preventDefault()}
					onClick={() => step(-1)}
				>
					<ChevronUp size={16} />
				</button>
				<button
					type="button"
					className="toolbar-button"
					disabled={!count}
					aria-label="Next match"
					onMouseDown={(event) => event.preventDefault()}
					onClick={() => step(1)}
				>
					<ChevronDown size={16} />
				</button>
				<button
					type="button"
					className="toolbar-button"
					aria-label="Close find"
					onClick={close}
				>
					<X size={16} />
				</button>
			</div>
		</div>
	);
}
