import type { ContentEncoding } from "@microsoft/agent-host-protocol";
import { normalizeLanguage } from "@tanstack/highlight";

import { fetchJSON, fetchOK } from "../api/http.ts";
import type { FileContent, FileEntry } from "../types/protocol.ts";
import {
	binaryPreviewKind,
	isDelimited,
	textPreviewKind,
} from "../utils/filePreview.ts";
import type { AHPConnection } from "./ahpConnection.ts";

const rootChannel = "ahp-root://";
const excludedDirs = new Set([
	".git",
	".hg",
	".svn",
	"node_modules",
	"__pycache__",
	".venv",
	"vendor",
	"dist",
	"build",
	"target",
	".next",
	".cache",
]);
const excludedFiles = new Set([".ds_store", "thumbs.db"]);
export const hiddenFile = (name: string) =>
	excludedFiles.has(name.toLowerCase());

export function resourceErrorCode(error: unknown): number | undefined {
	return typeof error === "object" && error !== null && "code" in error
		? Number(error.code)
		: undefined;
}
export async function contentRevision(text: string): Promise<string> {
	const bytes = new TextEncoder().encode(text);
	const hash = await crypto.subtle.digest("SHA-256", bytes);
	return Array.from(new Uint8Array(hash), (x) =>
		x.toString(16).padStart(2, "0"),
	).join("");
}
export async function readFileRange(
	path: string,
	start: number,
	end: number,
	signal?: AbortSignal,
) {
	if (end <= start) return "";
	const response = await fetchOK("/content?" + new URLSearchParams({ path }), {
		headers: { Range: `bytes=${start}-${end - 1}` },
		signal,
	});
	if (response.status !== 206) {
		await response.body?.cancel();
		throw new Error("The host did not return a file range.");
	}
	return response.text();
}

export class FileClient {
	readonly ahp: AHPConnection;

	readonly documentExtensions?: string[];

	constructor(ahp: AHPConnection, documentExtensions?: string[]) {
		this.documentExtensions = documentExtensions;
		this.ahp = ahp;
	}
	async uri(path: string, directory?: string) {
		await this.ahp.ready();
		return this.resolve(path, directory);
	}
	private resolve(path: string, directory = this.ahp.directory) {
		if (
			path.startsWith("/") ||
			path.split(/[\\/]/).includes("..") ||
			path.includes("\\")
		)
			throw new Error("Invalid workspace path");
		const root = directory.replace(/\/$/, "");
		return path && path !== "."
			? `${root}/${path.split("/").map(encodeURIComponent).join("/")}`
			: root;
	}
	async absolutePath(path: string) {
		await this.ahp.ready();
		return this.localPath(path);
	}
	/** The absolute path on the host, once the connection has been ready. */
	localPath(path: string) {
		const url = new URL(this.resolve(path));
		const decoded = decodeURIComponent(url.pathname);
		return /^\/[A-Za-z]:\//.test(decoded) ? decoded.slice(1) : decoded;
	}
	async list(
		path: string,
		signal?: AbortSignal,
		directory?: string,
	): Promise<FileEntry[]> {
		signal?.throwIfAborted();
		const result = await this.ahp.request("resourceList", {
			channel: rootChannel,
			uri: await this.uri(path, directory),
		});
		signal?.throwIfAborted();
		return result.entries
			.filter(
				(entry) =>
					!hiddenFile(entry.name) &&
					!(entry.type === "directory" && excludedDirs.has(entry.name)),
			)
			.map((entry) => ({
				name: entry.name,
				path: path && path !== "." ? `${path}/${entry.name}` : entry.name,
				is_dir: entry.type === "directory",
			}));
	}
	async read(
		path: string,
		signal?: AbortSignal,
		previous?: FileContent,
		directory?: string,
		tablePreview = false,
	): Promise<FileContent> {
		signal?.throwIfAborted();
		const uri = await this.uri(path, directory);
		const metadata = await this.ahp.request("resourceResolve", {
			channel: rootChannel,
			uri,
		});
		signal?.throwIfAborted();
		if (metadata.type !== "file") throw new Error("Resource is not a file");
		if (directory && (metadata.size ?? 0) > 8 * 1024 * 1024)
			throw new Error("Session previews are limited to 8 MB.");
		const revision = metadata.etag ?? `${metadata.mtime}:${metadata.size}`;
		if (
			previous?.path === path &&
			previous.revision === revision &&
			(metadata.etag || metadata.mtime)
		)
			return previous;
		const mime = metadata.contentType ?? "application/octet-stream";
		const preview = binaryPreviewKind(path, mime, this.documentExtensions);
		const kind = textPreviewKind(path);
		if (
			!directory &&
			(kind === "jsonl" || isDelimited(kind)) &&
			metadata.size &&
			metadata.size > (tablePreview ? 1024 * 1024 : 16 * 1024 * 1024)
		) {
			const content = await readFileRange(
				path,
				0,
				tablePreview ? 96 * 1024 : 512 * 1024,
				signal,
			);
			return {
				path,
				content,
				partial: true,
				size: metadata.size,
				revision,
				mime,
			};
		}
		if (
			!directory &&
			(preview ||
				(metadata.size ?? 0) > 16 * 1024 * 1024 ||
				/^(image\/(?!svg)|audio\/|video\/|application\/(pdf|octet-stream))/.test(
					mime,
				))
		)
			return {
				path,
				binary: true,
				mime,
				size: metadata.size ?? 0,
				revision,
			};
		const result = await this.ahp.request("resourceRead", {
			channel: rootChannel,
			uri,
		});
		signal?.throwIfAborted();
		if (result.encoding === "base64") {
			const size =
				Math.floor((result.data.length * 3) / 4) -
				(result.data.endsWith("==") ? 2 : result.data.endsWith("=") ? 1 : 0);
			if (directory && size > 8 * 1024 * 1024)
				throw new Error("Session previews are limited to 8 MB.");
			return {
				path,
				binary: true,
				mime: result.contentType,
				...(directory
					? { blob: decodeBinary(result.data, result.contentType) }
					: {}),
				size,
				revision,
			};
		}
		if (preview && directory) {
			const blob = new Blob([result.data], { type: mime });
			return { path, binary: true, mime, blob, size: blob.size, revision };
		}
		return textFile(path, result.data);
	}
	async revision(path: string, signal?: AbortSignal): Promise<string> {
		signal?.throwIfAborted();
		const metadata = await this.ahp.request("resourceResolve", {
			channel: rootChannel,
			uri: await this.uri(path),
		});
		signal?.throwIfAborted();
		// Large assets have no etag. This revision is for change detection
		// only. Writes always use the revision of a successful text read.
		return metadata.etag ?? `${metadata.mtime}:${metadata.size}`;
	}
	async create(
		path: string,
		options: { content?: string; directory?: boolean } = {},
	) {
		const uri = await this.uri(path);
		if (options.directory) {
			await this.ahp.request("resourceMkdir", { channel: rootChannel, uri });
			return null;
		}
		await this.ahp.request("resourceWrite", {
			channel: rootChannel,
			uri,
			encoding: "utf-8" as ContentEncoding,
			data: options.content ?? "",
			createOnly: true,
		});
		return options.content === undefined
			? null
			: textFile(path, options.content);
	}
	async write(input: {
		path: string;
		content: string;
		revision?: string;
		force?: boolean;
	}) {
		if (!input.force && !input.revision)
			throw new Error("File revision is required");
		await this.ahp.request("resourceWrite", {
			channel: rootChannel,
			uri: await this.uri(input.path),
			data: input.content,
			encoding: "utf-8" as ContentEncoding,
			...(!input.force ? { ifMatch: input.revision } : {}),
		});
		// Wingman's standard resource etags are content hashes, also used by search
		// and edit review. Derive this from the bytes saved, never from a later stat
		// which could already describe a concurrent writer's version.
		return { revision: await contentRevision(input.content) };
	}
	async delete(path: string, revision?: string) {
		try {
			await this.ahp.request("resourceDelete", {
				channel: rootChannel,
				uri: await this.uri(path),
				recursive: revision === undefined,
				...(revision === undefined
					? {}
					: { _meta: { "wingman.ifMatch": revision } }),
			});
		} catch (error) {
			if (resourceErrorCode(error) !== -32008) throw error;
		}
	}
	async move(from: string, to: string) {
		await this.ahp.request("resourceMove", {
			channel: rootChannel,
			source: await this.uri(from),
			destination: await this.uri(to),
			failIfExists: true,
		});
	}
	async copy(from: string, to: string) {
		await this.ahp.request("resourceCopy", {
			channel: rootChannel,
			source: await this.uri(from),
			destination: await this.uri(to),
			failIfExists: true,
		});
	}
	async reveal(path: string) {
		await fetchOK("/api/workspace/reveal", {
			method: "POST",
			headers: { "Content-Type": "application/json" },
			body: JSON.stringify({ path }),
		});
	}
	search(
		query: string,
		signal?: AbortSignal,
	): Promise<{ path: string; name: string }[]> {
		return fetchJSON(`/api/workspace/files?${new URLSearchParams({ query })}`, {
			signal,
		});
	}
}

function decodeBinary(base64: string, type?: string) {
	const binary = atob(base64);
	const bytes = new Uint8Array(binary.length);
	for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
	// A blob URL has the app's origin. Never let a host create an executable
	// document there. In particular SVG is always previewed as image data.
	const safe =
		type &&
		/^(application\/pdf|image\/(?:png|jpeg|gif|webp|avif|bmp|x-icon)|(?:audio|video)\/[\w.+-]+)$/.test(
			type,
		);
	return new Blob([bytes], { type: safe ? type : "application/octet-stream" });
}
async function textFile(path: string, content: string): Promise<FileContent> {
	return {
		path,
		content,
		language: languageForPath(path),
		revision: await contentRevision(content),
		size: new TextEncoder().encode(content).byteLength,
	};
}

// The bundled highlighter knows most language names and extension aliases.
// Keep the public JS/TS names used by resource clients and fill in the gaps.
const extensions = new Map<string, string>();
for (const [lang, suffixes] of Object.entries({
	javascript: "js mjs cjs",
	typescript: "ts mts cts",
	python: "pyi pyw pyx",
	cpp: "hh hxx ipp tpp cu cuh",
	objectivec: "m",
	csharp: "csx",
	fsharp: "fsi",
	ruby: "rake gemspec ru",
	perl: "pm t",
	shell: "ksh fish bashrc bash_profile zshrc zprofile profile",
	powershell: "psm1 psd1",
	batch: "cmd",
	erlang: "hrl",
	haskell: "lhs",
	ocaml: "mli",
	clojure: "cljs cljc",
	groovy: "gradle",
	scala: "sbt",
	fortran: "f for f77",
	ada: "adb ads",
	glsl: "frag vert geom comp tesc tese",
	vhdl: "vhd",
	x86asm: "s",
	json: "ndjson ndjon jsonlines ipynb geojson topojson webmanifest har",
	xml: "xml svg xsl xslt xsd wsdl plist pom csproj props targets xaml",
	markdown: "mdx mdown mkd",
	mermaid: "mmd",
	ini: "conf editorconfig gitconfig",
	sql: "psql ddl dml hql",
	dockerfile: "containerfile",
	http: "rest",
	hcl: "tf tfvars hcl",
	zig: "zig",
})) {
	for (const suffix of suffixes.split(" ")) extensions.set(suffix, lang);
}

export function languageForPath(path: string): string {
	const name = path.split(/[\\/]/).at(-1)?.toLowerCase() ?? "";
	if (/^(dockerfile|containerfile)(\.|$)/.test(name)) return "dockerfile";
	if (/^\.env(\.|$)/.test(name)) return "env";
	if (/^(gnu|bsd)?makefile(\.|$)/.test(name)) return "makefile";
	if (/^(gemfile|rakefile|podfile|vagrantfile)$/.test(name)) return "ruby";
	if (name === "cmakelists.txt") return "cmake";
	if (name === "jenkinsfile") return "groovy";
	if (name === "nginx.conf") return "nginx";
	if (name === ".htaccess" || name === "httpd.conf") return "apache";
	if (name === "go.mod" || name === "go.work") return "go";
	const dot = name.lastIndexOf(".");
	if (dot < 0) return "plaintext";
	const ext = name.slice(dot + 1);
	return extensions.get(ext) ?? normalizeLanguage(ext);
}
