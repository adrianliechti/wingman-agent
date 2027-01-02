import assert from "node:assert/strict";
import test from "node:test";
import { Files } from "../ui/files.js";
import { createGoHost } from "../ui/gofs.js";
import { createShell } from "../ui/shell.js";
import { openStore } from "../ui/store.js";

const text = (bytes) => new TextDecoder().decode(bytes);
const bytes = (string) => new TextEncoder().encode(string);
const code = (code) => (error) => error.code === code;

function workspace() {
	const files = new Files();
	files.mkdirAll("/workspace/src");
	files.writeFile("/workspace/src/a.txt", bytes("one\ntwo\n"));
	return files;
}

test("paths resolve like on Unix", () => {
	const files = workspace();
	files.symlink("src", "/workspace/link");
	files.symlink("loop", "/workspace/loop");
	assert.equal(files.realpath("/workspace/link/../src/./a.txt"), "/workspace/src/a.txt");
	assert.equal(text(files.readFile("/workspace/link/a.txt")), "one\ntwo\n");
	assert.equal(files.stat("/workspace/link", false).type, "link");
	assert.equal(files.stat("/workspace/link/", false).type, "directory");
	assert.equal(files.realpath("/../.."), "/");
	assert.throws(() => files.stat("/workspace/src/a.txt/"), code("ENOTDIR"));
	assert.throws(() => files.stat("/workspace/src/a.txt/b"), code("ENOTDIR"));
	assert.throws(() => files.stat("/workspace/loop"), code("ELOOP"));
	assert.throws(() => files.stat("/workspace/nothing/here"), code("ENOENT"));
	assert.throws(() => files.stat(""), code("ENOENT"));
});

test("renames replace what they may and nothing else", () => {
	const files = workspace();
	files.mkdirAll("/workspace/empty");
	files.writeFile("/workspace/b.txt", bytes("b"));
	assert.throws(() => files.rename("/workspace/src", "/workspace/src/in"), code("EINVAL"));
	assert.throws(() => files.rename("/workspace/empty", "/workspace/src"), code("ENOTEMPTY"));
	assert.throws(() => files.rename("/workspace/empty", "/workspace/b.txt"), code("ENOTDIR"));
	assert.throws(() => files.rename("/workspace/b.txt", "/workspace/empty"), code("EISDIR"));
	files.rename("/workspace/b.txt", "/workspace/src/a.txt");
	assert.equal(text(files.readFile("/workspace/src/a.txt")), "b");
	files.rename("/workspace/src", "/workspace/empty");
	assert.deepEqual(files.list("/workspace").map(({ name }) => name), ["empty"]);
});

test("handles outlive their path and share hard links", () => {
	const files = workspace();
	files.link("/workspace/src/a.txt", "/workspace/b.txt");
	assert.equal(files.stat("/workspace/b.txt").links, 2);
	const file = files.open("/workspace/b.txt", { write: true, append: true });
	files.removeAll("/workspace/src");
	file.write(bytes("three\n"));
	assert.equal(text(files.readFile("/workspace/b.txt")), "one\ntwo\nthree\n");
	files.unlink("/workspace/b.txt");
	assert.equal(file.stat().links, 0);
	const buffer = new Uint8Array(3);
	assert.equal(file.read(buffer, 4), 3);
	assert.equal(text(buffer), "two");
});

test("a file that grows again has no old content", () => {
	const files = workspace();
	files.truncate("/workspace/src/a.txt", 1);
	files.truncate("/workspace/src/a.txt", 4);
	assert.deepEqual([...files.readFile("/workspace/src/a.txt")], [111, 0, 0, 0]);
});

test("the agent sees Node's results and errors", async () => {
	const files = workspace();
	let output = "";
	const { fs, process, path } = createGoHost(files, { cwd: "/workspace", log: (text) => (output += text) });
	const call = (name, ...args) => new Promise((resolve, reject) => fs[name](...args, (error, result) => (error ? reject(error) : resolve(result))));

	const { O_RDWR, O_CREAT, O_EXCL } = fs.constants;
	const descriptor = await call("open", "src/new.txt", O_RDWR | O_CREAT | O_EXCL, 0o600);
	assert.equal(await call("write", descriptor, bytes("-hello-"), 1, 5, null), 5);
	const stat = await call("fstat", descriptor);
	assert.equal(stat.mode, 0o100600);
	assert.equal(stat.size, 5);
	await call("close", descriptor);
	await assert.rejects(call("read", descriptor, new Uint8Array(1), 0, 1, null), code("EBADF"));
	await assert.rejects(call("open", "src/new.txt", O_RDWR | O_CREAT | O_EXCL, 0o600), code("EEXIST"));
	await assert.rejects(call("rmdir", "/workspace/src"), code("ENOTEMPTY"));
	assert.deepEqual(await call("readdir", "src"), ["a.txt", "new.txt"]);
	process.chdir("src");
	assert.equal(process.cwd(), "/workspace/src");
	assert.equal(path.resolve("../x"), "/workspace/x");
	await call("write", 1, bytes("ok"), 0, 2, null);
	assert.equal(output, "ok");
});

test("commands work on the same files", async () => {
	const files = workspace();
	const shell = createShell(files, { home: "/home/user", cwd: "/workspace" });
	const run = async (command, signal) => {
		const { stdout, stderr, exitCode } = await shell.run(command, { dir: "/workspace", env: {}, signal });
		return [text(stdout), text(stderr), exitCode];
	};
	assert.deepEqual(await run("sed s/one/1/ src/a.txt > out.txt; cat out.txt"), ["1\ntwo\n", "", 0]);
	assert.equal(text(files.readFile("/workspace/out.txt")), "1\ntwo\n");
	assert.deepEqual(await run("cp -r src copy && mv copy moved && rm -r src && find . -type f | sort"), ["./moved/a.txt\n./out.txt\n", "", 0]);
	assert.deepEqual(await run("printf 'größe' | gzip | gunzip"), ["größe", "", 0]);
	assert.deepEqual((await run("printf '\\377\\001' | cat"))[0].length, 2);
	assert.deepEqual(await run("chmod +x out.txt; stat -c %a out.txt; ln -s out.txt l; readlink l"), ["755\nout.txt\n", "", 0]);
	assert.deepEqual(await run("echo gone > /dev/null; cat /dev/null; exit 3"), ["", "", 3]);
	assert.equal((await run("nothing-like-this"))[2], 127);
	assert.deepEqual(await run("export LEFT=1; cd /usr; pwd"), ["/usr\n", "", 0]);
	assert.deepEqual(await run("echo \"[$LEFT] $PWD\""), ["[] /workspace\n", "", 0]);

	const controller = new AbortController();
	const sleeping = run("sleep 30", controller.signal).catch(() => "stopped");
	controller.abort();
	await sleeping;
});

// The part of the origin private file system that the store uses.
class Directory {
	entries = new Map();
	async getDirectoryHandle(name) {
		if (!this.entries.has(name)) {
			this.entries.set(name, new Directory());
		}
		return this.entries.get(name);
	}
	async getFileHandle(name, { create = false } = {}) {
		if (!create && !this.entries.has(name)) {
			throw new DOMException("no such file", "NotFoundError");
		}
		return {
			getFile: async () => new Blob([this.entries.get(name) ?? ""]),
			createWritable: async () => {
				let content;
				return { write: async (data) => (content = data), close: async () => void this.entries.set(name, content) };
			},
		};
	}
	async removeEntry(name) {
		this.entries.delete(name);
	}
	keys() {
		return this.entries.keys();
	}
}

test("files are there again after a reload", async () => {
	const root = new Directory();
	const files = workspace();
	files.mkdirAll("/home/user");
	const store = await openStore(files, ["/home/user", "/workspace"], { root });
	files.link("/workspace/src/a.txt", "/home/user/a.txt");
	files.symlink("src/a.txt", "/workspace/link");
	files.chmod("/workspace/src/a.txt", 0o700);
	files.writeFile("/workspace/old.txt", bytes("old"));
	files.mkdirAll("/tmp");
	files.writeFile("/tmp/later.txt", bytes("moved"));
	await store.flush();
	files.unlink("/workspace/old.txt");
	files.rename("/tmp/later.txt", "/workspace/later.txt");
	await store.flush();
	assert.equal((await root.getDirectoryHandle("data")).entries.size, 2);

	const again = new Files();
	const reopened = await openStore(again, ["/home/user", "/workspace"], { root });
	assert.deepEqual(again.list("/workspace").map(({ name }) => name), ["later.txt", "link", "src"]);
	assert.equal(text(again.readFile("/workspace/later.txt")), "moved");
	assert.equal(text(again.readFile("/workspace/link")), "one\ntwo\n");
	assert.equal(again.stat("/home/user/a.txt").links, 2);
	assert.equal(again.stat("/workspace/src/a.txt").mode, 0o700);
	assert.equal(again.stat("/workspace/src").mtime, files.stat("/workspace/src").mtime);
	again.writeFile("/workspace/new.txt", bytes("new"));
	await reopened.flush();
	const numbers = ["new.txt", "later.txt", "src/a.txt"].map((name) => again.stat(`/workspace/${name}`).number);
	assert.equal(new Set(numbers).size, 3);
});

test("a failed manifest write keeps the previous snapshot and can be retried", async () => {
	const root = new Directory();
	const files = workspace();
	const store = await openStore(files, ["/workspace"], { root });
	files.link("/workspace/src/a.txt", "/workspace/hard");
	await store.flush();
	const open = root.getFileHandle.bind(root);
	root.getFileHandle = async (name, options) => {
		if (name === "tree.json" && options?.create) {
			throw new Error("interrupted");
		}
		return open(name, options);
	};
	files.writeFile("/workspace/hard", bytes("new content"));
	files.rename("/workspace/src/a.txt", "/workspace/renamed");
	await assert.rejects(store.flush(), /interrupted/);

	const previous = new Files();
	await openStore(previous, ["/workspace"], { root });
	assert.equal(text(previous.readFile("/workspace/src/a.txt")), "one\ntwo\n");
	assert.equal(previous.exists("/workspace/renamed"), false);
	root.getFileHandle = open;
	await store.flush();

	const updated = new Files();
	await openStore(updated, ["/workspace"], { root });
	assert.equal(text(updated.readFile("/workspace/renamed")), "new content");
	assert.equal(updated.stat("/workspace/hard").links, 2);
	assert.equal((await root.getDirectoryHandle("data")).entries.size, 1);
});

test("overlapping flushes include changes made after an idle flush", async () => {
	const root = new Directory();
	const files = workspace();
	const store = await openStore(files, ["/workspace"], { root });
	const path = "/workspace/src/a.txt";
	const idle = store.flush();
	files.writeFile(path, bytes("first"));
	const first = store.flush();
	files.writeFile(path, bytes("second"));
	await Promise.all([idle, first, store.flush()]);
	const again = new Files();
	await openStore(again, ["/workspace"], { root });
	assert.equal(text(again.readFile(path)), "second");
});

test("restoring a missing data file reports an error", async () => {
	const root = new Directory();
	const files = workspace();
	const store = await openStore(files, ["/workspace"], { root });
	files.writeFile("/workspace/src/a.txt", bytes("important"));
	await store.flush();
	(await root.getDirectoryHandle("data")).entries.clear();
	await assert.rejects(openStore(new Files(), ["/workspace"], { root }), /Missing stored content/);
});

test("a previous unversioned manifest still opens", async () => {
	const root = new Directory();
	const data = await root.getDirectoryHandle("data");
	const files = workspace();
	const trees = files.export(["/workspace"], (number, _, content) => data.entries.set(String(number), content()));
	root.entries.set("tree.json", JSON.stringify(trees));
	const restored = new Files();
	await openStore(restored, ["/workspace"], { root });
	assert.equal(text(restored.readFile("/workspace/src/a.txt")), "one\ntwo\n");
});

test("a trailing link cannot redirect recursive removal or a rename", () => {
	const files = workspace();
	files.symlink("src", "/workspace/link");
	assert.throws(() => files.removeAll("/workspace/link/"), code("ENOTDIR"));
	assert.throws(() => files.removeAll("/workspace/link/."), code("EINVAL"));
	assert.throws(() => files.rename("/workspace/link/", "/workspace/other"), code("ENOTDIR"));
	assert.throws(() => files.rename("/workspace/src/..", "/other"), code("EINVAL"));
	assert.throws(() => files.symlink("", "/workspace/missing"), code("EINVAL"));
	assert.throws(() => files.symlink("a\0b", "/workspace/nul"), code("EINVAL"));
	assert.equal(text(files.readFile("/workspace/src/a.txt")), "one\ntwo\n");
});

test("invalid offsets and open flags cannot change the filesystem", async () => {
	const files = workspace();
	const path = "/workspace/src/a.txt";
	const file = files.open(path, { write: true });
	for (const value of [-1, 0.5, Infinity, NaN]) {
		assert.throws(() => file.truncate(value), code("EINVAL"));
		assert.throws(() => file.write(bytes("oops"), value), code("EINVAL"));
		assert.throws(() => file.read(new Uint8Array(1), value), code("EINVAL"));
	}
	assert.throws(() => file.truncate(2 ** 31), code("EFBIG"));
	assert.throws(() => files.open("/workspace/dir", { create: true, directory: true }), code("ENOENT"));
	assert.equal(files.exists("/workspace/dir"), false);
	assert.equal(text(files.readFile(path)), "one\ntwo\n");
	const host = createGoHost(files, { cwd: "/workspace" });
	assert.equal(host.path.resolve(), "/workspace");
	assert.equal(host.path.resolve("a", "/b", "c/../d"), "/b/d");
	const { fs } = host;
	const descriptor = await new Promise((resolve, reject) => fs.open(path, fs.constants.O_WRONLY, 0, (err, fd) => (err ? reject(err) : resolve(fd))));
	fs.read(descriptor, new Uint8Array(1), 0, 1, null, (err) => assert.equal(err.code, "EBADF"));
});

test("a recursive copy cannot enter its source through a symlink", { timeout: 3000 }, async () => {
	const files = workspace();
	files.symlink("src", "/workspace/link");
	const shell = createShell(files, { home: "/home/user", cwd: "/workspace" });
	const { exitCode } = await shell.run("cp -r src link/child", { dir: "/workspace", env: {} });
	assert.notEqual(exitCode, 0);
	assert.equal(files.exists("/workspace/src/child"), false);
});
