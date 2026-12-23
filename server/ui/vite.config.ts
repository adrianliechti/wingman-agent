import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// Every route the workspace server serves outside the UI bundle.
export function proxyToServer(target: string) {
	const routes = ["/api", "/ahp", "/lsp", "/content", "/preview"];
	return Object.fromEntries(
		routes.map((route) => [route, { target, ws: true }]),
	);
}

export default defineConfig({
	plugins: [react({ compiler: true }), tailwindcss()],
	resolve: {
		alias: {
			// Monaco 0.58 also ships a vendored DOMPurify that npm overrides can't update.
			// Keep a separate instance because Monaco clears all hooks after each use.
			"./dompurify/dompurify.js":
				fileURLToPath(import.meta.resolve("dompurify")) + "?monaco",
		},
	},
	build: {
		outDir: "../static",
		emptyOutDir: true,
		rolldownOptions: {
			output: {
				// Keep checked-in assets stable; Vite handles chunk splitting.
				entryFileNames: "assets/[name].js",
				chunkFileNames: ({ facadeModuleId }) => {
					// Mermaid's lazy diagram and layout packages share generic entry names.
					const plugin = facadeModuleId?.match(/\/@mermaid-js\/([^/]+)\//)?.[1];
					return plugin
						? `assets/mermaid/${plugin}-[name].js`
						: "assets/[name].js";
				},
				assetFileNames: "assets/[name].[ext]",
			},
		},
	},
	worker: {
		rolldownOptions: {
			output: {
				entryFileNames: "assets/workers/[name].js",
				chunkFileNames: "assets/workers/[name].js",
			},
		},
	},
	server: {
		proxy: proxyToServer("http://localhost:4242"),
	},
});
