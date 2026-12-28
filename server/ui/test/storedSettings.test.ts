import assert from "node:assert/strict";
import test from "node:test";

test("settings survive bad data and follow other windows", async () => {
	const stored = new Map<string, string>([
		["wingman.fileView", '{"tabSize":3,"wordWrap":false}'],
		["wingman.chat", "null"],
	]);
	const target = new EventTarget();
	Object.assign(globalThis, {
		window: target,
		localStorage: {
			getItem: (key: string) => stored.get(key) ?? null,
			setItem: (key: string, value: string) => stored.set(key, value),
			removeItem: (key: string) => stored.delete(key),
		},
	});
	const { createStoredSettings, savedFields } =
		await import("../src/utils/storedSettings.ts");
	const store = createStoredSettings("wingman.fileView", (saved) => ({
		tabSize: 4,
		...savedFields(saved),
	}));
	const other = createStoredSettings("wingman.chat", (saved) => ({
		size: 15,
		...savedFields(saved),
	}));
	assert.deepEqual(other.get(), { size: 15 });

	// Another window saves; a change here must build on it.
	stored.set("wingman.fileView", '{"tabSize":8,"wordWrap":true}');
	target.dispatchEvent(
		Object.assign(new Event("storage"), { key: "wingman.fileView" }),
	);
	store.set({ ...store.get(), tabSize: 2 });
	assert.deepEqual(JSON.parse(stored.get("wingman.fileView")!), {
		tabSize: 2,
		wordWrap: true,
	});

	stored.set("wingman.fileView", "{broken");
	target.dispatchEvent(Object.assign(new Event("storage"), { key: null }));
	assert.deepEqual(store.get(), { tabSize: 4 });
});
