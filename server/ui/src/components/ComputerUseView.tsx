import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	AppWindow,
	Camera,
	Eye,
	ChevronLeft,
	ChevronRight,
	CircleAlert,
	Hourglass,
	Keyboard,
	Loader2,
	MessageSquare,
	Monitor,
	MousePointer2,
	MousePointerClick,
	Move,
	Mouse,
	Rocket,
	ShieldAlert,
	Spline,
	Square,
	Unplug,
	type LucideIcon,
} from "lucide-react";
import {
	Fragment,
	useEffect,
	useEffectEvent,
	useState,
	type ReactNode,
} from "react";
import { computerHistoryQuery, computerScreenshotURL } from "../api/computer";
import {
	useComputerShare,
	type ComputerAccess,
	type ComputerShare,
} from "../hooks/useComputerShare";
import { useNarrowPanel } from "../hooks/useNarrowPanel";
import {
	buildFrames,
	keySymbol,
	mergeCalls,
	pointerPosition,
	type ComputerFrame,
	type ComputerStep,
} from "../utils/computerFrames";
import { IS_MAC } from "../utils/platform";
import { PanelEmptyState } from "./ui/EmptyState";
import { dialogButtonClass, dialogPrimaryButtonClass } from "./ui/Feedback";
import { ImageViewer } from "./ui/ImageViewer";

export function ComputerUseView({
	sessionId,
	onChat,
	onSharing,
}: {
	sessionId: string;
	onChat: () => void;
	onSharing: (sharing: boolean) => void;
}) {
	const queries = useQueryClient();
	const saved = computerHistoryQuery(sessionId);
	const history = useQuery(saved);
	const { share, viewOnly, calls, pick, pickWithSystem, choose, check, reset } =
		useComputerShare(
			sessionId,
			() => void queries.invalidateQueries({ queryKey: saved.queryKey }),
		);
	const [selected, setSelected] = useState<string>();
	const [body, narrow] = useNarrowPanel(960);
	const shared = share.phase === "shared";
	const sharing = useEffectEvent(onSharing);
	useEffect(() => {
		sharing(shared);
		return () => sharing(false);
	}, [shared]);

	const all = mergeCalls(history.data ?? [], calls);
	const frames = buildFrames(
		share.running ? [...all, share.running] : all,
		(id) => computerScreenshotURL(sessionId, id),
	);
	const screens = frames.filter((frame) => frame.src);
	const current = shared ? screens.at(-1) : undefined;
	const past = screens.find((frame) => frame.id === selected);
	const shown = past ?? current;
	const position = shown ? screens.indexOf(shown) : -1;
	const show = (frame?: ComputerFrame) =>
		setSelected(frame === current ? undefined : frame?.id);

	return (
		<div
			role="tabpanel"
			aria-label="Computer"
			className="flex h-full min-h-0 flex-col bg-bg text-[13px] text-fg"
		>
			<Toolbar
				share={share}
				viewOnly={viewOnly}
				onChat={onChat}
				onStop={reset}
			/>
			<div
				ref={body}
				className={`flex min-h-0 flex-1 ${narrow ? "flex-col" : ""}`}
			>
				<div className="flex min-h-0 min-w-0 flex-1 flex-col">
					{shown ? (
						<>
							<Screen
								frame={shown}
								live={!past}
								pointer={
									past ? undefined : pointerPosition(frames, share.since ?? 0)
								}
							/>
							<div className="flex min-h-11 shrink-0 flex-wrap items-center justify-end gap-x-3 gap-y-1 border-t border-border-subtle py-1.5 pr-2 pl-3.5">
								<div className="min-w-0 flex-1 basis-60" aria-live="polite">
									{shown.steps.length ? (
										<Steps frame={shown} numbered inline />
									) : share.running && !past ? (
										<span className="text-shimmer">Looking at the screen</span>
									) : (
										<span className="text-fg-dim">
											{past
												? "No input on this screen."
												: shown.preview
													? "Send a message in the chat to get started."
													: "Waiting for the next step."}
										</span>
									)}
								</div>
								<div className="flex shrink-0 items-center">
									{past && (
										<button
											type="button"
											className="mr-2 h-7 shrink-0 rounded-md px-2 text-fg-muted hover:bg-bg-hover hover:text-fg"
											onClick={() => show()}
										>
											{shared ? "Back to live" : "Close"}
										</button>
									)}
									<button
										type="button"
										className="toolbar-button size-7!"
										title="Previous screenshot"
										aria-label="Previous screenshot"
										disabled={position <= 0}
										onClick={() => show(screens[position - 1])}
									>
										<ChevronLeft size={16} />
									</button>
									<span className="min-w-12 text-center text-[12px] text-fg-dim tabular-nums">
										{position + 1} / {screens.length}
									</span>
									<button
										type="button"
										className="toolbar-button size-7!"
										title="Next screenshot"
										aria-label="Next screenshot"
										disabled={position === screens.length - 1}
										onClick={() => show(screens[position + 1])}
									>
										<ChevronRight size={16} />
									</button>
								</div>
							</div>
						</>
					) : (
						<Setup
							share={share}
							viewOnly={viewOnly}
							onPick={pick}
							onPickWithSystem={pickWithSystem}
							onChoose={choose}
							onCheck={check}
							onReset={reset}
						/>
					)}
				</div>
				{share.phase !== "choosing" &&
					(frames.length > 0 || history.isError) && (
						<History
							frames={frames}
							shown={shown?.id}
							live={current?.id}
							failed={history.isError}
							narrow={narrow}
							onShow={show}
						/>
					)}
			</div>
		</div>
	);
}

function Toolbar({
	share,
	viewOnly,
	onChat,
	onStop,
}: {
	share: ComputerShare;
	viewOnly: boolean;
	onChat: () => void;
	onStop: () => void;
}) {
	const shared = share.phase === "shared";
	const picking = share.phase === "picking";
	const choosing = share.phase === "choosing";
	const Icon = share.kind === "window" ? AppWindow : Monitor;
	const status =
		share.target ||
		(picking
			? "Choose in the picker…"
			: choosing
				? "Choose what to share"
				: "Not shared");
	return (
		<div className="view-toolbar">
			{picking ? (
				<Loader2 size={15} className="shrink-0 animate-spin text-fg-dim" />
			) : (
				<Icon
					size={15}
					className={`shrink-0 ${shared ? "text-success" : "text-fg-dim"}`}
				/>
			)}
			<span
				className={`ml-1 min-w-0 flex-1 truncate ${shared ? "text-fg" : "text-fg-dim"}`}
				title={status}
			>
				{status}
			</span>
			{viewOnly && (
				<span
					className="mx-2 flex shrink-0 items-center gap-1 text-xs text-fg-dim"
					title="The agent can take screenshots but cannot click or type"
				>
					<Eye size={13} aria-hidden />
					View only
				</span>
			)}
			<button
				type="button"
				className="toolbar-button"
				onClick={onChat}
				title="Open chat"
				aria-label="Open chat"
			>
				<MessageSquare size={15} />
			</button>
			{(shared || picking || choosing || share.phase === "blocked") && (
				<button
					type="button"
					className="flex h-7 shrink-0 items-center gap-1.5 rounded-md border border-border px-2.5 text-fg hover:border-danger/40 hover:bg-danger/10 hover:text-danger"
					onClick={onStop}
				>
					{shared && <Square size={10} fill="currentColor" />}
					{shared ? "Stop" : "Cancel"}
				</button>
			)}
		</div>
	);
}

function Setup({
	share,
	viewOnly,
	onPick,
	onPickWithSystem,
	onChoose,
	onCheck,
	onReset,
}: {
	share: ComputerShare;
	viewOnly: boolean;
	onPick: () => void;
	onPickWithSystem: () => void;
	onChoose: (source: number) => void;
	onCheck: () => void;
	onReset: () => void;
}) {
	if (share.phase === "closed")
		return (
			<PanelEmptyState
				icon={Unplug}
				title="Not connected"
				hint={<span role="alert">{share.error}</span>}
			>
				<button
					type="button"
					className={dialogPrimaryButtonClass}
					onClick={onReset}
				>
					Reconnect
				</button>
			</PanelEmptyState>
		);
	if (share.phase === "blocked" && share.access)
		return (
			<Permission
				access={share.access}
				onCheck={onCheck}
				onPickWithSystem={onPickWithSystem}
			/>
		);
	if (share.phase === "choosing")
		return <Sources share={share} onChoose={onChoose} />;
	const picking = share.phase === "picking";
	return (
		<div className="flex min-h-0 flex-1 overflow-y-auto p-6">
			<div className="m-auto w-full max-w-[400px]">
				<h2 className="text-[15px] font-medium">
					Share a screen with this chat
				</h2>
				<p className="mt-1 text-fg-muted">
					Pick a window or a whole display.{" "}
					{viewOnly
						? "The agent can look at it but not click or type."
						: "The agent works in it, and every step shows up here."}
				</p>
				<div role="note" aria-label="Before you share" className="mt-6">
					<p className="flex items-center gap-2 font-medium text-warning">
						<ShieldAlert size={15} className="shrink-0" />
						{viewOnly
							? "Wingman sees what you share"
							: "Wingman gets full control of what you share"}
					</p>
					<ul className="mt-3 space-y-3">
						<Ability icon={Camera} title="Takes screenshots">
							They go to the chat&rsquo;s model and stay in its history.
						</Ability>
						{!viewOnly && (
							<>
								<Ability
									icon={MousePointerClick}
									title="Clicks, drags and scrolls"
								>
									Without asking. That can delete files or change settings.
								</Ability>
								<Ability icon={Keyboard} title="Types and uses shortcuts">
									Also without asking. That can send messages.
								</Ability>
							</>
						)}
						<Ability icon={Monitor} title="Sees everything on a display">
							Including other apps, notifications and Wingman itself.
						</Ability>
					</ul>
				</div>
				<div className="mt-7 flex flex-wrap items-center gap-x-3 gap-y-2">
					<button
						type="button"
						className={dialogPrimaryButtonClass}
						disabled={share.phase !== "ready"}
						onClick={onPick}
					>
						{picking && <Loader2 size={13} className="animate-spin" />}
						Choose window or display
					</button>
					<span className="text-[12px] text-fg-dim">
						Stop or close this tab to end {viewOnly ? "sharing" : "control"}.
					</span>
				</div>
			</div>
		</div>
	);
}

function Sources({
	share,
	onChoose,
}: {
	share: ComputerShare;
	onChoose: (source: number) => void;
}) {
	const sources = (share.sources ?? []).map((source, index) => ({
		...source,
		index,
	}));
	return (
		<div className="min-h-0 flex-1 overflow-y-auto px-4 pb-6">
			<div className="mx-auto max-w-[880px]">
				{(["display", "window"] as const).map((kind) => {
					const items = sources.filter((source) => source.kind === kind);
					const Icon = kind === "window" ? AppWindow : Monitor;
					const heading = kind === "window" ? "Windows" : "Displays";
					if (!items.length) return null;
					return (
						<section key={kind} aria-label={heading}>
							<h2 className="px-2 pt-5 pb-1 text-[12px] font-medium text-fg-muted">
								{heading}
							</h2>
							<ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,190px),1fr))] gap-1">
								{items.map(({ index, title, detail, image }) => (
									<li key={index}>
										<button
											type="button"
											className="block w-full rounded-lg p-2 text-left enabled:hover:bg-bg-hover disabled:opacity-60"
											title={title}
											disabled={share.chosen !== undefined}
											onClick={() => onChoose(index)}
										>
											<span className="flex aspect-[16/10] items-center justify-center text-fg-dim">
												{share.chosen === index ? (
													<Loader2 size={18} className="animate-spin" />
												) : image ? (
													<img
														src={`data:image/jpeg;base64,${image}`}
														alt=""
														draggable={false}
														className="max-h-full max-w-full rounded-md shadow-sm ring-1 ring-border"
													/>
												) : (
													<Icon size={28} strokeWidth={1.4} />
												)}
											</span>
											<span className="mt-2 block truncate">{title}</span>
											{detail && (
												<span className="block truncate text-[12px] text-fg-dim">
													{detail}
												</span>
											)}
										</button>
									</li>
								))}
							</ul>
						</section>
					);
				})}
			</div>
		</div>
	);
}

function Ability({
	icon: Icon,
	title,
	children,
}: {
	icon: LucideIcon;
	title: string;
	children: ReactNode;
}) {
	return (
		<li className="flex gap-3">
			<Icon
				size={16}
				strokeWidth={1.7}
				className="mt-0.5 shrink-0 text-fg-dim"
			/>
			<div>
				<div>{title}</div>
				<div className="text-fg-dim">{children}</div>
			</div>
		</li>
	);
}

// Returning from System Settings checks again, so sharing starts without
// another click once macOS allows input.
function Permission({
	access,
	onCheck,
	onPickWithSystem,
}: {
	access: ComputerAccess;
	onCheck: () => void;
	onPickWithSystem: () => void;
}) {
	const refresh = useEffectEvent(onCheck);
	useEffect(() => {
		const focus = () => refresh();
		window.addEventListener("focus", focus);
		return () => window.removeEventListener("focus", focus);
	}, []);
	return (
		<PanelEmptyState
			icon={ShieldAlert}
			title={
				access.screen
					? "macOS doesn’t allow Wingman Agent to see your screen yet"
					: `macOS doesn’t allow Wingman Agent to control ${access.app || "this display"} yet`
			}
			hint={
				<span role="status">
					Allow it in System Settings → Privacy &amp; Security →{" "}
					<strong className="font-medium text-fg">{access.panel}</strong>.
					{access.screen && " macOS may ask to quit and reopen the app."}
				</span>
			}
		>
			<button
				type="button"
				className={dialogPrimaryButtonClass}
				onClick={onCheck}
			>
				Check again
			</button>
			{access.screen && (
				<button
					type="button"
					className={`ml-2 ${dialogButtonClass}`}
					onClick={onPickWithSystem}
				>
					Use the macOS picker
				</button>
			)}
		</PanelEmptyState>
	);
}

const percent = ([x, y]: [number, number]) => ({
	left: `${x * 100}%`,
	top: `${y * 100}%`,
});

function Screen({
	frame,
	live,
	pointer,
}: {
	frame: ComputerFrame;
	live: boolean;
	pointer?: [number, number];
}) {
	const [size, setSize] = useState<{ width: number; height: number }>();
	const [zoom, setZoom] = useState(false);
	const alt = live
		? "Latest computer screenshot"
		: `Computer screenshot from ${clock(frame.time)}`;
	return (
		<div className="min-h-0 flex-1 bg-bg-surface/60 p-4">
			<div className="flex size-full items-center justify-center [container-type:size]">
				<div
					className="relative rounded-md shadow-sm ring-1 ring-border"
					style={
						size
							? {
									aspectRatio: `${size.width} / ${size.height}`,
									width: `min(100cqw, ${(size.width / size.height) * 100}cqh, ${size.width}px)`,
								}
							: { visibility: "hidden" }
					}
				>
					<button
						type="button"
						className="block size-full cursor-zoom-in rounded-md"
						onClick={() => setZoom(true)}
						aria-label="Enlarge screenshot"
					>
						<img
							src={frame.src}
							alt={alt}
							draggable={false}
							className="block size-full rounded-md"
							onLoad={({ currentTarget: image }) =>
								setSize({
									width: image.naturalWidth,
									height: image.naturalHeight,
								})
							}
						/>
					</button>
					<Marks frame={frame} pointer={!!pointer} />
					{pointer && (
						<MousePointer2
							aria-hidden
							data-computer-pointer
							size={22}
							strokeWidth={1.5}
							className="pointer-events-none absolute -translate-x-1 -translate-y-1 fill-black text-white drop-shadow-md transition-[left,top] duration-300 ease-out"
							style={percent(pointer)}
						/>
					)}
				</div>
			</div>
			{zoom && frame.src && (
				<ImageViewer src={frame.src} alt={alt} onClose={() => setZoom(false)} />
			)}
		</div>
	);
}

// Marks sit on arbitrary screenshots, so they keep black and white in both themes.
function Marks({ frame, pointer }: { frame: ComputerFrame; pointer: boolean }) {
	return (
		<span aria-hidden className="pointer-events-none absolute inset-0">
			{frame.steps.map((step, index) => {
				if (!step.points?.length) return null;
				const running = frame.running && index === frame.done;
				return (
					<span
						key={index}
						data-computer-mark
						className={index > frame.done ? "opacity-50" : undefined}
					>
						{step.points.length > 1 && (
							<svg
								className="absolute inset-0 size-full overflow-visible"
								viewBox="0 0 1 1"
								preserveAspectRatio="none"
								fill="none"
								strokeLinecap="round"
								strokeLinejoin="round"
							>
								{["stroke-white stroke-[5px]", "stroke-black stroke-2"].map(
									(line) => (
										<polyline
											key={line}
											points={step.points!.join(" ")}
											vectorEffect="non-scaling-stroke"
											className={line}
										/>
									),
								)}
							</svg>
						)}
						{running && pointer ? (
							<span
								className="absolute size-7 -translate-1/2"
								style={percent(step.points.at(-1)!)}
							>
								<span className="absolute inset-0 animate-ping rounded-full border-2 border-black ring-2 ring-white" />
							</span>
						) : (
							<span
								className="absolute flex size-5 -translate-1/2 items-center justify-center rounded-full bg-black text-[11px] font-medium text-white tabular-nums shadow-md ring-2 ring-white"
								style={percent(step.points.at(-1)!)}
							>
								{frame.steps.length > 1 ? (
									index + 1
								) : (
									<span className="size-1.5 rounded-full bg-white" />
								)}
							</span>
						)}
					</span>
				);
			})}
		</span>
	);
}

const stepIcons: Record<string, LucideIcon> = {
	click: MousePointerClick,
	double_click: MousePointerClick,
	move: Move,
	drag: Spline,
	scroll: Mouse,
	type: Keyboard,
	keypress: Keyboard,
	open_app: Rocket,
	wait: Hourglass,
};

function Steps({
	frame,
	numbered,
	inline,
}: {
	frame: ComputerFrame;
	numbered?: boolean;
	inline?: boolean;
}) {
	return (
		<>
			<ol
				className={
					inline ? "flex flex-wrap items-center gap-x-4 gap-y-1" : "space-y-0.5"
				}
			>
				{frame.steps.map((step, index) => {
					const running = frame.running && index === frame.done;
					const failed = !!frame.error && index === frame.done;
					const Icon = failed ? CircleAlert : (stepIcons[step.type] ?? Monitor);
					return (
						<li
							key={index}
							aria-current={running ? "step" : undefined}
							className={`flex min-w-0 items-center gap-1.5 ${index > frame.done ? "text-fg-dim opacity-60" : running ? "text-fg" : "text-fg-muted"}`}
						>
							{numbered && frame.steps.length > 1 && (
								<span className="text-[12px] text-fg-dim tabular-nums">
									{index + 1}
								</span>
							)}
							<Icon
								size={14}
								strokeWidth={1.8}
								className={`shrink-0 ${failed ? "text-danger" : "text-fg-dim"}`}
							/>
							<StepLabel step={step} running={running} />
						</li>
					);
				})}
			</ol>
			{frame.error && (
				<p className="mt-0.5 break-words text-danger">{frame.error}</p>
			)}
		</>
	);
}

function StepLabel({
	step,
	running,
}: {
	step: ComputerStep;
	running?: boolean;
}) {
	return (
		<>
			{step.type === "keypress" && <span className="sr-only">Press</span>}
			{step.keys?.map((key) => (
				<kbd
					key={key}
					title={key}
					className="flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded border border-border-strong bg-bg-elevated px-1 font-sans text-[11px] leading-none text-fg"
				>
					{keySymbol(key, IS_MAC)}
				</kbd>
			))}
			{step.type !== "keypress" && (
				<span className={`truncate ${running ? "text-shimmer" : ""}`}>
					{step.label}
				</span>
			)}
		</>
	);
}

const clock = (time: number) =>
	new Date(time).toLocaleTimeString([], {
		hour: "2-digit",
		minute: "2-digit",
		second: "2-digit",
	});

const day = (time: number) => {
	const date = new Date(time);
	return date.toDateString() === new Date().toDateString()
		? "Today"
		: date.toLocaleDateString([], { month: "short", day: "numeric" });
};

function History({
	frames,
	shown,
	live,
	failed,
	narrow,
	onShow,
}: {
	frames: ComputerFrame[];
	shown?: string;
	live?: string;
	failed: boolean;
	narrow: boolean;
	onShow: (frame: ComputerFrame) => void;
}) {
	const newest = frames.toReversed();
	return (
		<section
			aria-label="History"
			className={`flex shrink-0 flex-col overflow-y-auto border-border-subtle px-2 pb-3 ${narrow ? "h-2/5 border-t" : "w-[290px] border-l"}`}
		>
			{failed && (
				<p role="status" className="px-1.5 pt-3 text-fg-dim">
					Could not load earlier steps.
				</p>
			)}
			<ol className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,240px),1fr))] gap-x-2">
				{newest.map((frame, index) => {
					const newer = newest[index - 1];
					const heading =
						!newer ||
						newer.target !== frame.target ||
						day(newer.time) !== day(frame.time);
					const steps = frame.steps.length > 0 || frame.error;
					return (
						<Fragment key={frame.id}>
							{heading && (
								<li className="col-span-full flex items-baseline gap-2 px-1.5 pt-3 pb-1 text-[12px] text-fg-dim">
									<span
										className="min-w-0 flex-1 truncate font-medium text-fg-muted"
										title={frame.target}
									>
										{frame.target || "Computer"}
									</span>
									{day(frame.time)}
								</li>
							)}
							<li
								className={`relative flex gap-2.5 rounded-lg p-1.5 ${frame.id === shown ? "bg-bg-active" : frame.src ? "hover:bg-bg-hover" : ""}`}
							>
								{frame.src ? (
									<img
										src={frame.src}
										alt=""
										loading="lazy"
										className="h-12 w-[76px] shrink-0 rounded border border-border object-cover object-top"
									/>
								) : (
									<span className="flex h-12 w-[76px] shrink-0 items-center justify-center rounded border border-dashed border-border text-fg-dim">
										<CircleAlert size={15} />
									</span>
								)}
								<div className="min-w-0 flex-1">
									{steps ? (
										<Steps frame={frame} />
									) : (
										<div className="text-fg-dim">
											{frame.id === live ? "On screen now" : "Looked, no input"}
										</div>
									)}
									{frame.recipient && (
										<div
											className="truncate text-[12px] text-fg-dim"
											title={frame.recipient}
										>
											{frame.recipient}
										</div>
									)}
									{frame.src ? (
										<button
											type="button"
											className="row-button text-[12px] text-fg-dim tabular-nums"
											aria-label={`Show screenshot from ${clock(frame.time)}`}
											aria-pressed={frame.id === shown}
											onClick={() => onShow(frame)}
										>
											{clock(frame.time)}
										</button>
									) : (
										<span className="text-[12px] text-fg-dim tabular-nums">
											{clock(frame.time)}
										</span>
									)}
								</div>
							</li>
						</Fragment>
					);
				})}
			</ol>
		</section>
	);
}
