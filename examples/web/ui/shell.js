// Runs commands with just-bash, a Bash in JavaScript, on the shared files.

import { Bash, getCommandNames } from "just-bash/browser";
import { FileError } from "./files.js";

const utf8 = new TextEncoder();

function toBytes(content, options) {
	if (content instanceof Uint8Array) {
		return content;
	}
	switch (typeof options === "string" ? options : options?.encoding) {
		case "binary":
		case "latin1":
		case "ascii":
			return latin1Bytes(content);
		case "base64":
			return latin1Bytes(atob(content));
		case "hex":
			return Uint8Array.from(content.match(/../g) ?? [], (pair) => parseInt(pair, 16));
		default:
			return utf8.encode(content);
	}
}

const latin1Bytes = (text) => Uint8Array.from(text, (character) => character.charCodeAt(0));

function latin1(bytes) {
	let text = "";
	for (let i = 0; i < bytes.length; i += 0x8000) {
		text += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
	}
	return text;
}

function fromBytes(bytes, options) {
	switch (typeof options === "string" ? options : options?.encoding) {
		case "binary":
		case "latin1":
		case "ascii":
			return latin1(bytes);
		case "base64":
			return btoa(latin1(bytes));
		case "hex":
			return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
		default:
			return new TextDecoder().decode(bytes);
	}
}

function resolve(base, path) {
	const names = [];
	for (const name of (path.startsWith("/") ? path : `${base}/${path}`).split("/")) {
		if (name === "..") {
			names.pop();
		} else if (name !== "" && name !== ".") {
			names.push(name);
		}
	}
	return "/" + names.join("/");
}

const types = ({ type }) => ({ isFile: type === "file", isDirectory: type === "directory", isSymbolicLink: type === "link" });

// The filesystem interface of just-bash.
class ShellFiles {
	constructor(files) {
		this.files = files;
	}

	#stat(path, follow) {
		const stat = this.files.stat(path, follow);
		return { ...types(stat), mode: stat.mode, size: stat.size, mtime: new Date(stat.mtime), dev: 1, ino: stat.number };
	}

	// The shell sets up /bin, /dev and /proc with these.
	mkdirSync(path, { recursive = false } = {}) {
		if (recursive) {
			this.files.mkdirAll(path);
		} else {
			this.files.mkdir(path);
		}
	}
	writeFileSync(path, content, options) {
		this.files.writeFile(path, toBytes(content, options));
	}

	async readFile(path, options) {
		return fromBytes(this.files.readFile(path), options);
	}
	async readFileBytes(path) {
		return latin1(this.files.readFile(path));
	}
	async readFileBuffer(path) {
		return this.files.readFile(path);
	}
	async writeFile(path, content, options) {
		this.files.writeFile(path, toBytes(content, options));
	}
	async appendFile(path, content, options) {
		this.files.writeFile(path, toBytes(content, options), { append: true });
	}
	async exists(path) {
		return this.files.exists(path);
	}
	async stat(path) {
		return this.#stat(path, true);
	}
	async lstat(path) {
		return this.#stat(path, false);
	}
	async mkdir(path, options) {
		this.mkdirSync(path, options);
	}
	async createExclusive(path, { mode, directory = false }) {
		if (directory) {
			this.files.mkdir(path, mode);
		} else {
			this.files.open(path, { write: true, create: true, exclusive: true, mode });
		}
	}
	async readdir(path) {
		return this.files.list(path).map(({ name }) => name);
	}
	async readdirWithFileTypes(path) {
		return this.files.list(path).map((entry) => ({ name: entry.name, ...types(entry) }));
	}
	async rm(path, { recursive = false, force = false } = {}) {
		let stat;
		try {
			stat = this.files.stat(path, false);
		} catch (error) {
			if (force && error.code === "ENOENT") {
				return;
			}
			throw error;
		}
		if (stat.type !== "directory") {
			this.files.unlink(path);
		} else if (recursive) {
			this.files.removeAll(path);
		} else {
			this.files.rmdir(path);
		}
	}
	async cp(from, to, { recursive = false } = {}) {
		const { type, mode } = this.files.stat(from);
		if (type !== "directory") {
			this.files.writeFile(to, this.files.readFile(from), { mode });
			return;
		}
		if (!recursive) {
			throw new FileError("EISDIR", "cp", from);
		}
		if (resolve("/", to).startsWith(resolve("/", from) + "/")) {
			throw new FileError("EINVAL", "cp", to);
		}
		this.files.mkdirAll(to, mode);
		for (const { name, type } of this.files.list(from)) {
			if (type === "link") {
				await this.rm(`${to}/${name}`, { force: true });
				this.files.symlink(this.files.readlink(`${from}/${name}`), `${to}/${name}`);
			} else {
				await this.cp(`${from}/${name}`, `${to}/${name}`, { recursive });
			}
		}
	}
	async mv(from, to) {
		this.files.rename(from, to);
	}
	async chmod(path, mode) {
		this.files.chmod(path, mode);
	}
	async symlink(target, path) {
		this.files.symlink(target, path);
	}
	async link(existing, path) {
		this.files.link(existing, path);
	}
	async readlink(path) {
		return this.files.readlink(path);
	}
	async realpath(path) {
		return this.files.realpath(path);
	}
	async utimes(path, atime, mtime) {
		this.files.utimes(path, mtime.getTime());
	}
	resolvePath(base, path) {
		return resolve(base, path);
	}
	// Patterns are then matched through readdir.
	getAllPaths() {
		return [];
	}
}

// commands are more programs, made with defineCommand of just-bash.
export function createShell(files, { home, cwd, commands = [] }) {
	const names = [...new Set([...getCommandNames(), "curl", ...commands.map(({ name }) => name)])].sort();
	const bash = new Bash({
		fs: new ShellFiles(files),
		cwd,
		env: { HOME: home, USER: "user", LANG: "C.UTF-8", TERM: "dumb" },
		customCommands: commands,
		// curl reaches what the browser lets a page reach: sites that allow it.
		network: { dangerouslyAllowFullInternetAccess: true },
		// This guards other code in the same realm by replacing globals, which
		// would break the agent while a command runs.
		defenseInDepth: false,
	});
	files.discard("/dev/null");
	return {
		description:
			"bash, simulated in the browser on a virtual filesystem. It starts no programs, so there are no git, compilers, " +
			"language runtimes, package managers or background processes, and output arrives when a command ends. " +
			`Besides shell builtins it has only: ${names.join(" ")}`,
		async run(command, { dir, env, input, signal }) {
			const result = await bash.exec(command, { cwd: dir, env: { ...env, PWD: dir }, stdin: input, signal, rawScript: true });
			const binary = result.stdoutKind === "bytes" || result.stdoutEncoding === "binary";
			return { stdout: toBytes(result.stdout, binary ? "latin1" : "utf8"), stderr: utf8.encode(result.stderr), exitCode: result.exitCode };
		},
	};
}
