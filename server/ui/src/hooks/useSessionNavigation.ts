import { useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import {
	chooseWorkspaceFolder,
	openSessionFolder,
	openWorkspace,
} from "../api/workspaces";
import { openDeviceFolder } from "../api/devices";
import { APIError } from "../api/http";
import { createWorktree, type NewWorktree } from "../api/worktrees";
import type { SettingsPatch } from "../state/sessionStore";
import type { MessageAttachment } from "@microsoft/agent-host-protocol";
import { useToast } from "../components/ui/Feedback";
import { useWorkspace } from "../state/workspaceContext";
import {
	hostProject,
	SessionGoneError,
	workspaceClient,
	type ChangeProject,
	type ProjectChat,
} from "../state/workspaceClient";
import type { SessionTarget } from "../mainLayout";
import { sessionHistory, type SessionVisit } from "../state/sessionHistory";
import { errorText } from "../utils/errorText";

// Keep one navigation in flight for the window. A session, a project heading
// and the native folder picker can all supersede one another.
export function useSessionNavigation(changeProject: ChangeProject) {
	const { backend, composerDrafts } = useWorkspace();
	const client = workspaceClient();
	const toast = useToast();
	const current = useRef<AbortController | null>(null);
	// Keep the creation and session IDs through a failed handoff, scoped to
	// this window and the last draft, provider and checkout it requested.
	const worktree = useRef<{
		key: string;
		attempt: string;
		session: string;
	} | null>(null);
	const [opening, setOpening] = useState<string>();
	const [workspaceSwitching, setWorkspaceSwitching] = useState(false);
	useEffect(() => () => current.current?.abort(), []);

	const cancelNavigation = () => {
		current.current?.abort();
		current.current = null;
		setOpening(undefined);
		setWorkspaceSwitching(false);
	};

	const navigate = async (
		destination: {
			id?: string;
			name?: string;
			project?: string;
			error: string;
		},
		open: (signal: AbortSignal) => Promise<void>,
	) => {
		if (client !== workspaceClient()) return;
		cancelNavigation();
		const attempt = new AbortController();
		current.current = attempt;
		if (!destination.name && !destination.id) setWorkspaceSwitching(true);
		const slow = setTimeout(() => {
			if (attempt.signal.aborted) return;
			if (destination.id) setOpening(destination.id);
			else if (destination.name)
				toast({ title: `Opening ${destination.name}…` });
		}, 180);
		try {
			await open(attempt.signal);
		} catch (error) {
			if (!attempt.signal.aborted) {
				if (error instanceof SessionGoneError && destination.id)
					sessionHistory.forget(destination.project ?? client.projectURI, [
						destination.id,
					]);
				else if (
					error instanceof APIError &&
					error.status === 404 &&
					destination.project
				)
					sessionHistory.forget(destination.project);
				toast({
					title: destination.error,
					description: errorText(error),
					tone: "error",
				});
			}
		} finally {
			clearTimeout(slow);
			if (current.current === attempt && !attempt.signal.aborted) {
				current.current = null;
				setOpening(undefined);
				setWorkspaceSwitching(false);
			}
		}
	};

	const confirmSwitch = async (signal: AbortSignal) => {
		if (!(await composerDrafts.flush()) && !composerDrafts.protectPending())
			throw new Error(
				"Your draft could not be saved. Keep this window open until your message is sent.",
			);
		signal.throwIfAborted();
		return true;
	};

	const switchProject = (uri: string, name: string, chat?: ProjectChat) => {
		const project = hostProject(client.scope, uri);
		return navigate(
			{ id: chat?.id, name, project, error: `Could not open ${name}` },
			(signal) =>
				changeProject(project, chat, signal, () => confirmSwitch(signal)),
		);
	};

	// Allocate only on send. Until the destination is visible, cancellation
	// leaves the original draft intact. After that, even a lost receipt can
	// only be retried in the new checkout and with the same request ID.
	const startWorktree = async (
		target: NewWorktree,
		agent: string,
		draftId: string,
		settings: SettingsPatch,
		input: {
			text: string;
			files?: string[];
			images?: string[];
			attachments?: MessageAttachment[];
		},
	) => {
		let transferred = false;
		await navigate(
			{ error: "Could not start in a worktree" },
			async (signal) => {
				await confirmSwitch(signal);
				const key = JSON.stringify([draftId, agent, target.name, target.base]);
				if (key !== worktree.current?.key)
					worktree.current = {
						key,
						attempt: crypto.randomUUID(),
						session: crypto.randomUUID(),
					};
				const { attempt, session } = worktree.current;
				const { path, instanceId } = await createWorktree(target, attempt);
				signal.throwIfAborted();
				const chat: ProjectChat = {
					backend: agent,
					id: "",
					start: {
						instanceId,
						session,
						draftId,
						settings,
						opened(next, drafts, id) {
							const draft = drafts.get(drafts.forSession(id, agent));
							const { text, files, images, attachments } = input;
							draft.update({
								text,
								files: files ?? [],
								attachments,
								images:
									images?.map((dataUrl) => ({
										id: crypto.randomUUID(),
										dataUrl,
									})) ?? [],
							});
							transferred = true;
							void draft.submit(async () => {
								await next.send(
									id,
									text,
									files,
									images,
									"follow_up",
									attachments,
								);
								return true;
							});
						},
					},
				};
				await changeProject(hostProject(client.scope, path), chat, signal, () =>
					confirmSwitch(signal),
				);
			},
		);
		return transferred;
	};

	/** Moves the window to a folder: null is a new one for a session, none lets
	 * the user choose. The device is the computer it is on, "" for this one. */
	const requestFolderChange = (
		folder?: string | null,
		agent = backend,
		device = client.scope.device?.id ?? "",
	) => {
		if (workspaceSwitching) return;
		void navigate(
			{
				error:
					folder === null
						? "Could not start a session"
						: "Could not open folder",
			},
			async (signal) => {
				if (device) {
					const project = await openDeviceFolder(device, folder ?? "", signal);
					await changeProject(project, { backend: agent, id: "" }, signal, () =>
						confirmSwitch(signal),
					);
					return;
				}
				const path =
					folder === null
						? await openSessionFolder(signal)
						: (folder ?? (await chooseWorkspaceFolder(signal)));
				if (!path || signal.aborted) return;
				if (folder !== null) await openWorkspace(path, signal);
				signal.throwIfAborted();
				await changeProject(path, { backend: agent, id: "" }, signal, () =>
					confirmSwitch(signal),
				);
			},
		);
	};

	const switchChat = (id: string, select: (target: SessionTarget) => void) =>
		navigate({ id, error: "Could not open session" }, (signal) =>
			client.openChat(id, signal, (key) => {
				// Mount the live subscriber before releasing the temporary one.
				flushSync(() =>
					select(composerDrafts.forSession(key, client.backendOf(key))),
				);
			}),
		);

	const followHistory = (
		visit: SessionVisit,
		select: (target: SessionTarget) => void,
	) => {
		const { project, session } = visit;
		const id = session.sessionId;
		if (project !== client.projectURI) {
			const chat = { backend: session.backendId ?? backend, id: id ?? "" };
			return navigate(
				{ id, project, error: "Could not open session" },
				(signal) =>
					changeProject(project, chat, signal, async (resolvedId) => {
						await confirmSwitch(signal);
						sessionHistory.moveTo(visit, resolvedId);
						return true;
					}),
			);
		}
		const show = (target: SessionTarget) => {
			sessionHistory.moveTo(visit, target.sessionId);
			select(target);
		};
		if (id) return switchChat(id, show);
		show(session);
	};

	return {
		opening,
		workspaceSwitching,

		cancelNavigation,
		requestFolderChange,
		switchProject,
		startWorktree,
		switchChat,
		followHistory,
	};
}
