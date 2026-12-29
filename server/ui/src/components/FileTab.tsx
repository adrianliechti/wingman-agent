import { useQuery } from "@tanstack/react-query";
import { Download, FileDigit, Loader2 } from "lucide-react";
import { createPortal } from "react-dom";

import {
	workspaceFileDownloadURL,
	workspaceFilePreviewURL,
} from "../api/files";
import { queryKeys } from "../api/query";
import { useBlobURL } from "../hooks/useBlobURL";
import { useColorScheme } from "../hooks/useColorScheme";
import { workspaceClient } from "../state/workspaceClient";
import { beginFileDrag } from "../utils/fileDrag";
import {
	binaryPreviewKind,
	isDelimited,
	textPreviewKind,
	type FileView,
} from "../utils/filePreview";
import { svgURL } from "../utils/sessionFiles";
import { DataPreview } from "./DataPreview";
import { DocumentPreview, ExtractedPreview } from "./DocumentPreview";
import { MarkdownContent } from "./MarkdownContent";
import { MarkdownDocumentPath } from "./markdownWorkspace";
import { LargeSource, ParquetPreview } from "./PagedTable";
import { SessionHTML } from "./SessionHTML";
import { SourceView, type SourceLocation } from "./SourceView";
import { PanelEmptyState } from "./ui/EmptyState";
import { CopyFileButton } from "./WorkspaceViews";

export function FileTab({
	path,
	sessionDirectory,
	view,
	toolbar,
	...location
}: SourceLocation & {
	path: string;
	sessionDirectory?: string;
	view: FileView;
	toolbar: HTMLDivElement | null;
}) {
	const scheme = useColorScheme();
	const previewKind = textPreviewKind(path);
	const tablePreview =
		!sessionDirectory &&
		view === "preview" &&
		(isDelimited(previewKind) || previewKind === "jsonl");
	const key = queryKeys.files.content(path, sessionDirectory);
	const query = useQuery({
		queryKey: tablePreview ? [...key, "table"] : key,
		queryFn: ({ signal, client, queryKey }) =>
			workspaceClient().files.read(
				path,
				signal,
				client.getQueryData(queryKey),
				sessionDirectory,
				tablePreview,
			),
		staleTime: 0,
		gcTime: sessionDirectory ? 0 : 30_000,
		// Reading an idle session may wake its worker. Refresh those files on demand.
		refetchInterval: sessionDirectory ? false : 2000,
		refetchOnWindowFocus: !sessionDirectory,
	});
	const file = query.data;
	if (query.isPending && !file) {
		return (
			<div className="flex h-full items-center justify-center text-fg-dim">
				<Loader2 size={15} className="animate-spin" aria-label="Loading file" />
			</div>
		);
	}

	if (!file) {
		return (
			<div className="flex h-full flex-col items-center justify-center gap-3 px-6 text-center">
				<div className="max-w-md text-[12px] text-danger">
					{query.error?.message || "Failed to load file."}
				</div>
				<button
					type="button"
					onClick={() => void query.refetch()}
					className="h-8 rounded-md border border-border px-3 text-[12px] text-fg-muted hover:bg-bg-hover hover:text-fg"
				>
					Retry
				</button>
			</div>
		);
	}

	if (file.binary)
		return <BinaryPreview key={file.revision} file={file} toolbar={toolbar} />;

	const previewSrc = sessionDirectory
		? previewKind === "svg" && view === "preview"
			? svgURL(file)
			: ""
		: workspaceFilePreviewURL(file.path);
	const remote = !!workspaceClient().scope.device;
	return (
		<div className="flex h-full min-h-0 flex-col">
			{toolbar &&
				createPortal(
					file.partial ? (
						<DownloadFile
							src={workspaceFileDownloadURL(file.path)}
							path={file.path}
						/>
					) : (
						<CopyFileButton text={file.content ?? ""} />
					),
					toolbar,
				)}
			<div className="min-h-0 flex-1">
				{previewKind === "html" && view === "preview" && sessionDirectory ? (
					<SessionHTML directory={sessionDirectory} file={file} />
				) : previewKind === "html" && view === "preview" && remote ? (
					<PanelEmptyState
						icon={FileDigit}
						title="No preview"
						hint="HTML previews work only for files on this device."
					/>
				) : previewKind === "html" && view === "preview" ? (
					<iframe
						key={file.revision}
						src={previewSrc}
						title={`Preview of ${file.path}`}
						sandbox="allow-scripts allow-same-origin"
						referrerPolicy="no-referrer"
						className="h-full w-full border-0 bg-bg"
						style={{ colorScheme: scheme }}
					/>
				) : previewKind === "svg" && view === "preview" ? (
					<ImagePreview src={previewSrc} name={file.path} />
				) : previewKind === "markdown" && view === "preview" ? (
					<div className="h-full overflow-auto bg-bg">
						<article
							data-markdown-document
							aria-label={`Preview of ${file.path}`}
							className="mx-auto max-w-4xl px-8 py-7 text-[13px] leading-relaxed select-text"
						>
							<MarkdownDocumentPath value={file.path}>
								<MarkdownContent text={file.content ?? ""} />
							</MarkdownDocumentPath>
						</article>
					</div>
				) : view === "preview" &&
				  previewKind &&
				  previewKind !== "markdown" &&
				  previewKind !== "svg" &&
				  previewKind !== "html" ? (
					<DataPreview
						key={file.revision}
						revision={file.revision}
						session={!!sessionDirectory}
						partial={file.partial}
						text={file.content ?? ""}
						format={previewKind}
						path={file.path}
					/>
				) : file.partial ? (
					<LargeSource file={file} />
				) : (
					<SourceView
						key={location.navigationKey}
						path={path}
						text={file.content ?? ""}
						{...location}
					/>
				)}
			</div>
		</div>
	);
}

function DownloadFile({ path, src }: { path: string; src: string }) {
	return (
		<a
			className="rounded p-1 text-fg-muted hover:bg-bg-hover hover:text-fg"
			href={src}
			download={path.split("/").at(-1)}
			title="Download file"
			aria-label="Download file"
		>
			<Download size={15} />
		</a>
	);
}

function BinaryPreview({
	file,
	toolbar,
}: {
	toolbar: HTMLDivElement | null;
	file: import("../types/protocol").FileContent;
}) {
	const mime = file.blob?.type ?? file.mime ?? "application/octet-stream";
	const objectURL = useBlobURL(file.blob);
	const src = file.blob ? objectURL : workspaceFileDownloadURL(file.path);
	if (!src) return null;
	const kind = binaryPreviewKind(
		file.path,
		mime,
		workspaceClient().scope.documentExtensions,
	);
	if (kind) {
		return (
			<>
				{toolbar &&
					createPortal(<DownloadFile path={file.path} src={src} />, toolbar)}
				{kind === "parquet" ? (
					<ParquetPreview file={file} />
				) : kind === "document" ? (
					<DocumentPreview file={file} />
				) : (
					<ExtractedPreview file={file} />
				)}
			</>
		);
	}
	return (
		<div className="h-full w-full overflow-auto bg-bg">
			<PreviewBody mime={mime} src={src} name={file.path} />
		</div>
	);
}

function PreviewBody({
	mime,
	src,
	name,
}: {
	mime: string;
	src: string;
	name: string;
}) {
	if (mime.startsWith("image/")) {
		return <ImagePreview src={src} name={name} />;
	}
	if (mime.startsWith("video/")) {
		return (
			<div className="flex h-full w-full items-center justify-center bg-black/40 p-6">
				<video src={src} controls className="max-h-full max-w-full">
					<track kind="captions" />
				</video>
			</div>
		);
	}
	if (mime.startsWith("audio/")) {
		return (
			<div className="flex h-full w-full items-center justify-center p-6">
				<audio src={src} controls className="w-full max-w-xl">
					<track kind="captions" />
				</audio>
			</div>
		);
	}
	if (mime === "application/pdf") {
		return (
			<object
				data={src}
				type="application/pdf"
				className="h-full w-full"
				aria-label="PDF preview"
			>
				<UnknownBinary src={src} />
			</object>
		);
	}
	return <UnknownBinary src={src} />;
}

function ImagePreview({ src, name }: { src: string; name: string }) {
	return (
		<div
			data-image-preview
			className="flex h-full min-h-0 w-full items-center justify-center overflow-auto p-6"
		>
			<img
				src={src}
				alt={name}
				draggable={!/^(blob|data):/.test(src)}
				onDragStart={(event) => {
					if (!/^(blob|data):/.test(src))
						beginFileDrag(event.dataTransfer, name);
				}}
				className="h-auto w-auto object-contain"
				style={{
					maxWidth: "min(100%, 1024px)",
					maxHeight: "min(100%, 800px)",
				}}
			/>
		</div>
	);
}

function UnknownBinary({ src }: { src: string }) {
	return (
		<div className="flex h-full w-full flex-col items-center justify-center gap-3 p-6 text-center">
			<FileDigit size={36} className="text-fg-dim/60" strokeWidth={1.25} />
			<div className="font-mono text-[12px] text-fg-dim">
				Binary file — no inline preview
			</div>
			<a
				href={src}
				download
				className="text-[13px] text-accent underline underline-offset-2"
			>
				Download file
			</a>
		</div>
	);
}
