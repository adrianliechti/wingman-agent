// Package os in the agent calls the functions of Node's fs, process and path.
// These work on the shared files instead of a disk.

import { FileError } from "./files.js";

const constants = { O_WRONLY: 1, O_RDWR: 2, O_CREAT: 0o100, O_EXCL: 0o200, O_TRUNC: 0o1000, O_APPEND: 0o2000, O_DIRECTORY: 0o200000 };

const typeBits = { file: 0o100000, directory: 0o040000, link: 0o120000 };

function nodeStat({ type, number, mode, mtime, ctime, links, size }) {
	return {
		dev: 1, ino: number, mode: typeBits[type] | mode, nlink: links, uid: 1000, gid: 1000, rdev: 0,
		size, blksize: 4096, blocks: Math.ceil(size / 512),
		atimeMs: mtime, mtimeMs: mtime, ctimeMs: ctime,
		isDirectory: () => type === "directory",
	};
}

// log receives what the program writes to its standard output and error.
export function createGoHost(files, { cwd, log }) {
	const open = new Map();
	let nextDescriptor = 3;
	const absolute = (path) => (path.startsWith("/") || path === "" ? path : `${cwd}/${path}`);
	const handle = (descriptor, operation) => {
		const file = open.get(descriptor);
		if (!file) {
			throw new FileError("EBADF", operation);
		}
		return file;
	};
	const decoders = new Map([1, 2].map((descriptor) => [descriptor, new TextDecoder()]));
	const print = (descriptor, bytes) => {
		log(decoders.get(descriptor).decode(bytes, { stream: true }));
		return bytes.length;
	};

	const operations = {
		open(path, flags, mode) {
			const access = flags & 3;
			const file = files.open(absolute(path), {
				write: access === constants.O_WRONLY || access === constants.O_RDWR,
				create: (flags & constants.O_CREAT) !== 0,
				exclusive: (flags & constants.O_EXCL) !== 0,
				truncate: (flags & constants.O_TRUNC) !== 0,
				append: (flags & constants.O_APPEND) !== 0,
				directory: (flags & constants.O_DIRECTORY) !== 0,
				mode,
			});
			open.set(nextDescriptor, file);
			return nextDescriptor++;
		},
		close(descriptor) {
			handle(descriptor, "close");
			open.delete(descriptor);
		},
		read: (descriptor, buffer, offset, length, position) => handle(descriptor, "read").read(buffer.subarray(offset, offset + length), position),
		write(descriptor, buffer, offset, length, position) {
			const bytes = buffer.subarray(offset, offset + length);
			return decoders.has(descriptor) ? print(descriptor, bytes) : handle(descriptor, "write").write(bytes, position);
		},
		fstat: (descriptor) => nodeStat(handle(descriptor, "fstat").stat()),
		fchmod: (descriptor, mode) => handle(descriptor, "fchmod").chmod(mode),
		ftruncate: (descriptor, size) => handle(descriptor, "ftruncate").truncate(size),
		fsync: (descriptor) => void handle(descriptor, "fsync"),
		stat: (path) => nodeStat(files.stat(absolute(path))),
		lstat: (path) => nodeStat(files.stat(absolute(path), false)),
		readdir: (path) => files.list(absolute(path)).map(({ name }) => name),
		readlink: (path) => files.readlink(absolute(path)),
		mkdir: (path, mode) => files.mkdir(absolute(path), mode),
		rmdir: (path) => files.rmdir(absolute(path)),
		unlink: (path) => files.unlink(absolute(path)),
		rename: (from, to) => files.rename(absolute(from), absolute(to)),
		link: (from, to) => files.link(absolute(from), absolute(to)),
		symlink: (target, path) => files.symlink(target, absolute(path)),
		chmod: (path, mode) => files.chmod(absolute(path), mode),
		utimes: (path, atime, mtime) => files.utimes(absolute(path), mtime * 1000),
		truncate: (path, size) => files.truncate(absolute(path), size),
		// There is one user, who owns every file.
		chown: (path) => void files.stat(absolute(path)),
		lchown: (path) => void files.stat(absolute(path), false),
		fchown: (descriptor) => void handle(descriptor, "fchown"),
	};

	const fs = { constants, writeSync: print };
	for (const [name, operation] of Object.entries(operations)) {
		fs[name] = (...args) => {
			const callback = args.pop();
			let result;
			try {
				result = operation(...args);
			} catch (error) {
				callback(error.code ? error : new FileError("EINVAL", name));
				return;
			}
			callback(null, result);
		};
	}

	const process = {
		pid: 1, ppid: 0,
		getuid: () => 1000, getgid: () => 1000, geteuid: () => 1000, getegid: () => 1000, getgroups: () => [1000],
		umask: () => 0o022,
		cwd: () => cwd,
		chdir(path) {
			const target = files.realpath(absolute(path));
			if (files.stat(target).type !== "directory") {
				throw new FileError("ENOTDIR", "chdir", path);
			}
			cwd = target;
		},
	};

	const path = {
		resolve(...parts) {
			const names = [];
			for (const name of absolute(parts.join("/")).split("/")) {
				if (name === "..") {
					names.pop();
				} else if (name !== "" && name !== ".") {
					names.push(name);
				}
			}
			return "/" + names.join("/");
		},
	};
	return { fs, process, path };
}
