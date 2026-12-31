import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { FileText, X } from "lucide-react";
import { useState } from "react";
import { isWorkspaceFileConflict } from "../../api/files";
import { composerGitQuery } from "../../api/git";
import { queryKeys } from "../../api/query";
import { resourceErrorCode } from "../../state/fileClient";
import { workspaceClient } from "../../state/workspaceClient";
import { errorText } from "../../utils/errorText";
import {
	Dialog,
	dialogButtonClass,
	dialogPrimaryButtonClass,
	useToast,
} from "../ui/Feedback";

const name = "AGENTS.md";

export function ProjectInstructions({
	project,
	onClose,
}: {
	project: string;
	onClose: () => void;
}) {
	const files = workspaceClient().files;
	const queries = useQueryClient();
	const toast = useToast();
	const [draft, setDraft] = useState<string>();
	const [discarding, setDiscarding] = useState(false);
	// Hold the original revision while editing. A background file refresh must
	// never silently give an older draft permission to replace newer contents.
	const source = useQuery({
		queryKey: ["project-instructions", name],
		gcTime: 0,
		staleTime: Infinity,
		queryFn: async ({ signal }) => {
			try {
				const file = await files.read(name, signal);
				if (file.binary || file.partial || file.content === undefined)
					throw new Error("Open this file in an editor to change it.");
				return { content: file.content, revision: file.revision };
			} catch (error) {
				if (resourceErrorCode(error) === -32008) return null;
				throw error;
			}
		},
	});
	const save = useMutation({
		mutationFn: async (content: string) => {
			if (source.data === null) await files.create(name, { content });
			else
				await files.write({
					path: name,
					content,
					revision: source.data?.revision,
				});
		},
		onSuccess: () => {
			void queries.invalidateQueries({ queryKey: queryKeys.files.all });
			void queries.invalidateQueries({ queryKey: composerGitQuery.queryKey });
			toast({ title: `Saved ${name}`, tone: "success" });
			onClose();
		},
	});
	const value = draft ?? source.data?.content ?? "";
	const changed = source.isSuccess && value !== (source.data?.content ?? "");
	const close = () => {
		if (save.isPending) return;
		if (changed) setDiscarding(!discarding);
		else onClose();
	};
	const submit = () => {
		if (!save.isPending && changed && !discarding) save.mutate(value);
	};
	const title = `Instructions for ${project}`;
	const error = source.error ?? save.error;
	return (
		<Dialog
			open
			title={title}
			onClose={close}
			panelClassName="flex max-h-[calc(100dvh-2rem)] max-w-[720px] flex-col overflow-y-auto bg-bg-elevated p-6 text-sm"
		>
			<header className="mb-5 flex shrink-0 items-center gap-2">
				<FileText size={18} className="shrink-0 text-fg-dim" />
				<h2
					className="min-w-0 flex-1 truncate text-lg font-medium"
					title={title}
				>
					{title}
				</h2>
				<button
					type="button"
					aria-label="Close instructions"
					className="toolbar-button"
					disabled={save.isPending}
					onClick={close}
				>
					<X size={18} />
				</button>
			</header>
			<p className="mb-3 text-[13px] text-fg-dim">
				Add build commands, test steps and project conventions to{" "}
				<code className="text-fg">{name}</code>.
			</p>
			<textarea
				aria-label="Project instructions"
				className="min-h-24 h-[min(370px,48dvh)] resize-none rounded-lg border border-border bg-bg-input px-3.5 py-3 text-sm leading-relaxed select-text placeholder:text-fg-dim focus:border-border-strong"
				placeholder={
					source.isPending
						? "Reading instructions…"
						: "What should the agent know about this project?"
				}
				value={value}
				disabled={!source.isSuccess || save.isPending || discarding}
				onChange={(event) => setDraft(event.target.value)}
				onKeyDown={(event) => {
					if (
						(event.metaKey || event.ctrlKey) &&
						event.key.toLowerCase() === "s"
					) {
						event.preventDefault();
						submit();
					}
				}}
			/>
			<div
				className="mt-2 min-h-5 shrink-0 text-[12px] text-fg-dim"
				role="status"
			>
				{source.data === null
					? "AGENTS.md will be created when you save."
					: changed
						? "Unsaved changes"
						: null}
			</div>
			{error && (
				<p className="mt-3 wrap-anywhere text-[13px] text-danger" role="alert">
					{isWorkspaceFileConflict(error)
						? `${name} changed on disk. Copy your edits before reopening the file.`
						: errorText(error)}
					{source.isError && (
						<button
							type="button"
							className="ml-2 underline"
							onClick={() => void source.refetch()}
						>
							Retry
						</button>
					)}
				</p>
			)}
			<div className="mt-3 flex shrink-0 flex-wrap items-center justify-end gap-2">
				{discarding ? (
					<>
						<span className="mr-auto">Discard your changes?</span>
						<button type="button" className={dialogButtonClass} onClick={close}>
							Keep editing
						</button>
						<button
							type="button"
							className={dialogButtonClass + " text-danger!"}
							onClick={onClose}
						>
							Discard
						</button>
					</>
				) : (
					<>
						<button
							type="button"
							className={dialogButtonClass}
							disabled={save.isPending}
							onClick={close}
						>
							Cancel
						</button>
						<button
							type="button"
							className={dialogPrimaryButtonClass}
							disabled={!changed || save.isPending}
							onClick={submit}
						>
							{save.isPending ? "Saving…" : "Save"}
						</button>
					</>
				)}
			</div>
		</Dialog>
	);
}
