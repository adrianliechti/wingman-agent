import type {
	SessionInputRequest,
	SessionState,
} from "@microsoft/agent-host-protocol";
import {
	useEffect,
	useMemo,
	useRef,
	useState,
	useSyncExternalStore,
} from "react";
import { useSettings } from "./useSettings.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { isDraft } from "../state/sessionStore.ts";
import {
	needsInputCount,
	fleetEvents,
	fleetSessions,
	fleetSettings,
	sectionPatch,
	type FleetSettings,
	type SectionView,
	type FleetEvent,
	type FleetSession,
	type FleetState,
} from "../state/fleet.ts";
import { readStored, writeStored } from "../utils/storage.ts";

/** The window's archive view and expanded sections. */
export function useFleetView() {
	const store = workspaceClient().fleetView;
	const view = useSyncExternalStore(store.subscribe, store.getSnapshot);
	return [view, store.set] as const;
}

export function useFleetSettings() {
	const { value, save, isPending } = useSettings("sessions", fleetSettings);
	return {
		...value,
		isPending,
		setGroupBy: (groupBy: FleetSettings["groupBy"]) =>
			save({ groupBy: groupBy === "auto" ? null : groupBy }),
		setSection: (id: string, changes: Partial<SectionView> | null) =>
			save(sectionPatch(id, changes)),
	};
}
export type SessionListSettings = ReturnType<typeof useFleetSettings>;

/** CLI agents expose their sessions once the host starts them. */
export function useListAgents(
	backend: string,
	agents: { id: string }[],
	provider?: string,
	preview = false,
) {
	const { catalog } = workspaceClient();
	const ids = provider || agents.map((agent) => agent.id).join("\n");
	useEffect(() => {
		function include() {
			for (const id of new Set([backend, ...ids.split("\n")]))
				if (id) void catalog.include(id).catch(() => {});
		}
		if (!preview) return include();
		// Render cached sessions immediately. Passing over the trigger on
		// the way to another control should not launch the installed CLIs.
		const timer = window.setTimeout(include, 400);
		return () => window.clearTimeout(timer);
	}, [catalog, backend, ids, preview]);
}

/** The host's sessions as the session list shows them. */
export function useFleet() {
	const catalog = workspaceClient().catalog;
	const state = useSyncExternalStore(catalog.subscribe, catalog.getSnapshot);
	// Derived once per list, for every place that shows it.
	const sessions = fleetSessions(state.sessions);
	return {
		sessions,
		loaded: state.loaded,
		error: state.error,
		starting: state.starting,
	};
}

/** The listed sessions as they are now, for what looks one up when it runs. */
export function currentFleet(): readonly FleetSession[] {
	return fleetSessions(workspaceClient().catalog.getSnapshot().sessions);
}

/** Keep the title in sync with the list even when the list is collapsed. */
export function useSessionTitle(id?: string) {
	const catalog = workspaceClient().catalog;
	return useSyncExternalStore(catalog.subscribe, () => {
		if (!id) return;
		for (const session of currentFleet()) {
			if (session.id === id) return session.title;
			const fork = session.forks.find((chat) => chat.id === id);
			if (fork) return fork.title;
		}
	});
}

/** How many sessions wait for the user. Its caller renders again when the
 * number changes, not with every session that does. */
export function useNeedsInputCount(): number {
	const catalog = workspaceClient().catalog;
	return useSyncExternalStore(catalog.subscribe, () =>
		needsInputCount(fleetSessions(catalog.getSnapshot().sessions)),
	);
}

/** Whether a session belongs to the window's project, whichever way the host spells it. */
export function useHere(): (session: FleetSession) => boolean {
	const { directory, project } = workspaceClient().scope;
	return useMemo(() => {
		const uris = new Set([directory, project].filter(Boolean));
		// A host that names no directory shows one project.
		return (session: FleetSession) =>
			!uris.size || !session.project || uris.has(session.project.uri);
	}, [directory, project]);
}

const NO_REQUESTS: readonly SessionInputRequest[] = [];

/** The requests a session waits on. */
export function useSessionInputNeeded(session: string) {
	const client = workspaceClient();
	const [requests, setRequests] = useState({
		session: "",
		items: NO_REQUESTS,
	});
	useEffect(
		() =>
			client.ahp.watch(
				session,
				(update) =>
					setRequests({
						session,
						items: (update.state as SessionState).inputNeeded ?? NO_REQUESTS,
					}),
				() => setRequests({ session, items: NO_REQUESTS }),
			),
		[client, session],
	);
	return requests.session === session ? requests.items : NO_REQUESTS;
}

export function useNow(interval = 60_000) {
	const [now, setNow] = useState(() => new Date());
	useEffect(() => {
		const timer = setInterval(() => setNow(new Date()), interval);
		return () => clearInterval(timer);
	}, [interval]);
	return now;
}

function subscribeVisibility(listener: () => void) {
	document.addEventListener("visibilitychange", listener);
	window.addEventListener("focus", listener);
	window.addEventListener("blur", listener);
	return () => {
		document.removeEventListener("visibilitychange", listener);
		window.removeEventListener("focus", listener);
		window.removeEventListener("blur", listener);
	};
}
const visible = () => document.visibilityState === "visible";

/** Chats the user marked unread; they stay unread while they remain on screen. */
const keptUnread = new Set<string>();
export function keepUnread(chat: string) {
	keptUnread.add(chat);
}

/** Marks the chats on screen read, again whenever the host reports new activity in them. */
export function useMarkShownRead(
	shown: readonly string[],
	sessions: readonly FleetSession[],
) {
	const client = workspaceClient();
	const onScreen = useSyncExternalStore(subscribeVisibility, visible);
	const unread = shown.filter(
		(key) =>
			!isDraft(key) &&
			sessions.some(
				(session) =>
					(session.id === key && session.unread) ||
					session.forks.some((fork) => fork.id === key && fork.unread),
			),
	);
	const visibleKeys = shown.join("\n");
	const pending = unread.join("\n");
	const requested = useRef(new Set<string>());
	const previousShown = useRef<string[]>([]);
	useEffect(() => {
		// Leaving a chat ends the user's wish to keep it unread.
		const showing = visibleKeys.split("\n");
		for (const key of keptUnread)
			if (!showing.includes(key) || !previousShown.current.includes(key))
				keptUnread.delete(key);
		previousShown.current = showing;
	}, [visibleKeys]);
	useEffect(() => {
		if (!onScreen) return;
		const keys = pending ? pending.split("\n") : [];
		// A key read meanwhile can be requested again once it is new again.
		for (const key of requested.current)
			if (!keys.includes(key)) requested.current.delete(key);
		for (const key of keys) {
			if (requested.current.has(key) || keptUnread.has(key)) continue;
			requested.current.add(key);
			void client.markRead(key, true).catch(() => {
				requested.current.delete(key);
			});
		}
	}, [client, onScreen, pending]);
}

const appTitle = typeof document === "undefined" ? "" : document.title;
/** The page title names the window's project and counts the sessions that wait for the user. */
export function useTitleCount(count: number, project?: string) {
	useEffect(() => {
		const title = project ? `${project} – ${appTitle}` : appTitle;
		document.title = count > 0 ? `(${count}) ${title}` : title;
	}, [count, project]);
}

const NOTIFICATIONS = "wingman.notifications";
/** System notifications work in browsers; the desktop app's web view exposes
 * the API but never grants it, and has no settings to allow it in. */
function notificationsSupported() {
	return (
		typeof window !== "undefined" && "Notification" in window && !window.shell
	);
}
const notificationsWanted = () => readStored("local", NOTIFICATIONS) === "on";
function subscribeNotifications(listener: () => void) {
	window.addEventListener("storage", listener);
	window.addEventListener("wingman:notifications", listener);
	return () => {
		window.removeEventListener("storage", listener);
		window.removeEventListener("wingman:notifications", listener);
	};
}
const notificationsOn = () =>
	notificationsSupported() &&
	Notification.permission === "granted" &&
	notificationsWanted();

/** Whether system notifications are on, and a switch that asks for permission. */
export function useNotificationSetting() {
	const enabled = useSyncExternalStore(subscribeNotifications, notificationsOn);
	const set = async (on: boolean) => {
		if (on && Notification.permission !== "granted") {
			const permission = await Notification.requestPermission();
			if (permission !== "granted") return false;
		}
		if (!writeStored("local", NOTIFICATIONS, on ? "on" : null)) return false;
		window.dispatchEvent(new Event("wingman:notifications"));
		return true;
	};
	return { supported: notificationsSupported(), enabled, set };
}

const EVENT_TITLES: Record<FleetEvent["kind"], string> = {
	"needs-input": "Needs your input",
	finished: "Finished",
	failed: "Failed",
};

/** Tells the user through the system, while the page is not in front, when a
 * session waits for them, finishes or fails. */
export function useFleetNotifications(
	sessions: readonly FleetSession[],
	loaded: boolean,
	open: (id: string) => void,
) {
	const previous = useRef<Map<string, FleetState> | null>(null);
	const openRef = useRef(open);
	useEffect(() => {
		openRef.current = open;
	});
	useEffect(() => {
		if (!loaded) return;
		const before = previous.current;
		previous.current = new Map(
			sessions.map((session) => [session.session, session.sessionState]),
		);
		if (!before || !notificationsOn()) return;
		if (document.visibilityState === "visible" && document.hasFocus()) return;
		for (const event of fleetEvents(before, sessions)) {
			const { session } = event;
			const body =
				event.kind === "needs-input" && session.activity
					? `${session.title}\n${session.activity}`
					: session.title;
			try {
				const notification = new Notification(EVENT_TITLES[event.kind], {
					body,
					tag: session.session,
				});
				notification.onclick = () => {
					window.focus();
					const chats = [session, ...session.forks];
					const target = chats.find((chat) =>
						event.kind === "needs-input"
							? chat.state === "needs-input"
							: event.kind === "failed"
								? chat.state === "failed"
								: chat.unread,
					);
					openRef.current(target?.id ?? session.id);
					notification.close();
				};
			} catch {
				// Some embedded browsers expose the API but refuse to show notifications.
			}
		}
	}, [sessions, loaded]);
}
