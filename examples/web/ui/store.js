// Keeps files in the origin private file system (OPFS) of the browser, so they
// are there again after a reload. "tree.json" holds names, modes and links;
// each file's content is in "data", under the file's number.

const DELAY = 300;

export async function openStore(files, paths, { root, onError = () => {} } = {}) {
	root ??= await (await navigator.storage.getDirectory()).getDirectoryHandle("wingman", { create: true });
	const data = await root.getDirectoryHandle("data", { create: true });
	const saved = new Map(); // The version of each file that is in "data".

	const read = async (directory, name) => new Uint8Array(await (await (await directory.getFileHandle(name)).getFile()).arrayBuffer());
	const write = async (directory, name, content) => {
		// The browser replaces the file when the stream is closed, not earlier.
		const stream = await (await directory.getFileHandle(name, { create: true })).createWritable();
		await stream.write(content);
		await stream.close();
	};

	let trees = {};
	try {
		trees = JSON.parse(new TextDecoder().decode(await read(root, "tree.json")));
	} catch (error) {
		if (error.name !== "NotFoundError") {
			throw error;
		}
	}
	const contents = new Map();
	for await (const name of data.keys()) {
		contents.set(Number(name), await read(data, name));
		saved.set(Number(name), 0);
	}
	files.import(trees, (number) => contents.get(number) ?? new Uint8Array(0));
	contents.clear();

	async function save() {
		const changed = [];
		const present = new Set();
		const trees = files.export(paths, (number, version, content) => {
			if (!present.has(number) && saved.get(number) !== version) {
				changed.push([number, version, content()]);
			}
			present.add(number);
		});
		// The trees go last, so they never name content that is not there.
		for (const [number, version, content] of changed) {
			await write(data, String(number), content);
			saved.set(number, version);
		}
		await write(root, "tree.json", JSON.stringify(trees));
		for (const number of [...saved.keys()]) {
			if (!present.has(number)) {
				await data.removeEntry(String(number));
				saved.delete(number);
			}
		}
	}

	let timer;
	let dirty = false;
	let running;
	const flush = () => {
		clearTimeout(timer);
		timer = undefined;
		running ??= (async () => {
			while (dirty) {
				dirty = false;
				await save();
			}
		})()
			.catch(onError)
			.finally(() => (running = undefined));
		return running;
	};
	files.onChange(() => {
		dirty = true;
		timer ??= setTimeout(flush, DELAY);
	});
	return { flush };
}
