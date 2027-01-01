import { useQuery } from "@tanstack/react-query";
import {
	ChartColumn,
	Folder,
	Palette,
	Presentation,
	RefreshCw,
	Upload,
	type LucideIcon,
} from "lucide-react";
import { useState } from "react";
import { queryKeys } from "../../api/query";
import {
	DESIGN_SYSTEM,
	findDesigns,
	inDesigns,
	listDesigns,
	parentFolder,
} from "../../state/designFolder";
import {
	artboardFormats,
	dataFormats,
	type DesignKind,
	type Format,
	slideFormats,
} from "../../state/designTemplates";

const kinds: { id: DesignKind; label: string; icon: LucideIcon }[] = [
	{ id: "design", label: "Design", icon: Palette },
	{ id: "slides", label: "Slides", icon: Presentation },
	{ id: "data", label: "Data", icon: ChartColumn },
];

const card =
	"group flex flex-col items-center gap-2.5 rounded-xl p-1 text-[13px] text-fg-dim hover:text-fg";
const face =
	"flex w-full items-center justify-center rounded-xl border border-border-strong transition-colors group-hover:border-fg-dim";

const row =
	"flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] hover:bg-bg-hover";

export function FormatCards({
	formats,
	onChoose,
}: {
	formats: Format[];
	onChoose: (format: Format) => void;
}) {
	return formats.map((format) => {
		const scale = 64 / Math.max(format.width / 1.5, format.height);
		return (
			<button
				key={format.label}
				type="button"
				className={`${card} w-32`}
				onClick={() => onChoose(format)}
			>
				<span className={`${face} h-24`}>
					<span
						className="flex flex-col items-start justify-center gap-1 rounded-[3px] bg-white px-1.5 ring-1 ring-black/15"
						style={{
							width: format.width * scale,
							height: format.height * scale,
						}}
					>
						<span className="h-1 w-3/5 rounded-full bg-neutral-900" />
						<span className="h-1 w-full rounded-full bg-neutral-300" />
					</span>
				</span>
				{format.label}
			</button>
		);
	});
}

export function DesignStart({
	desktop,
	onOpen,
	onArtboard,
	onData,
	onImport,
}: {
	desktop: boolean;
	onOpen: (path: string) => void;
	onArtboard: (kind: DesignKind, format: Format) => void;
	onData: (request: string) => void;
	onImport: () => void;
}) {
	const [kind, setKind] = useState<DesignKind>("design");
	const project = useQuery({
		queryKey: queryKeys.files.designs,
		queryFn: ({ signal }) => listDesigns(signal),
		staleTime: 0,
	});
	// Opening a folder unmounts this screen. Reuse a completed search on
	// return, and cancel an unfinished one as soon as the screen is hidden.
	const tagged = useQuery({
		queryKey: queryKeys.taggedDesigns,
		queryFn: ({ signal }) => findDesigns(signal),
		staleTime: 5 * 60_000,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
	});
	const folders = new Set([
		...(project.data ?? []),
		...(tagged.data?.folders ?? []),
	]);
	folders.delete(DESIGN_SYSTEM);
	const refreshing = project.isFetching || tagged.isFetching;
	const incomplete = tagged.error || project.error || tagged.data?.truncated;
	return (
		<div className="flex h-full overflow-y-auto p-6">
			<div className="m-auto w-full max-w-[600px] text-center">
				<div
					role="group"
					aria-label="Type"
					className="flex justify-center gap-2"
				>
					{kinds.map(({ id, label, icon: Icon }) => (
						<button
							key={id}
							type="button"
							aria-pressed={kind === id}
							className="flex h-20 w-28 flex-col items-center justify-center gap-2 rounded-xl bg-bg-surface text-[13px] text-fg-muted hover:bg-bg-hover hover:text-fg aria-pressed:bg-bg-active aria-pressed:text-fg"
							onClick={() => setKind(id)}
						>
							<Icon size={22} strokeWidth={1.6} />
							{label}
						</button>
					))}
				</div>
				<div className="mt-8 text-[13px]">
					{kind === "data"
						? "Choose a format"
						: desktop && kind === "slides"
							? "Choose a slide size"
							: "Choose a first artboard"}
				</div>
				<div className="mt-3 flex flex-wrap justify-center gap-2">
					{kind === "data" ? (
						<>
							{dataFormats.map(({ id, label, request }) => (
								<button
									key={id}
									type="button"
									className={`${card} w-32`}
									onClick={() => onData(request)}
								>
									<span className={`${face} h-24 items-end gap-1.5 pb-6`}>
										{(id === "dashboard"
											? [14, 26, 20, 40]
											: [10, 18, 28, 44]
										).map((height) => (
											<span
												key={height}
												className="w-3 rounded-sm bg-fg-dim"
												style={{ height }}
											/>
										))}
									</span>
									{label}
								</button>
							))}
							<button
								type="button"
								className={`${card} w-32`}
								onClick={onImport}
							>
								<span className={`${face} h-24 border-dashed`}>
									<Upload size={20} strokeWidth={1.6} />
								</span>
								Import a file
							</button>
						</>
					) : (
						<FormatCards
							formats={kind === "slides" ? slideFormats : artboardFormats}
							onChoose={(format) => onArtboard(kind, format)}
						/>
					)}
				</div>
				{(project.data || tagged.data || project.error || tagged.error) && (
					<section className="mx-auto mt-9 max-w-[360px] text-left">
						<div
							className={`flex items-center px-2.5 text-[12.5px] text-fg-dim ${folders.size ? "justify-between" : "justify-center"}`}
						>
							{folders.size > 0 && <h2>In this project</h2>}
							<button
								type="button"
								className="toolbar-button w-auto! min-w-8 gap-1.5 px-2"
								aria-label="Refresh designs"
								title="Refresh designs"
								disabled={refreshing}
								onClick={() => {
									void project.refetch();
									void tagged.refetch();
								}}
							>
								<RefreshCw
									size={14}
									className={refreshing ? "animate-spin" : undefined}
								/>
								{!folders.size && "Refresh designs"}
							</button>
						</div>
						{incomplete && (
							<p role="status" className="px-2.5 py-1 text-xs text-fg-dim">
								{tagged.error || project.error
									? "Could not list all designs. Refresh to try again."
									: "The search stopped early. Some folders may be missing."}
							</p>
						)}
						{[...folders].map((path) => (
							<button
								key={path}
								type="button"
								className={row}
								onClick={() => onOpen(path)}
							>
								<Folder size={15} className="shrink-0 text-fg-dim" />
								<span className="truncate">{path.split("/").pop()}</span>
								{!inDesigns(path) && (
									<span className="min-w-0 truncate text-fg-dim">
										{parentFolder(path)}
									</span>
								)}
							</button>
						))}
					</section>
				)}
			</div>
		</div>
	);
}
