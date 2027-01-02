// Builds the page, its worker and the agent into dist.

import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { build } from "esbuild";

const here = fileURLToPath(new URL(".", import.meta.url));
const dist = join(here, "dist");
mkdirSync(dist, { recursive: true });

await build({
	absWorkingDir: here,
	entryPoints: ["ui/page.js", "ui/worker.js"],
	outdir: dist,
	bundle: true,
	minify: true,
	format: "esm",
	target: "es2024",
	alias: { "node:zlib": "./ui/zlib.js" },
	logLevel: "warning",
});
for (const name of ["index.html", "style.css"]) {
	copyFileSync(join(here, "ui", name), join(dist, name));
}
const root = execFileSync("go", ["env", "GOROOT"], { cwd: here, encoding: "utf8" }).trim();
copyFileSync(join(root, "lib/wasm/wasm_exec.js"), join(dist, "wasm_exec.js"));
execFileSync("go", ["build", "-trimpath", "-ldflags=-s -w", "-o", join(dist, "agent.wasm"), "./agent"], {
	cwd: here,
	env: { ...process.env, GOOS: "js", GOARCH: "wasm" },
	stdio: "inherit",
});
