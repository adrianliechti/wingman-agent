import type { SimpleMessageAttachment } from "@microsoft/agent-host-protocol";
import { useQueryClient } from "@tanstack/react-query";
import { useContext, useRef } from "react";
import skill from "../../../../../pkg/code/skills/design/SKILL.md?raw";
import { isWorkspaceFileConflict, moveWorkspaceFile } from "../../api/files";
import { queryKeys } from "../../api/query";
import {
	addAsset,
	createFile,
	type Design,
	DESIGN_SYSTEM,
	designFolders,
	DESIGNS,
	fileName,
	hasDesignSystem,
	pageNames,
	parentFolder,
	systemTokens,
	unusedName,
} from "../../state/designFolder";
import {
	type DesignKind,
	type Format,
	starterPage,
	starterSlide,
	starterTokens,
} from "../../state/designTemplates";
import { setArtboard } from "../../state/designSource";
import { LineRequestContext } from "../../state/lineRequestContext";
import { errorText } from "../../utils/errorText";
import { useToast } from "../ui/Feedback";
import { DesignCanvas } from "./DesignCanvas";
import { DesignStart } from "./DesignStart";

export interface DesignRequest {
	text: string;
	files?: string[];
	attachment: SimpleMessageAttachment;
}

const guide = skill
	.replace(/^---[\s\S]*?\n---\n/, "")
	.replace("Request: $ARGUMENTS\n\n", "");

/** Carries the guide itself, because other agents do not have Wingman's skills. */
const designAttachment = (path: string): SimpleMessageAttachment => ({
	type: "simple" as SimpleMessageAttachment["type"],
	displayKind: "design",
	label: path,
	modelRepresentation: `The user has the design canvas open on the folder ${path}/. Use this folder for the design files.\n\n${guide}`,
});

export function DesignView({
	desktop,
	visible,
	path,
	onPath,
	onAsk,
	onOpenFile,
}: {
	desktop: boolean;
	visible: boolean;
	path?: string;
	onPath: (path?: string) => void;
	onAsk: (request: DesignRequest) => void;
	onOpenFile: (path: string, line?: number) => void;
}) {
	const client = useQueryClient();
	const toast = useToast();
	const chat = useContext(LineRequestContext);
	const picker = useRef<HTMLInputElement>(null);

	const run = async <T,>(action: () => Promise<T>) => {
		try {
			return await action();
		} catch (error) {
			toast({
				title: isWorkspaceFileConflict(error)
					? "A file with this name already exists."
					: "Could not change the design",
				description: errorText(error),
				tone: "error",
			});
		}
	};
	const folder = async (name: string) =>
		path ?? unusedName(`${DESIGNS}/${name}`, await designFolders());
	const ask = (target: string, text = "", files?: string[]) =>
		onAsk({ text, files, attachment: designAttachment(target) });
	const refresh = (target: string) =>
		client.invalidateQueries({ queryKey: queryKeys.files.design(target) });

	const addArtboard = (
		format: Format,
		kind: DesignKind = "design",
		position?: { x: number; y: number },
	) =>
		run(async () => {
			const target = await folder(kind === "slides" ? "slides" : "untitled");
			const design = client.getQueryData<Design>(
				queryKeys.files.design(target),
			);
			if (!design?.tokens)
				await createFile(
					`${target}/tokens.css`,
					(await systemTokens()) ?? starterTokens,
				);
			const names = design ? pageNames(design) : [];
			// Slides are shown in the order of their numbers.
			const last = Math.max(
				0,
				...names.map((name) => Number(/^\d+(?=-)/.exec(name)?.[0] ?? 0)),
			);
			const name = unusedName(
				format.id.replace(/^01/, String(last + 1).padStart(2, "0")),
				names,
			);
			const page =
				desktop && format.id === "01-slide"
					? starterSlide(format, last + 1)
					: starterPage(format);
			await createFile(
				`${target}/${name}.html`,
				position ? setArtboard(page, { ...format, ...position }) : page,
			);
			await refresh(target);
			if (path) return `${target}/${name}.html`;
			onPath(target);
			ask(target);
		});
	const openSystem = () =>
		run(async () => {
			const exists = await hasDesignSystem();
			const shown = (await designFolders()).includes(DESIGN_SYSTEM);
			if (exists && !shown) return onOpenFile("DESIGN.md");
			onPath(DESIGN_SYSTEM);
			if (!exists)
				ask(DESIGN_SYSTEM, "Create a design system from this project.");
		});
	const importData = (files: File[]) =>
		run(async () => {
			const data = files.filter((file) => /\.(csv|tsv|json)$/i.test(file.name));
			if (data.length < files.length)
				toast({ title: "Import CSV, TSV or JSON files." });
			if (!data.length) return;
			const target = await folder("dashboard");
			const names: string[] = [];
			for (const file of data) names.push(await addAsset(target, "data", file));
			await refresh(target);
			if (!path) onPath(target);
			const design = client.getQueryData<Design>(
				queryKeys.files.design(target),
			);
			if (!design?.boards.length)
				ask(target, `Build a dashboard from ${names.join(" and ")}.`);
		});

	return (
		<div
			className="h-full"
			onDragOver={(event) => {
				if (event.dataTransfer.types.includes("Files")) event.preventDefault();
			}}
			onDrop={(event) => {
				if (!event.dataTransfer.files.length) return;
				event.preventDefault();
				void importData([...event.dataTransfer.files]);
			}}
		>
			<input
				ref={picker}
				type="file"
				multiple
				hidden
				accept=".csv,.tsv,.json"
				aria-label="Import data"
				onChange={(event) => {
					const files = [...(event.target.files ?? [])];
					event.target.value = "";
					void importData(files);
				}}
			/>
			{path ? (
				<DesignCanvas
					desktop={desktop}
					key={path}
					visible={visible}
					path={path}
					onHome={() => onPath(undefined)}
					onRename={(value) =>
						void run(async () => {
							const target = `${parentFolder(path)}/${fileName(value)}`;
							if (!fileName(value) || target === path) return;
							await moveWorkspaceFile(path, target);
							chat?.composer.update({
								attachments: chat.composer
									.getSnapshot()
									.attachments?.map((item) =>
										item.displayKind === "design" && item.label === path
											? designAttachment(target)
											: item,
									),
							});
							onPath(target);
						})
					}
					onArtboard={(format, position) =>
						addArtboard(format, "design", position)
					}
					onAsk={(text, files) => ask(path, text, files)}
					onSystem={() => void openSystem()}
					onImport={() => picker.current?.click()}
					onOpenFile={onOpenFile}
				/>
			) : visible ? (
				<DesignStart
					desktop={desktop}
					onOpen={onPath}
					onArtboard={(kind, format) => void addArtboard(format, kind)}
					onData={(request) =>
						void run(async () => {
							const target = await folder("dashboard");
							onPath(target);
							ask(target, `${request} that shows `);
						})
					}
					onSystem={() => void openSystem()}
					onImport={() => picker.current?.click()}
				/>
			) : null}
		</div>
	);
}
