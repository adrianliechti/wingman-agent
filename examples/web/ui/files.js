// The filesystem that the agent and its shell share: a tree in memory with the
// semantics of a Unix filesystem. Everything here is synchronous, so a change
// by one side is complete before the other one looks.

const MAX_LINKS = 40;

const messages = {
	EBADF: "bad file descriptor",
	EBUSY: "resource busy or locked",
	EEXIST: "file already exists",
	EINVAL: "invalid argument",
	EISDIR: "illegal operation on a directory",
	ELOOP: "too many symbolic links encountered",
	ENOENT: "no such file or directory",
	ENOSYS: "function not implemented",
	ENOTDIR: "not a directory",
	ENOTEMPTY: "directory not empty",
	EPERM: "operation not permitted",
};

// Both sides read errors the way Node writes them.
export class FileError extends Error {
	constructor(code, operation, path) {
		super(`${code}: ${messages[code]}, ${operation}${path === undefined ? "" : ` '${path}'`}`);
		this.code = code;
	}
}

export class Files {
	#root;
	#nextNumber = 1;
	#listeners = new Set();

	constructor() {
		this.#root = this.#create("directory", 0o755);
		this.#root.links = 1;
	}

	// Calls listener after every change, until the returned function is called.
	onChange(listener) {
		this.#listeners.add(listener);
		return () => this.#listeners.delete(listener);
	}

	#changed(node) {
		if (node) {
			node.ctime = Date.now();
		}
		for (const listener of this.#listeners) {
			listener();
		}
	}

	#create(type, mode, more) {
		const now = Date.now();
		const node = { type, number: this.#nextNumber++, mode, mtime: now, ctime: now, links: 0, ...more };
		if (type === "directory") {
			node.entries = new Map();
		} else if (type === "file") {
			node.data = new Uint8Array(0);
			node.size = 0;
			node.version = 0;
		}
		return node;
	}

	#attach(directory, name, node) {
		directory.entries.set(name, node);
		directory.mtime = Date.now();
		node.links++;
		this.#changed(node);
	}

	#detach(directory, name) {
		const node = directory.entries.get(name);
		directory.entries.delete(name);
		directory.mtime = Date.now();
		node.links--;
		this.#changed(node);
	}

	// Finds the directory, the name and, if it exists, the node of a path.
	// Without follow, a link at the end of the path is the result itself.
	#find(path, operation, follow = true) {
		const fail = (code) => new FileError(code, operation, path);
		if (!path.startsWith("/")) {
			throw fail(path === "" ? "ENOENT" : "EINVAL");
		}
		if (path.includes("\0")) {
			throw fail("EINVAL");
		}
		const names = (text) => text.split("/").filter((name) => name !== "" && name !== ".").reverse();
		const mustBeDirectory = /\/\.?$/.test(path);
		const rest = names(path);
		let trail = [{ name: "", node: this.#root }];
		let links = 0;
		const location = (last) => "/" + [...trail.slice(1).map(({ name }) => name), ...last].join("/");
		while (rest.length > 0) {
			const name = rest.pop();
			const directory = trail.at(-1).node;
			if (directory.type !== "directory") {
				throw fail("ENOTDIR");
			}
			if (name === "..") {
				if (trail.length > 1) {
					trail.pop();
				}
				continue;
			}
			const node = directory.entries.get(name);
			if (!node) {
				if (rest.length > 0) {
					throw fail("ENOENT");
				}
				return { directory, name, node: undefined, path: location([name]), mustBeDirectory };
			}
			if (node.type === "link" && (rest.length > 0 || follow || mustBeDirectory)) {
				if (++links > MAX_LINKS) {
					throw fail("ELOOP");
				}
				if (node.target.startsWith("/")) {
					trail = [trail[0]];
				}
				rest.push(...names(node.target));
				continue;
			}
			trail.push({ name, node });
		}
		const { name, node } = trail.at(-1);
		if (mustBeDirectory && node.type !== "directory") {
			throw fail("ENOTDIR");
		}
		return { directory: trail.at(-2)?.node, name, node, path: location([]), mustBeDirectory };
	}

	#existing(path, operation, follow = true) {
		const found = this.#find(path, operation, follow);
		if (!found.node) {
			throw new FileError("ENOENT", operation, path);
		}
		return found;
	}

	#absent(path, operation) {
		const found = this.#find(path, operation, false);
		if (found.node) {
			throw new FileError("EEXIST", operation, path);
		}
		return found;
	}

	exists(path) {
		try {
			return this.#find(path, "access").node !== undefined;
		} catch {
			return false;
		}
	}

	stat(path, follow = true) {
		return describe(this.#existing(path, follow ? "stat" : "lstat", follow).node);
	}

	realpath(path) {
		return this.#existing(path, "realpath").path;
	}

	readlink(path) {
		const { node } = this.#existing(path, "readlink", false);
		if (node.type !== "link") {
			throw new FileError("EINVAL", "readlink", path);
		}
		return node.target;
	}

	// Returns the names and types of a directory's entries, sorted by name.
	list(path) {
		const { node } = this.#existing(path, "scandir");
		if (node.type !== "directory") {
			throw new FileError("ENOTDIR", "scandir", path);
		}
		return [...node.entries]
			.map(([name, { type, size }]) => ({ name, type, size }))
			.sort((a, b) => (a.name < b.name ? -1 : 1));
	}

	mkdir(path, mode = 0o755) {
		const { directory, name } = this.#absent(path, "mkdir");
		this.#attach(directory, name, this.#create("directory", mode & 0o7777));
	}

	mkdirAll(path, mode = 0o755) {
		let at = "";
		for (const name of path.split("/").filter(Boolean)) {
			at += "/" + name;
			const { node } = this.#find(at, "mkdir");
			if (!node) {
				this.mkdir(at, mode);
			} else if (node.type !== "directory") {
				throw new FileError("ENOTDIR", "mkdir", path);
			}
		}
	}

	symlink(target, path) {
		const { directory, name } = this.#absent(path, "symlink");
		this.#attach(directory, name, this.#create("link", 0o777, { target }));
	}

	link(existing, path) {
		const { node } = this.#existing(existing, "link", false);
		if (node.type === "directory") {
			throw new FileError("EPERM", "link", existing);
		}
		const { directory, name } = this.#absent(path, "link");
		this.#attach(directory, name, node);
	}

	unlink(path) {
		const { directory, name, node } = this.#existing(path, "unlink", false);
		if (node.type === "directory") {
			throw new FileError("EISDIR", "unlink", path);
		}
		this.#detach(directory, name);
	}

	rmdir(path) {
		const { directory, name, node } = this.#existing(path, "rmdir", false);
		if (node.type !== "directory") {
			throw new FileError("ENOTDIR", "rmdir", path);
		}
		if (!directory) {
			throw new FileError("EBUSY", "rmdir", path);
		}
		if (node.entries.size > 0) {
			throw new FileError("ENOTEMPTY", "rmdir", path);
		}
		this.#detach(directory, name);
	}

	removeAll(path) {
		const { directory, name, node } = this.#existing(path, "rm", false);
		if (!directory) {
			throw new FileError("EBUSY", "rm", path);
		}
		if (node.type === "directory") {
			for (const entry of [...node.entries.keys()]) {
				this.removeAll(`${path}/${entry}`);
			}
		}
		this.#detach(directory, name);
	}

	rename(from, to) {
		const source = this.#existing(from, "rename", false);
		const target = this.#find(to, "rename", false);
		const fail = (code) => new FileError(code, "rename", from);
		if (!source.directory || (target.node && !target.directory)) {
			throw fail("EBUSY");
		}
		if (source.node === target.node) {
			return;
		}
		if (source.node.type === "directory") {
			if (target.path.startsWith(source.path + "/")) {
				throw fail("EINVAL");
			}
			if (target.node && target.node.type !== "directory") {
				throw fail("ENOTDIR");
			}
			if (target.node?.entries.size > 0) {
				throw fail("ENOTEMPTY");
			}
		} else if (target.node?.type === "directory") {
			throw fail("EISDIR");
		} else if (target.mustBeDirectory) {
			throw fail("ENOTDIR");
		}
		if (target.node) {
			this.#detach(target.directory, target.name);
		}
		this.#detach(source.directory, source.name);
		this.#attach(target.directory, target.name, source.node);
	}

	chmod(path, mode) {
		const { node } = this.#existing(path, "chmod");
		node.mode = mode & 0o7777;
		this.#changed(node);
	}

	// Takes the modification time in milliseconds.
	utimes(path, mtime) {
		const { node } = this.#existing(path, "utimes");
		node.mtime = mtime;
		this.#changed(node);
	}

	truncate(path, size) {
		this.#resize(this.#file(path, "truncate"), size);
	}

	// What is written to this path from now on is dropped, as in /dev/null.
	discard(path) {
		this.#file(path, "open").discards = true;
	}

	#file(path, operation) {
		const { node } = this.#existing(path, operation);
		if (node.type === "directory") {
			throw new FileError("EISDIR", operation, path);
		}
		return node;
	}

	#resize(node, size) {
		if (node.discards) {
			return;
		}
		if (size > node.data.length) {
			const data = new Uint8Array(Math.max(size, node.data.length * 2));
			data.set(node.data.subarray(0, node.size));
			node.data = data;
		} else if (size < node.size) {
			node.data.fill(0, size, node.size);
		}
		node.size = size;
		node.version++;
		node.mtime = Date.now();
		this.#changed(node);
	}

	#store(node, bytes, position) {
		if (node.discards) {
			return;
		}
		if (bytes.length > 0) {
			this.#resize(node, Math.max(node.size, position + bytes.length));
			node.data.set(bytes, position);
		}
	}

	// Returns a copy of a file's content.
	readFile(path) {
		const node = this.#file(path, "open");
		return node.data.slice(0, node.size);
	}

	writeFile(path, bytes, { append = false, mode = 0o644 } = {}) {
		const file = this.open(path, { write: true, create: true, truncate: !append, append, mode });
		file.write(bytes);
	}

	open(path, { write = false, create = false, exclusive = false, truncate = false, append = false, directory = false, mode = 0o644 } = {}) {
		const found = this.#find(path, "open", !(create && exclusive));
		let { node } = found;
		if (node && create && exclusive) {
			throw new FileError("EEXIST", "open", path);
		}
		if (!node) {
			if (!create) {
				throw new FileError("ENOENT", "open", path);
			}
			if (found.mustBeDirectory) {
				throw new FileError("EISDIR", "open", path);
			}
			node = this.#create("file", mode & 0o7777);
			this.#attach(found.directory, found.name, node);
		}
		if (node.type === "directory" && (write || create)) {
			throw new FileError("EISDIR", "open", path);
		}
		if (directory && node.type !== "directory") {
			throw new FileError("ENOTDIR", "open", path);
		}
		if (truncate && node.size > 0) {
			this.#resize(node, 0);
		}
		// The handle keeps working on the node when its path is gone.
		let offset = 0;
		return {
			stat: () => describe(node),
			chmod: (value) => {
				node.mode = value & 0o7777;
				this.#changed(node);
			},
			truncate: (size) => {
				if (!write) {
					throw new FileError("EINVAL", "ftruncate");
				}
				this.#resize(node, size);
			},
			read: (buffer, position = null) => {
				if (node.type === "directory") {
					throw new FileError("EISDIR", "read");
				}
				const start = Math.min(position ?? offset, node.size);
				const bytes = node.data.subarray(start, Math.min(start + buffer.length, node.size));
				buffer.set(bytes);
				if (position === null) {
					offset = start + bytes.length;
				}
				return bytes.length;
			},
			write: (bytes, position = null) => {
				if (!write) {
					throw new FileError("EBADF", "write");
				}
				const start = append ? node.size : (position ?? offset);
				this.#store(node, bytes, start);
				if (position === null) {
					offset = start + bytes.length;
				}
				return bytes.length;
			},
		};
	}

	// Describes the trees below some paths in plain values, for a store to keep.
	// save is called with each file's number, version and content.
	export(paths, save) {
		const plain = (node) => {
			const { type, number, mode, mtime } = node;
			switch (type) {
				case "directory":
					return { type, mode, mtime, entries: [...node.entries].map(([name, entry]) => [name, plain(entry)]) };
				case "link":
					return { type, mode, mtime, target: node.target };
				default:
					save(number, node.version, () => node.data.slice(0, node.size));
					return { type, number, mode, mtime };
			}
		};
		return Object.fromEntries(paths.map((path) => [path, plain(this.#existing(path, "export").node)]));
	}

	// Puts back what export described. load returns a file's content by number.
	import(trees, load) {
		// Files keep their number, and a file with two paths remains one file.
		const highest = ({ number = 0, entries = [] }) => Math.max(number, ...entries.map(([, entry]) => highest(entry)));
		this.#nextNumber = Math.max(this.#nextNumber, ...Object.values(trees).map((tree) => highest(tree) + 1));
		const known = new Map();
		const restore = ({ type, number, mode, mtime, target, entries = [] }) => {
			if (known.has(number)) {
				return known.get(number);
			}
			const node = this.#create(type, mode, { target });
			if (type === "file") {
				node.number = number;
				node.data = load(number);
				node.size = node.data.length;
				known.set(number, node);
			}
			for (const [name, entry] of entries) {
				this.#attach(node, name, restore(entry));
			}
			node.mtime = mtime;
			return node;
		};
		for (const [path, tree] of Object.entries(trees)) {
			this.mkdirAll(path.slice(0, path.lastIndexOf("/")));
			const { directory, name } = this.#absent(path, "import");
			this.#attach(directory, name, restore(tree));
		}
	}
}

function describe({ type, number, mode, mtime, ctime, links, size, target }) {
	return { type, number, mode, mtime, ctime, links, size: size ?? target?.length ?? 0 };
}
