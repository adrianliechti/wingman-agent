// Keeps files in the browser's origin private file system. The manifest
// selects one of two content files per inode. A failed save leaves the
// previous manifest and every file it references usable.

const DELAY = 300;
const dataName = (number, alternate) => (alternate ? `${number}-b` : String(number));

async function read(directory, name) {
	const handle = await directory.getFileHandle(name);
	return new Uint8Array(await (await handle.getFile()).arrayBuffer());
}

async function write(directory, name, content) {
	// OPFS replaces the file on close.
	const handle = await directory.getFileHandle(name, { create: true });
	const stream = await handle.createWritable();
	try {
		await stream.write(content);
		await stream.close();
	} catch (error) {
		await stream.abort?.().catch(() => {});
		throw error;
	}
}

export async function openStore(files, paths, { root, onError = () => {} }) {
	const data = await root.getDirectoryHandle("data", { create: true });
	let manifest = {};
	try {
		const bytes = await read(root, "tree.json");
		// Creating the manifest handle can leave an empty file before the
		// first successful write.
		if (bytes.length > 0) {
			manifest = JSON.parse(new TextDecoder().decode(bytes));
		}
	} catch (error) {
		if (error.name !== "NotFoundError") {
			throw error;
		}
	}

	// Older stores have only the trees and use the numbered data file.
	let alternate = new Set(manifest.alternate);
	let saved = new Map();
	const names = new Set();
	const contents = new Map();
	for await (const name of data.keys()) {
		names.add(name);
		const number = Number(name.replace(/-b$/, ""));
		if (name === dataName(number, alternate.has(number))) {
			contents.set(number, await read(data, name));
		}
	}
	files.import(manifest.trees ?? manifest, (number) => {
		const content = contents.get(number);
		if (!content) {
			throw new Error(`Missing stored content for file ${number}`);
		}
		saved.set(number, 0);
		return content;
	});
	contents.clear();

	async function save() {
		const changed = [];
		const versions = new Map();
		const next = new Set();
		const present = new Set();
		const trees = files.export(paths, (number, version, content) => {
			if (versions.has(number)) {
				return; // Another hard link to this file.
			}
			const modified = version !== saved.get(number);
			const useAlternate = modified && saved.has(number) ? !alternate.has(number) : alternate.has(number);
			const name = dataName(number, useAlternate);
			if (useAlternate) {
				next.add(number);
			}
			if (modified) {
				changed.push([name, content()]);
			}
			versions.set(number, version);
			present.add(name);
		});

		for (const [name, content] of changed) {
			await write(data, name, content);
			names.add(name);
		}
		await write(root, "tree.json", JSON.stringify({ trees, alternate: [...next] }));
		saved = versions;
		alternate = next;
		for (const name of names) {
			if (!present.has(name)) {
				await data.removeEntry(name);
				names.delete(name);
			}
		}
	}

	let timer;
	let dirty = false;
	let running;
	async function flush() {
		clearTimeout(timer);
		timer = undefined;
		// Share one write at a time. Every caller rechecks for changes
		// after that write, including callers that cleared the save timer.
		while (running || dirty) {
			if (!running) {
				dirty = false;
				running = save()
					.catch((error) => {
						dirty = true;
						throw error;
					})
					.finally(() => (running = undefined));
			}
			await running;
		}
	}
	files.onChange(() => {
		dirty = true;
		timer ??= setTimeout(() => flush().catch(onError), DELAY);
	});
	return { flush };
}
