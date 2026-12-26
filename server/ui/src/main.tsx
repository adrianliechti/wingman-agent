import type * as monaco from "monaco-editor";
import {
	setWorkspaceClient,
	workspaceClient,
	WorkspaceClient,
	type ChangeProject,
	fetchWorkspace,
	projectHref,
	windowProject,
} from "./state/workspaceClient.ts";
import { WorkspaceProvider } from "./state/WorkspaceProvider.tsx";
import {
	loadComposerDrafts,
	type ComposerDrafts,
} from "./state/composerDrafts.ts";
import { closeDocumentModels } from "./state/documentModels.ts";
import type { WorkspaceInfo } from "./api/workspace.ts";
import { QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import "./devicon-slim.css";
import "./index.css";
import App from "./App.tsx";
import { createServerQueryClient, queryKeys } from "./api/query.ts";
import { APIError } from "./api/http.ts";
import { openSessionFolder } from "./api/workspaces.ts";
import { writeStored } from "./utils/storage.ts";
import { AppCrashed, ProjectUnavailable } from "./AppCrashed.tsx";
import { ErrorBoundary } from "./components/ErrorBoundary.tsx";
import { ToastProvider } from "./components/ui/Feedback.tsx";

// monaco-editor declares MonacoEnvironment inside its own module, so the name
// never reaches the global scope we assign it on.
declare global {
	interface Window {
		MonacoEnvironment?: monaco.Environment;
		shell?: Readonly<{
			platform: "macos" | "windows";
			titleBar: Readonly<{
				overlay: boolean;
				height: number;
				insets: Readonly<{ left: number; right: number }>;
				maximized: boolean;
			}>;
		}>;
	}
}

async function openWindowWorkspace() {
	if (window.shell) {
		// Additional windows keep their native browser renderer across folder changes.
		const id = new URLSearchParams(location.search).get("window");
		if (id) writeStored("session", "wingman.window", id);
		if (location.pathname === "/" && !windowProject()) {
			const path = await openSessionFolder();
			// Reloading this window should reopen the same chat.
			history.replaceState(null, "", projectHref(path));
		}
	}
	return fetchWorkspace();
}

const root = createRoot(document.getElementById("root")!);
let queries: ReturnType<typeof createServerQueryClient> | undefined;

function showWorkspace(
	scope: WorkspaceInfo,
	client: WorkspaceClient,
	drafts: ComposerDrafts,
) {
	const previous = setWorkspaceClient(client);
	const oldQueries = queries;
	if (previous) {
		client.fleetView.inherit(previous.fleetView);
		closeDocumentModels();
	}
	const queryClient = createServerQueryClient();
	queries = queryClient;
	queryClient.setQueryData(queryKeys.workspace, scope);
	// Install the new scope and its already subscribed chat in one commit.
	// Editor, terminal and query state belong to one project only.
	flushSync(() => {
		root.render(
			<StrictMode>
				<QueryClientProvider key={client.ahp.clientId} client={queryClient}>
					<ErrorBoundary
						fallback={(error, _reset, errorInfo) => (
							<AppCrashed error={error} errorInfo={errorInfo} />
						)}
					>
						<ToastProvider>
							<WorkspaceProvider composerDrafts={drafts}>
								<App changeProject={changeProject} />
							</WorkspaceProvider>
						</ToastProvider>
					</ErrorBoundary>
				</QueryClientProvider>
			</StrictMode>,
		);
	});
	previous?.stop();
	oldQueries?.clear();
}

// A project's socket pins that project on the host. Establish the next one
// before releasing the current one, without navigating away from the page.
const changeProject: ChangeProject = async (project, chat, signal, confirm) => {
	const scope = await fetchWorkspace(project, signal);
	signal.throwIfAborted();
	const previous = workspaceClient();
	const next = new WorkspaceClient(scope);
	if (scope.host === previous.scope.host)
		next.catalog.seed(previous.catalog.getSnapshot());
	// A later selection can arrive during the initial socket handshake.
	// Unmounting the old view also aborts its navigation after a successful switch.
	const closePending = () => {
		if (workspaceClient() !== next) next.stop();
	};
	signal.addEventListener("abort", closePending);
	try {
		next.start();
		const [drafts] = await Promise.all([
			loadComposerDrafts(scope.workspaceId),
			next.ahp.ready(),
		]);
		signal.throwIfAborted();
		const show = async (id: string) => {
			if (!(await confirm())) return;
			signal.throwIfAborted();
			history.replaceState(
				null,
				"",
				projectHref(project, chat && { ...chat, id }),
			);
			showWorkspace(scope, next, drafts);
		};
		if (chat?.id) await next.openChat(chat.id, signal, show);
		else await show("");
	} finally {
		signal.removeEventListener("abort", closePending);
		if (!signal.aborted) closePending();
	}
};

openWindowWorkspace()
	.then(async (scope) => {
		const client = new WorkspaceClient(scope);
		client.start();
		showWorkspace(scope, client, await loadComposerDrafts(scope.workspaceId));
	})
	.catch((error) => {
		const project = windowProject();
		// The host refused the project the address names; the app itself is fine.
		const refused =
			project &&
			error instanceof APIError &&
			error.status >= 400 &&
			error.status < 500;
		const failedToStart = window.shell && location.pathname === "/" && !project;
		root.render(
			refused || failedToStart ? (
				<ProjectUnavailable project={project} error={error} />
			) : (
				<AppCrashed error={error} errorInfo={null} />
			),
		);
	});
