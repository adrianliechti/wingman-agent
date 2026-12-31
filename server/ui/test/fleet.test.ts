import assert from "node:assert/strict";
import test from "node:test";
import type { SessionSummary } from "@microsoft/agent-host-protocol";
import { SessionStatus } from "../src/state/ahpValues.ts";
import {
	activityStart,
	attentionQueue,
	contextChats,
	DEFAULT_SECTION,
	needsInputCount,
	fleetEvents,
	fleetSession,
	fleetSessions,
	fleetSettings,
	fleetState,
	FleetViewStore,
	groupFleet,
	searchChats,
	newestSessions,
	nextAttention,
	relativeTime,
	restoreFleetView,
	sectionPatch,
	sectionSessions,
	shownGroups,
	shownSessions,
	storeFleetView,
	DEFAULT_FLEET_VIEW,
	type FleetState,
} from "../src/state/fleet.ts";

const {
	Idle: IDLE,
	Error: ERROR,
	InProgress: IN_PROGRESS,
	InputNeeded: INPUT_NEEDED,
	IsRead: READ,
	IsArchived: ARCHIVED,
} = SessionStatus;
const now = new Date("2026-11-17T12:00:00Z");

function summary(
	id: string,
	status: number,
	modifiedAt = "2026-11-17T11:00:00Z",
	extra: Partial<SessionSummary> = {},
): SessionSummary {
	return {
		resource: `ahp-session:/${id}`,
		provider: "wingman",
		title: id,
		status,
		createdAt: modifiedAt,
		modifiedAt,
		defaultChat: `ahp-chat:/${id}`,
		...extra,
	} as SessionSummary;
}

test("status bits map to what a session does", () => {
	assert.equal(fleetState(IDLE | READ), "idle");
	assert.equal(fleetState(IN_PROGRESS), "working");
	assert.equal(fleetState(INPUT_NEEDED), "needs-input");
	assert.equal(fleetState(ERROR), "failed");
	assert.equal(fleetState(INPUT_NEEDED | ERROR), "needs-input");
});

test("a session row takes its default chat's flags and lists its forks", () => {
	const session = fleetSession(
		summary("one", IN_PROGRESS | READ, undefined, {
			activity: "Run command: go test",
			changes: { additions: 4, deletions: 1, files: 2 },
			chats: [
				{ resource: "ahp-chat:/one", title: "", status: IDLE },
				{ resource: "ahp-chat:/fork", title: "", status: INPUT_NEEDED },
				{ resource: "ahp-chat:/saved-fork", title: "Saved" },
			],
		}),
	);
	assert.equal(session.id, "ahp-chat:/one");
	// The default chat rests and is unread; a fork that waits speaks for the session.
	assert.equal(session.state, "idle");
	assert.equal(session.unread, true);
	assert.equal(session.sessionState, "needs-input");
	assert.equal(session.activity, "Run command: go test");
	assert.deepEqual(session.changes, { additions: 4, deletions: 1, files: 2 });
	assert.deepEqual(
		session.forks.map((fork) => [fork.id, fork.title, fork.state, fork.unread]),
		[
			["ahp-chat:/fork", "Fork of one", "needs-input", true],
			// A chat the host lists without status is not new.
			["ahp-chat:/saved-fork", "Saved", "idle", false],
		],
	);
	assert.equal(
		fleetSession(summary("plain", IDLE | READ)).unread,
		false,
		"without chat flags the session's are used",
	);
});

test("a running fork keeps its session working until it finishes", () => {
	const forkRunning = (status: number) =>
		fleetSession(
			summary("one", IDLE | READ, undefined, {
				chats: [
					{ resource: "ahp-chat:/one", title: "", status: IDLE | READ },
					{ resource: "ahp-chat:/fork", title: "", status },
				],
			}),
		);
	const running = forkRunning(IN_PROGRESS);
	assert.equal(running.state, "idle");
	assert.equal(running.sessionState, "working");
	assert.equal(needsInputCount([running]), 0);
	assert.deepEqual(attentionQueue([running]), []);

	const finished = forkRunning(IDLE);
	assert.deepEqual(attentionQueue([finished]), ["ahp-chat:/fork"]);
	assert.deepEqual(
		fleetEvents(new Map([[running.session, running.sessionState]]), [
			finished,
		]).map((event) => event.kind),
		["finished"],
	);
});

test("the list shows what needs the user, then what works, then the rest by day", () => {
	const sessions = [
		summary("old", IDLE | READ, "2026-11-01T10:00:00Z"),
		summary("waiting", INPUT_NEEDED | READ, "2026-11-17T09:00:00Z"),
		summary(
			"archived-waiting",
			INPUT_NEEDED | ARCHIVED,
			"2026-11-10T09:00:00Z",
		),
		summary("working", IN_PROGRESS, "2026-11-17T11:30:00Z"),
		summary("archived-working", IN_PROGRESS | ARCHIVED, "2026-11-17T09:00:00Z"),
		summary("archived", IDLE | READ | ARCHIVED, "2026-11-17T08:00:00Z"),
		summary("today", IDLE, "2026-11-17T10:00:00Z"),
		summary("yesterday", ERROR, "2026-11-16T10:00:00Z"),
	].map(fleetSession);
	const view = (archived = false) =>
		groupFleet(sessions, { archived, now }).map((group) => [
			group.label,
			group.sessions.map((session) => session.title),
		]);
	assert.deepEqual(view(), [
		["Needs you", ["waiting", "archived-waiting"]],
		["Working", ["working"]],
		["Today", ["today"]],
		["Yesterday", ["yesterday"]],
		["Older", ["old"]],
	]);
	assert.deepEqual(view(true), [
		["Today", ["archived-working", "archived"]],
		["This week", ["archived-waiting"]],
	]);
	assert.deepEqual(
		searchChats(sessions, "YESTER", String).recent.map(
			({ chat }) => chat.title,
		),
		["yesterday"],
	);
	assert.equal(needsInputCount(sessions), 2);
	const provider = fleetSession(
		summary("x", IDLE | READ, undefined, { provider: "codex" }),
	);
	assert.equal(
		searchChats([provider], "codex cli", () => "Codex CLI").recent.length,
		1,
	);
});

test("the sessions of several projects group by project, the window's first", () => {
	const project = (name: string) => ({
		uri: `file:///work/${name}`,
		displayName: name,
	});
	const sessions = [
		summary("api-new", IDLE | READ, "2026-11-17T11:00:00Z", {
			project: project("api"),
		}),
		summary("here-old", IDLE | READ, "2026-11-10T11:00:00Z", {
			project: project("here"),
		}),
		// The host may spell the window's directory without its links resolved.
		summary("here-linked", IDLE, "2026-11-17T10:00:00Z", {
			project: { uri: "file:///link/here", displayName: "here" },
		}),
		summary("web", IDLE | READ, "2026-11-16T11:00:00Z", {
			project: project("web"),
		}),
		summary("api-waits", INPUT_NEEDED, "2026-11-17T09:00:00Z", {
			project: project("api"),
		}),
	].map(fleetSession);
	const here = (session: (typeof sessions)[number]) =>
		["file:///work/here", "file:///link/here"].includes(
			session.project?.uri ?? "",
		);
	const groups = groupFleet(sessions, { here, now });
	assert.deepEqual(
		groups.map((group) => [
			group.label,
			group.project?.here,
			group.sessions.map((session) => session.title),
		]),
		[
			["Needs you", undefined, ["api-waits"]],
			["here", true, ["here-linked", "here-old"]],
			["api", false, ["api-new"]],
			["web", false, ["web"]],
		],
	);
	// A project's group is named by its URI, the window's own by the window's:
	// the same project is the same group in whichever window lists it.
	const ids = (ownProject?: string) =>
		groupFleet(sessions, { here, ownProject, now })
			.filter((group) => group.project)
			.map((group) => group.id);
	assert.deepEqual(ids("file:///work/here"), [
		"project:file:///work/here",
		"project:file:///work/api",
		"project:file:///work/web",
	]);
	// A window whose host names no project keeps the bare key for its own.
	assert.equal(ids()[0], "project:");
	// One project's sessions keep their days.
	assert.deepEqual(
		groupFleet(sessions.filter(here), { here, now }).map(
			(group) => group.label,
		),
		["Today", "This week"],
	);
});

test("projects with the same last activity sort naturally after the open project", () => {
	const sessions = ["app10", "recent", "app2", "work"].map((name) =>
		fleetSession(
			summary(name, IDLE | READ, name === "recent" ? now.toISOString() : "", {
				project: { uri: "file:///" + name, displayName: name },
			}),
		),
	);
	const groups = groupFleet(sessions, {
		here: (session) => session.title === "work",
		ownProject: "file:///work",
		now,
	});
	assert.deepEqual(
		groups.map((group) => group.label),
		["work", "recent", "app2", "app10"],
	);
});

test("grouping applies to history and archives and leaves live sessions first", () => {
	const project = { uri: "file:///work/main", displayName: "main" };
	const other = { uri: "file:///work/other", displayName: "other" };
	const list = [
		summary("older", IDLE, "2026-11-01T10:00:00Z", { project }),
		summary("second", IDLE, undefined, { project: other, provider: "codex" }),
		summary("first", IDLE, now.toISOString(), { project }),
		summary("busy", IN_PROGRESS),
		summary("pending", INPUT_NEEDED),
		summary("hidden", ARCHIVED, undefined, {
			project: other,
			provider: "codex",
		}),
	].map(fleetSession);
	const query = {
		now,
		here: (session: (typeof list)[number]) => session.project !== other,
		ownProject: project.uri,
		agentName: (id: string) => (id === "codex" ? "Codex CLI" : "Wingman"),
	};
	const groups = (groupBy: "date" | "folder" | "agent" | "none") =>
		groupFleet(list, { ...query, groupBy }).map((group) => [
			group.label,
			group.sessions.map((s) => s.title),
		]);
	const live = [
		["Needs you", ["pending"]],
		["Working", ["busy"]],
	];
	assert.deepEqual(groups("folder"), [
		...live,
		["main", ["first", "older"]],
		["other", ["second"]],
	]);
	assert.deepEqual(groups("date"), [
		...live,
		["Today", ["first", "second"]],
		["Older", ["older"]],
	]);
	assert.deepEqual(groups("agent"), [
		...live,
		["Wingman", ["first", "older"]],
		["Codex CLI", ["second"]],
	]);
	assert.deepEqual(groups("none"), [
		...live,
		["Sessions", ["first", "second", "older"]],
	]);
	const archived = groupFleet(list, {
		...query,
		groupBy: "agent",
		archived: true,
	});
	assert.equal(archived[0].id, "agent:codex");
	assert.deepEqual(
		archived.flatMap((g) => g.sessions.map((s) => s.title)),
		["hidden"],
	);
});

test("a section filters whole sessions including forks and sorts before paging", () => {
	const sessions = [
		summary("Task 10", IDLE | READ, now.toISOString(), {
			createdAt: "2026-10-01T10:00:00Z",
			chats: [
				{ resource: "ahp-chat:/Task 10", title: "", status: IDLE | READ },
				{
					resource: "ahp-chat:/fork",
					title: "Fork",
					status: IDLE,
					changes: { files: 1, additions: 2, deletions: 0 },
				},
			],
		}),
		summary("task 2", ERROR | READ, "2026-11-16T11:00:00Z"),
		summary("Another", IDLE, "2026-11-01T10:00:00Z"),
		summary("Undated", IDLE | READ, ""),
	].map(fleetSession);
	const group = { id: "sessions", label: "Sessions", sessions };
	const list = (patch: Partial<typeof DEFAULT_SECTION>) =>
		sectionSessions(group, { ...DEFAULT_SECTION, ...patch }, now);
	const titles = (patch: Partial<typeof DEFAULT_SECTION>) =>
		list(patch).sessions.map((s) => s.title);
	assert.equal(sectionSessions(group, undefined, now), group);
	assert.deepEqual(titles({ show: "unread" }), ["Task 10", "Another"]);
	assert.deepEqual(titles({ show: "changes" }), ["Task 10"]);
	assert.deepEqual(titles({ show: "failed" }), ["task 2"]);
	assert.deepEqual(titles({ activity: "week" }), ["Task 10", "task 2"]);
	assert.deepEqual(
		titles({ activity: "month", show: "unread", sortBy: "title" }),
		["Another", "Task 10"],
	);
	assert.deepEqual(titles({ sortBy: "created" }), [
		"task 2",
		"Another",
		"Task 10",
		"Undated",
	]);
	assert.deepEqual(titles({ sortBy: "title" }), [
		"Another",
		"task 2",
		"Task 10",
		"Undated",
	]);
	assert.deepEqual(
		shownSessions(list({ sortBy: "title" }), 1, "ahp-chat:/fork").map(
			(s) => s.title,
		),
		["Another", "Task 10"],
	);
	assert.deepEqual(list({ show: "failed", activity: "today" }), {
		...group,
		sessions: [],
	});
	assert.deepEqual(titles({}), ["Task 10", "task 2", "Another", "Undated"]);
});

test("last activity counts local calendar days across month boundaries", () => {
	const date = new Date(2026, 3, 1, 15, 30);
	assert.equal(activityStart("today", date), +new Date(2026, 3, 1));
	assert.equal(activityStart("week", date), +new Date(2026, 2, 26));
	assert.equal(activityStart("month", date), +new Date(2026, 2, 3));
});

test("a list derives its sessions once, and an unchanged summary keeps its session", () => {
	const one = summary("one", IDLE | READ, "2026-11-17T09:00:00Z");
	const two = summary("two", IN_PROGRESS, "2026-11-17T10:00:00Z");
	const list = [one, two];
	const sessions = fleetSessions(list);
	assert.equal(fleetSessions(list), sessions);
	assert.equal(newestSessions(sessions), newestSessions(sessions));
	assert.deepEqual(
		newestSessions(sessions).map((session) => session.title),
		["two", "one"],
	);
	assert.deepEqual(
		sessions.map((session) => session.title),
		["one", "two"],
		"the list keeps the host's order",
	);
	// The host replaces the summary of a session that changes.
	const next = fleetSessions([one, { ...two, status: INPUT_NEEDED }]);
	assert.equal(next[0], sessions[0]);
	assert.notEqual(next[1], sessions[1]);
	assert.equal(needsInputCount(next), 1);
	assert.equal(needsInputCount(sessions), 0);
	// A session without a date sorts last.
	assert.deepEqual(
		newestSessions(
			[summary("undated", IDLE, ""), summary("dated", IDLE)].map(fleetSession),
		).map((session) => session.title),
		["dated", "undated"],
	);
});

test("next visits waiting chats, then unseen ones, and wraps around", () => {
	const sessions = [
		summary("seen", IDLE | READ, "2026-11-17T11:50:00Z"),
		summary("unseen", IDLE, "2026-11-17T11:40:00Z"),
		summary("failed", ERROR, "2026-11-17T11:30:00Z"),
		summary("working", IN_PROGRESS, "2026-11-17T11:59:00Z"),
		summary("archived", IDLE | ARCHIVED, "2026-11-17T11:58:00Z"),
		summary("fork-waits", INPUT_NEEDED | READ, "2026-11-17T11:00:00Z", {
			chats: [
				{ resource: "ahp-chat:/fork-waits", title: "", status: IDLE | READ },
				{ resource: "ahp-chat:/its-fork", title: "", status: INPUT_NEEDED },
			],
		}),
		summary("waits", INPUT_NEEDED, "2026-11-17T10:00:00Z"),
	].map(fleetSession);
	assert.deepEqual(attentionQueue(sessions), [
		"ahp-chat:/its-fork",
		"ahp-chat:/waits",
		"ahp-chat:/unseen",
		"ahp-chat:/failed",
	]);
	assert.equal(nextAttention(sessions, "ahp-chat:/seen"), "ahp-chat:/its-fork");
	assert.equal(nextAttention(sessions, "ahp-chat:/waits"), "ahp-chat:/unseen");
	assert.equal(
		nextAttention(sessions, "ahp-chat:/failed"),
		"ahp-chat:/its-fork",
	);
	assert.equal(
		nextAttention([fleetSession(summary("only", IDLE))], "ahp-chat:/only"),
		undefined,
		"the only chat that wants the user is already open",
	);
	assert.equal(nextAttention([], ""), undefined);
});

test("events report what began to wait, finished or failed", () => {
	const before = new Map<string, FleetState>([
		["ahp-session:/a", "working"],
		["ahp-session:/b", "working"],
		["ahp-session:/c", "idle"],
		["ahp-session:/d", "needs-input"],
		["ahp-session:/e", "idle"],
	]);
	const sessions = [
		summary("a", IDLE),
		summary("b", ERROR),
		summary("c", INPUT_NEEDED),
		summary("d", IN_PROGRESS),
		summary("e", IN_PROGRESS),
		summary("new", INPUT_NEEDED),
	].map(fleetSession);
	assert.deepEqual(
		fleetEvents(before, sessions).map((event) => [
			event.session.title,
			event.kind,
		]),
		[
			["a", "finished"],
			["b", "failed"],
			["c", "needs-input"],
		],
	);
});

test("relative times stay short", () => {
	assert.equal(relativeTime("2026-11-17T11:59:40Z", now), "now");
	assert.equal(relativeTime("2026-11-17T11:15:00Z", now), "45m");
	assert.equal(relativeTime("2026-11-17T03:00:00Z", now), "9h");
	assert.equal(relativeTime("2026-11-14T12:00:00Z", now), "3d");
	assert.equal(relativeTime("", now), "");
	assert.equal(relativeTime("not a date", now), "");
});

test("the list's view follows the window to another project", () => {
	const a = "file:///work/a";
	const b = "file:///work/b";
	const c = "file:///work/c";
	// In project a: its own group open as it starts, b opened, c closed again.
	const stored = storeFleetView(
		{
			...DEFAULT_FLEET_VIEW,
			archived: true,
			expanded: { [`project:${b}`]: true, [`project:${c}`]: false },
		},
		a,
	);
	// In project b the list is as the window left it, and a stays open.
	assert.deepEqual(restoreFleetView(stored), {
		...DEFAULT_FLEET_VIEW,
		archived: true,
		expanded: {
			[`project:${a}`]: true,
			[`project:${b}`]: true,
			[`project:${c}`]: false,
		},
	});
	// A group the user closed in its own window stays closed from elsewhere.
	const closed = storeFleetView(
		{ ...DEFAULT_FLEET_VIEW, expanded: { [`project:${a}`]: false } },
		a,
	);
	assert.deepEqual(restoreFleetView(closed).expanded, {
		[`project:${a}`]: false,
	});
});

test("old inline search fields are ignored and a damaged view starts afresh", () => {
	const stored = JSON.stringify({
		...DEFAULT_FLEET_VIEW,
		search: "deploy",
		searching: true,
	});
	assert.deepEqual(restoreFleetView(stored), DEFAULT_FLEET_VIEW);
	for (const damaged of [null, "", "{", "null", "7", '"text"'])
		assert.deepEqual(restoreFleetView(damaged), DEFAULT_FLEET_VIEW);
	assert.deepEqual(
		restoreFleetView(
			'{"filter":"bogus","provider":3,"expanded":{"project:file:///x":"yes"}}',
		),
		DEFAULT_FLEET_VIEW,
	);
});

test("session settings keep valid overrides and default missing or stale choices", () => {
	assert.deepEqual(fleetSettings(undefined), { groupBy: "auto", sections: {} });
	const id = "project:file:///work/a";
	assert.deepEqual(
		fleetSettings({
			groupBy: "folder",
			sections: {
				[id]: { sortBy: "title", activity: "week" },
				today: { sortBy: "constructor", activity: 2, show: "unread" },
				working: null,
				older: { ...DEFAULT_SECTION },
			},
		}),
		{
			groupBy: "folder",
			sections: {
				[id]: { sortBy: "title", activity: "week", show: "all" },
				today: { ...DEFAULT_SECTION, show: "unread" },
			},
		},
	);
	assert.equal(fleetSettings({ groupBy: "toString" }).groupBy, "auto");
});

test("section updates send only changed keys and clear defaults independently", () => {
	const id = "project:file:///work/a";
	assert.deepEqual(sectionPatch(id, { sortBy: "title" }), {
		sections: { [id]: { sortBy: "title" } },
	});
	assert.deepEqual(sectionPatch(id, { show: "all", activity: "all" }), {
		sections: { [id]: { show: null, activity: null } },
	});
	assert.deepEqual(sectionPatch(id, null), { sections: { [id]: null } });
});

test("the browser neither restores nor saves session list settings", () => {
	const transient = { ...DEFAULT_FLEET_VIEW, expanded: { drafts: false } };
	const legacy = {
		...transient,
		filter: "running",
		provider: "codex",
		groupBy: "folder",
		sections: { today: { ...DEFAULT_SECTION, sortBy: "title" } },
	};
	assert.deepEqual(restoreFleetView(JSON.stringify(legacy)), transient);
	assert.deepEqual(JSON.parse(storeFleetView(legacy)), transient);
	assert.deepEqual(JSON.parse(storeFleetView(legacy, "file:///a")), {
		...transient,
		expanded: { drafts: false, "project:file:///a": true },
	});
});

/** A window's storage, which the page that follows reads again. */
function windowStorage(works = true) {
	let stored: string | null = null;
	return {
		read: () => stored,
		write: (view: string) => {
			if (works) stored = view;
		},
	};
}

test("the view store shares one view and keeps it for the window's next page", () => {
	const a = "file:///work/a";
	const b = "file:///work/b";
	const storage = windowStorage();
	const store = new FleetViewStore(storage, a);
	assert.deepEqual(store.getSnapshot(), DEFAULT_FLEET_VIEW);
	let changes = 0;
	const release = store.subscribe(() => changes++);
	store.set({ archived: true });
	store.set({ expanded: { [`project:${b}`]: true } });
	assert.equal(changes, 2);
	assert.equal(store.getSnapshot().archived, true);
	assert.equal(store.getSnapshot(), store.getSnapshot());
	release();
	store.set({ archived: false });
	assert.equal(changes, 2);
	// The page of project b reads the view that the page of a left.
	assert.deepEqual(new FleetViewStore(storage, b).getSnapshot(), {
		...DEFAULT_FLEET_VIEW,
		expanded: { [`project:${a}`]: true, [`project:${b}`]: true },
	});
});

test("a window that leaves its project keeps it open in the list, with or without storage", () => {
	const a = "file:///work/a";
	const storage = windowStorage();
	// A list the user never touched is kept as the window moves on.
	new FleetViewStore(storage, a).keep();
	assert.deepEqual(new FleetViewStore(storage).getSnapshot().expanded, {
		[`project:${a}`]: true,
	});
	// A host that names no project has no group to record.
	const unnamed = windowStorage();
	new FleetViewStore(unnamed).keep();
	assert.deepEqual(
		new FleetViewStore(unnamed).getSnapshot(),
		DEFAULT_FLEET_VIEW,
	);
	// Where the browser keeps nothing the view still holds for the page.
	const none = windowStorage(false);
	const store = new FleetViewStore(none, a);
	store.set({ archived: true });
	assert.equal(store.getSnapshot().archived, true);
	assert.deepEqual(
		new FleetViewStore(none, a).getSnapshot(),
		DEFAULT_FLEET_VIEW,
	);
});

test("a group shows its latest sessions, and the one on screen wherever it stands", () => {
	const sessions = Array.from({ length: 12 }, (_, index) =>
		fleetSession(
			summary(`s${index}`, IDLE | READ, `2026-11-${17 - index}T10:00:00Z`),
		),
	);
	const [group] = groupFleet(sessions, { now });
	const titles = (current = "") =>
		shownSessions({ ...group, id: "older", sessions }, 3, current).map(
			(session) => session.title,
		);
	assert.deepEqual(titles(), ["s0", "s1", "s2"]);
	assert.deepEqual(titles("ahp-chat:/s1"), ["s0", "s1", "s2"]);
	assert.deepEqual(titles("ahp-chat:/s9"), ["s0", "s1", "s2", "s9"]);
	// Those that wait or work are all shown.
	assert.equal(
		shownSessions({ ...group, id: "working", sessions }, 3, "").length,
		12,
	);
	assert.equal(shownSessions({ ...group, sessions }, 20, "").length, 12);
});

test("the projects used last are listed, the others wait behind one line", () => {
	const project = (name: string) => ({
		uri: `file:///work/${name}`,
		displayName: name,
	});
	const sessions = ["here", "a", "b", "c", "d"].map((name, index) =>
		fleetSession(
			summary(name, IDLE | READ, `2026-11-${17 - index}T10:00:00Z`, {
				project: project(name),
			}),
		),
	);
	const waiting = fleetSession(
		summary("waiting", INPUT_NEEDED | READ, "2026-11-01T10:00:00Z", {
			project: project("d"),
		}),
	);
	const groups = groupFleet([...sessions, waiting], {
		here: (session) => session.project?.displayName === "here",
		ownProject: "file:///work/here",
		now,
	});
	const shown = shownGroups(groups, 2);
	assert.equal(shown.hidden, 2);
	assert.deepEqual(
		shown.groups.map((group) => group.label),
		["Needs you", "here", "a", "b"],
	);
	assert.deepEqual(shownGroups(groups, 4), { groups, hidden: 0 });
});

test("context offers the other chats, newest first, and archived ones on search", () => {
	const sessions = fleetSessions([
		summary("Old login bug", READ, "2026-11-01T11:00:00Z"),
		summary("Current", READ),
		summary("Login redesign", READ, "2026-11-10T11:00:00Z", {
			chats: [
				{ resource: "ahp-chat:/Login redesign", title: "Login redesign" },
				{ resource: "ahp-chat:/fork", title: "Try the login again" },
			] as SessionSummary["chats"],
		}),
		summary("Archived login", READ | ARCHIVED, "2026-11-15T11:00:00Z"),
	]);
	const titles = (query: string, limit = 10) =>
		contextChats(sessions, "ahp-chat:/Current", query, limit).map(
			(chat) => chat.title,
		);
	assert.deepEqual(titles(""), [
		"Login redesign",
		"Try the login again",
		"Old login bug",
	]);
	assert.deepEqual(titles("", 1), ["Login redesign"]);
	assert.deepEqual(titles("LOGIN again"), ["Try the login again"]);
	assert.deepEqual(titles("archived"), ["Archived login"]);
	assert.equal(
		contextChats(sessions, undefined, "redesign", 1)[0]?.id,
		"ahp-chat:/Login redesign",
	);
});

test("private session folders share one sidebar group but open their own directory", () => {
	const privateChat = (id: string) =>
		fleetSession(
			summary(id, IDLE, undefined, {
				project: { uri: "file:///chats/" + id, displayName: "Session files" },
				_meta: { "wingman.sessionFolder": true },
			}),
		);
	const entries = [privateChat("one"), privateChat("two")];
	const query = { here: () => false, now };
	const grouped = groupFleet(entries, query);
	assert.deepEqual(
		grouped.map((g) => g.label),
		["Today"],
	);
	const project = fleetSession(
		summary("other", IDLE, undefined, {
			project: { uri: "file:///other", displayName: "Project" },
		}),
	);
	const mixed = groupFleet([...entries, project], query);
	assert.equal(mixed.length, 2);
	const sessions = mixed.find((g) => g.id === "session-folders")!;
	assert.ok(!sessions.project);
	assert.deepEqual(sessions.sessions.map((s) => s.project?.uri).sort(), [
		"file:///chats/one",
		"file:///chats/two",
	]);
});

test("pins keep the most urgent section and never duplicate a session", () => {
	const sessions = fleetSessions([
		summary("busy", IN_PROGRESS),
		summary("asked", INPUT_NEEDED),
		summary("saved", IDLE),
		summary("old", IDLE | ARCHIVED),
		summary("other", IDLE),
	]);
	const pinned = new Set(sessions.slice(0, 4).map((s) => s.session));
	const groups = (archived: boolean) =>
		groupFleet(sessions, { pinned, archived, groupBy: "none" }).map((group) => [
			group.id,
			group.sessions.map((s) => s.title),
		]);
	assert.deepEqual(groups(false), [
		["needs-input", ["asked"]],
		["working", ["busy"]],
		["pinned", ["saved"]],
		["sessions", ["other"]],
	]);
	assert.deepEqual(groups(true), [["sessions", ["old"]]]);
});
