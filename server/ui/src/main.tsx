import {
	setWorkspaceClient,
	workspaceClient,
	WorkspaceClient,
	type ChangeProject,
	fetchWorkspace,
	projectHref,
	scopeStorage,
	windowProject,
} from "./state/workspaceClient.ts";
import { WorkspaceProvider } from "./state/WorkspaceProvider.tsx";
import {
	loadComposerDrafts,
	type ComposerDrafts,
} from "./state/composerDrafts.ts";
import type { WorkspaceInfo } from "./api/workspace.ts";
import { QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import "./index.css";
import App from "./App.tsx";
import { createServerQueryClient, queryKeys } from "./api/query.ts";
import { APIError } from "./api/http.ts";
import { openSessionFolder } from "./api/workspaces.ts";
import { watchFileDrags } from "./utils/fileDrag.ts";
import { writeStored } from "./utils/storage.ts";
import { AppCrashed, ProjectUnavailable } from "./AppCrashed.tsx";
import { ErrorBoundary } from "./components/ErrorBoundary.tsx";
import { ToastProvider } from "./components/ui/Feedback.tsx";

declare global {
	interface Window {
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

watchFileDrags();
const root = createRoot(document.getElementById("root")!);
let queries: ReturnType<typeof createServerQueryClient> | undefined;

function showWorkspace(
	scope: WorkspaceInfo,
	client: WorkspaceClient,
	drafts: ComposerDrafts,
	reviewWorktree?: string,
) {
	const previous = setWorkspaceClient(client);
	const oldQueries = queries;
	if (previous) {
		client.fleetView.inherit(previous.fleetView);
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
								<App
									changeProject={changeProject}
									reviewWorktree={reviewWorktree}
								/>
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
	if (
		chat?.start &&
		(!scope.worktree || scope.instanceId !== chat.start.instanceId)
	)
		throw new Error(
			"The worktree changed before the session opened. Review it in Changes before continuing.",
		);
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
			loadComposerDrafts(scopeStorage(scope)),
			next.ahp.ready(),
		]);
		signal.throwIfAborted();
		const show = async (id: string) => {
			if (!(await confirm(id))) return;
			signal.throwIfAborted();
			history.replaceState(
				null,
				"",
				projectHref(project, chat && { ...chat, id }),
			);
			showWorkspace(scope, next, drafts, chat?.reviewWorktree);
			chat?.start?.opened(next, drafts, id);
		};
		let key = chat?.id;
		if (chat?.start) {
			key = await next.create(
				chat.backend,
				chat.start.draftId,
				chat.start.session,
			);
			signal.throwIfAborted();
			if (Object.keys(chat.start.settings).length)
				await next.configure(key, chat.start.settings);
		}
		if (key) await next.openChat(key, signal, show);
		else await show("");
	} finally {
		signal.removeEventListener("abort", closePending);
		if (!signal.aborted) closePending();
	}
};

const presentation =
	window.shell && new URLSearchParams(location.search).get("presentation");
if (presentation) {
	void import("./components/design/AudienceWindow").then(
		({ AudienceWindow }) => {
			root.render(<AudienceWindow id={presentation} />);
		},
	);
} else
	void openWindowWorkspace()
		.then(async (scope) => {
			const client = new WorkspaceClient(scope);
			client.start();
			showWorkspace(
				scope,
				client,
				await loadComposerDrafts(scopeStorage(scope)),
			);
		})
		.catch((error) => {
			const project = windowProject();
			// The host refused the project the address names; the app itself is fine.
			const refused =
				project &&
				error instanceof APIError &&
				error.status >= 400 &&
				error.status < 500;
			const failedToStart =
				window.shell && location.pathname === "/" && !project;
			root.render(
				refused || failedToStart ? (
					<ProjectUnavailable project={project} error={error} />
				) : (
					<AppCrashed error={error} errorInfo={null} />
				),
			);
		});
