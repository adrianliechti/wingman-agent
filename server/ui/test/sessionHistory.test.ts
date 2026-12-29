import assert from "node:assert/strict";
import test from "node:test";
import { draftSession, type SessionTarget } from "../src/mainLayout.ts";
import { SessionHistory } from "../src/state/sessionHistory.ts";

function chat(id: string): SessionTarget {
	return { type: "chat", id, label: id, sessionId: id };
}

test("a draft becoming a chat keeps its place, even when the reply arrives late", () => {
	const history = new SessionHistory();
	const draft = draftSession("wingman", "draft");
	history.visit("here", draft, true);
	history.visit("here", chat("another"), false);
	history.attach("here", draft, "created");
	const { back } = history.getSnapshot();
	assert.equal(back?.session.sessionId, "created");
	history.moveTo(back!);
	history.visit("here", chat("created"), false);
	assert.equal(history.getSnapshot().back, undefined);
	assert.equal(history.getSnapshot().forward?.session.sessionId, "another");
});

test("back to a migrated chat keeps the next session in reach", () => {
	const history = new SessionHistory();
	history.visit("here", chat("old"), false);
	history.visit("here", chat("current"), false);
	history.moveTo(history.getSnapshot().back!, "resolved");
	history.visit("here", chat("resolved"), false);
	assert.equal(history.getSnapshot().back, undefined);
	assert.equal(history.getSnapshot().forward?.session.id, "current");
});

test("deleted chats and missing projects leave no duplicate or unreachable steps", () => {
	const history = new SessionHistory();
	history.visit("other", chat("a"), false);
	for (const id of ["a", "gone", "a", "b"])
		history.visit("here", chat(id), false);
	history.visit("missing", chat("c"), false);
	history.visit("here", chat("d"), false);
	history.forget("missing");
	history.forget("here", ["gone"]);
	for (const id of ["b", "a"]) {
		const { back } = history.getSnapshot();
		assert.equal(back?.session.id, id);
		history.moveTo(back!);
		history.visit("here", chat(id), false);
	}
	assert.equal(history.getSnapshot().back?.project, "other");
	history.forget("here", ["b"]);
	assert.equal(history.getSnapshot().forward?.session.id, "d");
});

test("an unsent composer belongs to its project and window", () => {
	const history = new SessionHistory();
	const draft = draftSession("wingman", "draft");
	history.visit("here", draft, true);
	history.visit("elsewhere", chat("another"), false);
	history.moveTo(history.getSnapshot().back!);
	assert.equal(history.draftFor("here"), draft);
	assert.equal(history.draftFor("elsewhere"), undefined);
	assert.equal(new SessionHistory().draftFor("here"), undefined);
});
