import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import {
	chooseWorkspaceFolder,
	openSessionFolder,
	openWorkspace,
} from "../api/workspaces";
import { useToast } from "../components/ui/Feedback";
import { useWorkspace } from "../state/workspaceContext";
import {
	workspaceClient,
	type ChangeProject,
	type ProjectChat,
} from "../state/workspaceClient";
import type { SessionTarget } from "../mainLayout";
import { errorText } from "../utils/errorText";

type DiscardRequest = { title: string; answer: (discard: boolean) => void };

// Keep one navigation in flight for the window. A session, a project heading
// and the native folder picker can all supersede one another.
export function useSessionNavigation(
	changeProject: ChangeProject,
	dirty: boolean,
) {
	const { backend, composerDrafts } = useWorkspace();
	const client = workspaceClient();
	const toast = useToast();
	const current = useRef<AbortController | null>(null);
	const [opening, setOpening] = useState<string>();
	const [workspaceSwitching, setWorkspaceSwitching] = useState(false);
	const [discardRequest, setDiscardRequest] = useState<DiscardRequest>();
	const unsaved = useRef(dirty);
	useLayoutEffect(() => {
		unsaved.current = dirty;
	}, [dirty]);
	useEffect(() => () => current.current?.abort(), []);

	const cancelNavigation = () => {
		current.current?.abort();
		current.current = null;
		setOpening(undefined);
		setWorkspaceSwitching(false);
	};

	const navigate = async (
		destination: { id?: string; name?: string; error: string },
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
			if (!attempt.signal.aborted)
				toast({
					title: destination.error,
					description: errorText(error),
					tone: "error",
				});
		} finally {
			clearTimeout(slow);
			if (current.current === attempt && !attempt.signal.aborted) {
				current.current = null;
				setOpening(undefined);
				setWorkspaceSwitching(false);
			}
		}
	};

	// The editor stays usable while the host opens a project. Check its
	// current state immediately before handing the window to the new project.
	const confirmSwitch = async (signal: AbortSignal, title: string) => {
		if (!(await composerDrafts.flush()) && !composerDrafts.protectPending())
			throw new Error(
				"Your draft could not be saved. Keep this window open until your message is sent.",
			);
		signal.throwIfAborted();
		if (!unsaved.current) return true;
		return new Promise<boolean>((resolve) => {
			const cancel = () => answer(false);
			const answer = (discard: boolean) => {
				signal.removeEventListener("abort", cancel);
				setDiscardRequest(undefined);
				resolve(discard);
			};
			signal.addEventListener("abort", cancel);
			setDiscardRequest({ title, answer });
		});
	};

	const switchProject = (project: string, name: string, chat?: ProjectChat) =>
		navigate(
			{ id: chat?.id, name, error: `Could not open ${name}` },
			(signal) =>
				changeProject(project, chat, signal, () =>
					confirmSwitch(signal, `Switch to ${name}?`),
				),
		);

	const requestFolderChange = (folder?: string | null, agent = backend) => {
		if (workspaceSwitching) return;
		void navigate(
			{
				error:
					folder === null
						? "Could not start a session"
						: "Could not open folder",
			},
			async (signal) => {
				const path =
					folder === null
						? await openSessionFolder(signal)
						: (folder ?? (await chooseWorkspaceFolder(signal)));
				if (!path || signal.aborted) return;
				if (folder !== null) await openWorkspace(path, signal);
				signal.throwIfAborted();
				await changeProject(path, { backend: agent, id: "" }, signal, () =>
					confirmSwitch(signal, "Switch workspace?"),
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

	return {
		opening,
		workspaceSwitching,
		discardRequest,
		cancelNavigation,
		requestFolderChange,
		switchProject,
		switchChat,
	};
}
