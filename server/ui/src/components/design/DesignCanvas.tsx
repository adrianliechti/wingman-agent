import {
	ArrowUpRight,
	AppWindow,
	ChevronDown,
	ClipboardCheck,
	Code2,
	Copy,
	Download,
	Expand,
	Frame,
	Hammer,
	Hand,
	Layers as LayersIcon,
	LayoutGrid,
	MessageCircle,
	MousePointer2,
	Pencil,
	Play,
	Plus,
	Printer,
	SlidersHorizontal,
	StickyNote,
	Sparkles,
	Square,
	TextCursorInput,
	Trash2,
	TriangleAlert,
	Type,
	Upload,
	type LucideIcon,
} from "lucide-react";
import {
	useContext,
	useEffect,
	useEffectEvent,
	useRef,
	useState,
	type KeyboardEvent,
	type PointerEvent as ReactPointerEvent,
} from "react";
import {
	isWorkspaceFileConflict,
	workspaceFilePreviewURL,
} from "../../api/files";
import { openNewWindow } from "../../api/workspaces";
import { useDesign } from "../../hooks/useDesign";
import {
	addAsset,
	arrange,
	createFile,
	dataFiles,
	deleteArtboard,
	inDesigns,
	pageNames,
	type PlacedBoard,
	readAssets,
	unusedName,
} from "../../state/designFolder";
import { standalone } from "../../state/designExport";
import {
	elementLines,
	insertElement,
	movedBy,
	parseElements,
	printable,
	readArtboard,
	removeElement,
	setArtboard,
	setStyle,
	setContent,
	setTitle,
	setSpeakerNotes,
	slideDeck,
	setTweak,
	structure,
	type StyleChange,
} from "../../state/designSource";
import {
	artboardFormats,
	isSlideDeck,
	shapeMarkup,
	tableMarkup,
	type Shape,
	type Format,
	slideFormats,
} from "../../state/designTemplates";
import { lineAttachment, lineCard } from "../../state/lineRequest";
import { LineRequestContext } from "../../state/lineRequestContext";
import { errorText } from "../../utils/errorText";
import { PanZoomCanvas } from "../PanZoomCanvas";
import { Dialog, dialogButtonClass, useToast } from "../ui/Feedback";
import {
	FloatingMenu,
	menuClass,
	MenuItem,
	MenuSeparator,
	MoreMenu,
} from "../ui/Floating";
import {
	Artboard,
	type ArtboardHandle,
	type PageElement,
	type PageLayout,
} from "./Artboard";
import { TextField } from "./controls";
import { FormatCards } from "./DesignStart";
import { DesignInspector, ElementInspector } from "./Inspector";
import { Layers } from "./Layers";
import { imageSize, sameMarkup } from "./markup";
import {
	CanvasViewMenu,
	SlideRail,
	Thumbnails,
	SpeakerNotes,
	type NotesDraft,
	type ViewOptions,
} from "./SlideControls";
import { InsertTools } from "./InsertTools";
import { Presenter } from "./Presenter";
import { printPage } from "./print";
import { CommentForm, SelectionBar } from "./SelectionBar";
import { Surface, type Tool } from "./Surface";

const PIN = "wingman.pin";
const tools: { id: Tool; label: string; key: string; icon: LucideIcon }[] = [
	{ id: "select", label: "Select", key: "v", icon: MousePointer2 },
	{ id: "hand", label: "Move around", key: "h", icon: Hand },
	{ id: "text", label: "Text", key: "t", icon: Type },
	{ id: "rectangle", label: "Rectangle", key: "r", icon: Square },
	{ id: "comment", label: "Comment", key: "c", icon: MessageCircle },
];
interface Selection {
	path: string;
	version: number;
	/** Tells whether the element's id is still valid in a later version. */
	structure: string;
	element: PageElement;
}

const imagesIn = ({ files }: DataTransfer) =>
	[...files].filter((file) => file.type.startsWith("image/"));

export function DesignCanvas({
	desktop,
	visible,
	path,
	onHome,
	onRename,
	onArtboard,
	onAsk,
	onSystem,
	onImport,
	onOpenFile,
}: {
	desktop: boolean;
	visible: boolean;
	path: string;
	onHome: () => void;
	onRename: (name: string) => void;
	onArtboard: (
		format: Format,
		position?: { x: number; y: number },
	) => Promise<string | undefined>;
	onAsk: (text?: string, files?: string[]) => void;
	onSystem: () => void;
	onImport: () => void;
	onOpenFile: (path: string, line?: number) => void;
}) {
	const { design, error, change, source, boardAt, saved, undo, redo, refresh } =
		useDesign(path, visible);
	const chat = useContext(LineRequestContext);
	const toast = useToast();
	const root = useRef<HTMLDivElement>(null);
	const pages = useRef(new Map<string, ArtboardHandle>());
	const [shape, setShape] = useState<Shape>("Rectangle");
	const [chosenTool, setTool] = useState<Tool>("select");
	const [panning, setPanning] = useState(false);
	const tool = panning ? "hand" : chosenTool;
	const [selection, setSelection] = useState<Selection | null>(null);
	const [anchor, setAnchor] = useState<HTMLElement | null>(null);
	const [commenting, setCommenting] = useState(false);
	const [editing, setEditing] = useState<{
		path: string;
		id: number;
		version: number;
	} | null>(null);
	const [panel, setPanel] = useState<"layers" | "properties" | null>(null);
	const [active, setActive] = useState<string>();
	const [audience, setAudience] = useState<string>();
	const [fullScreen, setFullScreen] = useState(false);
	const [presentNotes, setPresentNotes] = useState(false);
	const [presenting, setPresenting] = useState<string | null>(null);
	const [renaming, setRenaming] = useState(false);
	const [naming, setNaming] = useState<Pick<
		PlacedBoard,
		"path" | "revision"
	> | null>(null);
	const [deleting, setDeleting] = useState<PlacedBoard | null>(null);
	const [layouts, setLayouts] = useState<Record<string, PageLayout>>({});
	const [offset, setOffset] = useState<{
		path: string;
		x: number;
		y: number;
	}>();
	const [tweaks, setTweaks] = useState<Record<string, string>>({});

	const loaded = design?.boards ?? [];
	const slides = desktop && isSlideDeck(loaded);
	const [options, setOptions] = useState<Partial<ViewOptions>>({});
	const view: ViewOptions = {
		single: slides,
		thumbnails: false,
		notes: false,
		rulers: false,
		...options,
	};
	const setView = (patch: Partial<ViewOptions>) =>
		setOptions((prev) => ({ ...prev, ...patch }));
	const [notesDrafts, setNotesDrafts] = useState<
		Record<string, NotesDraft | undefined>
	>({});
	const [adding, setAdding] = useState(false);
	if (editing && !loaded.some((board) => board.path === editing.path))
		setEditing(null);
	if (selection && !loaded.some((board) => board.path === selection.path))
		setSelection(null);
	const boards = arrange(
		loaded.map((board) => ({
			...board,
			height: Math.max(board.height, layouts[board.path]?.height ?? 0),
		})),
	);
	const declared = (board: PlacedBoard) =>
		loaded.find((item) => item.path === board.path)!;
	const selectedBoard = boards.find((board) => board.path === selection?.path);
	const current =
		selectedBoard ?? boards.find((board) => board.path === active) ?? boards[0];

	// Opening Layers focuses its artboard. Keep positions in world coordinates
	// so a drag to the left of the first board doesn't move the other boards.
	const focused = view.single || panel === "layers" ? current : undefined;
	const index = boards.indexOf(current);
	const left =
		focused?.x ??
		(boards.length ? Math.min(...boards.map((board) => board.x)) : 0);
	const top =
		focused?.y ??
		(boards.length ? Math.min(...boards.map((board) => board.y)) : 0);

	const selected = (board: PlacedBoard, element: PageElement): Selection => ({
		path: board.path,
		version: board.version,
		structure: structure(board.content),
		element,
	});
	const select = (board: PlacedBoard, element: PageElement | null) => {
		void saveStyle();
		setActive(board.path);
		setSelection(element && selected(board, element));
		setCommenting(!!element && tool === "comment");
	};
	const clear = () => {
		void saveStyle();
		setSelection(null);
		setCommenting(false);
	};
	const chooseBoard = (path: string) => {
		clear();
		setActive(path);
	};
	const navigate = (board: PlacedBoard) => {
		if (!board) return;
		chooseBoard(board.path);
		setView({ single: true });
		root.current?.focus({ preventScroll: true });
	};
	const showLayers = () => {
		setPanel("layers");
		setTool("select");
		requestAnimationFrame(() =>
			root.current
				?.querySelector<HTMLElement>('[role="treeitem"][tabindex="0"]')
				?.focus(),
		);
	};

	const unsaved = useRef<
		| (Pick<Selection, "path" | "version"> & {
				id: number;
				style: StyleChange;
		  })
		| null
	>(null);
	const styleTimer = useRef(0);
	const saveStyle = async () => {
		window.clearTimeout(styleTimer.current);
		const edit = unsaved.current;
		unsaved.current = null;
		if (!edit) return;
		await change(
			edit.path,
			(html) => setStyle(html, parseElements(html)[edit.id], edit.style),
			{ live: true, version: edit.version },
		);
	};
	const applyStyle = async (style: StyleChange) => {
		if (!selection) return;
		const { path, version, element } = selection;
		unsaved.current = {
			path,
			version,
			id: element.id,
			style: { ...unsaved.current?.style, ...style },
		};
		window.clearTimeout(styleTimer.current);
		styleTimer.current = window.setTimeout(() => void saveStyle(), 400);
		const next = await pages.current
			.get(path)
			?.request({ type: "style", id: element.id, style });
		if (next)
			setSelection((latest) =>
				latest?.path === path && latest.element.id === next.id
					? { ...latest, element: next }
					: latest,
			);
	};

	const unsavedTweaks = useRef<Record<string, string>>({});
	const tweakRevision = useRef<string | undefined>(undefined);
	const tweakTimer = useRef(0);
	const saveTweaks = async () => {
		window.clearTimeout(tweakTimer.current);
		const values = Object.entries(unsavedTweaks.current);
		const revision = tweakRevision.current;
		tweakRevision.current = undefined;
		unsavedTweaks.current = {};
		if (!values.length) return;
		if (revision)
			await change(
				`${path}/tokens.css`,
				(css) =>
					values.reduce(
						(text, [name, value]) => setTweak(text, name, value),
						css,
					),
				{ live: true, revision },
			);
		setTweaks((latest) =>
			Object.fromEntries(
				Object.entries(latest).filter(
					([name]) => name in unsavedTweaks.current,
				),
			),
		);
	};
	const applyTweak = (name: string, value: string) => {
		tweakRevision.current ??= design?.tokens?.revision;
		setTweaks((latest) => ({ ...latest, [name]: value }));
		for (const page of pages.current.values()) page.setVariable(name, value);
		unsavedTweaks.current[name] = value;
		window.clearTimeout(tweakTimer.current);
		tweakTimer.current = window.setTimeout(() => void saveTweaks(), 400);
	};
	const saveOnLeave = useEffectEvent(() => {
		void saveStyle();
		void saveTweaks();
	});
	useEffect(() => () => saveOnLeave(), []);
	const flush = async () => {
		await Promise.all([saveStyle(), saveTweaks()]);
		await saved();
	};

	const editText = async (
		{ path, version }: PlacedBoard,
		{ id }: PageElement,
	) => {
		await saveStyle();
		// An earlier inline edit can change the text without reloading the frame.
		const live = await pages.current.get(path)?.request({ type: "get", id });
		if (!live || boardAt(path)?.version !== version) return;
		const html = source(path);
		const element = parseElements(html)[id];
		if (
			!element ||
			!sameMarkup(html.slice(element.open, element.close), live.text)
		) {
			toast({
				title: "The page fills in this text itself.",
				description: "Change the data, or comment to have Wingman change it.",
			});
			return;
		}
		setEditing({ path, id, version });
		pages.current.get(path)?.edit(id);
	};
	const inserted = useRef<{ path: string; id: number; edit: boolean } | null>(
		null,
	);
	const insert = async (board: PlacedBoard, markup: string, edit: boolean) => {
		setTool("select");
		const applied = await change(board.path, (html) => {
			const { source, id } = insertElement(html, markup);
			inserted.current = { path: board.path, id, edit };
			return source;
		});
		if (!applied) inserted.current = null;
	};
	const onLayout = async (
		board: PlacedBoard,
		layout: PageLayout,
		loaded: boolean,
	) => {
		setLayouts((latest) => ({ ...latest, [board.path]: layout }));
		const added =
			loaded && inserted.current?.path === board.path ? inserted.current : null;
		if (added) inserted.current = null;
		const known = selection?.path === board.path ? selection : null;
		const id = added?.id ?? known?.element.id;
		if (id === undefined) return;
		const next =
			added || known?.structure === structure(board.content)
				? await pages.current.get(board.path)?.request({ type: "get", id })
				: null;
		if (added && next) setSelection(selected(board, next));
		else
			setSelection((latest) =>
				latest?.path !== board.path || latest.element.id !== id
					? latest
					: next
						? selected(board, next)
						: null,
			);
		if (next && added?.edit) void editText(board, next);
	};
	const addImages = (
		images: File[],
		board: PlacedBoard,
		at = { x: board.width / 2, y: board.height / 2 },
	) =>
		run(async () => {
			for (const image of images) {
				const size = await imageSize(image);
				const src = await addAsset(path, "images", image);
				const width = Math.round(Math.min(size.width, board.width / 2));
				const height = (size.height / size.width) * width;
				const left = Math.max(0, Math.round(at.x - width / 2));
				const top = Math.max(0, Math.round(at.y - height / 2));
				await insert(
					board,
					`<img src="${src}" alt="" style="position: absolute; left: ${left}px; top: ${top}px; width: ${width}px">`,
					false,
				);
			}
		});

	const addMedia = (files: File[], board: PlacedBoard) =>
		run(async () => {
			for (const file of files) {
				if (file.type.startsWith("image/")) await addImages([file], board);
				else if (file.type.startsWith("video/")) {
					const src = await addAsset(path, "media", file);
					await insert(
						board,
						`<video src="${src}" controls preload="metadata" style="position: absolute; left: 20%; top: ${Math.round(board.height * 0.2)}px; width: 60%"></video>`,
						false,
					);
				} else toast({ title: "Choose an image or video file." });
			}
		});

	const remove = async () => {
		if (!selection) return;
		await saveStyle();
		setSelection(null);
		await change(
			selection.path,
			(html) => removeElement(html, parseElements(html)[selection.element.id]),
			{ version: selection.version },
		);
	};
	const parent = () => {
		const elements = parseElements(selectedBoard?.content ?? "");
		const id = elements[selection?.element.id ?? -1]?.parent ?? -1;
		return { id, tag: elements[id]?.tag ?? "body" };
	};
	const selectParent = async () => {
		if (!selectedBoard) return;
		const element = await pages.current
			.get(selectedBoard.path)
			?.request({ type: "get", id: parent().id });
		if (element) select(selectedBoard, element);
	};
	const selectLayer = async (board: PlacedBoard, id: number, edit: boolean) => {
		const element = await pages.current
			.get(board.path)
			?.request({ type: "get", id });
		if (!element || boardAt(board.path)?.version !== board.version) return;
		select(board, element);
		if (edit && element.text) void editText(board, element);
	};
	const comment = async (text: string) => {
		if (!chat || !selection) return;
		if (chat.composer.getSnapshot().submitting) {
			toast({ title: "Wait for the current message to finish sending." });
			return;
		}
		await saveStyle();
		const board = boardAt(selection.path);
		const element = board && parseElements(board.content)[selection.element.id];
		if (!element || !board || board.version !== selection.version) {
			toast({
				title: "The page changed. Select the element again to comment.",
			});
			return;
		}
		const lines = elementLines(board.content, element);
		const { x, y, width, height } = selection.element;
		const attachment = lineAttachment(
			{
				path: selection.path,
				removed: false,
				...lines,
				source: `${board.title} · <${element.tag}> at ${Math.round(x)}, ${Math.round(y)} · ${Math.round(width)} × ${Math.round(height)}`,
			},
			lines.start,
			"Comment",
			text,
		);
		chat.composer.update({
			attachments: [
				...(chat.composer.getSnapshot().attachments ?? []),
				{
					...attachment,
					_meta: { ...attachment._meta, [PIN]: { x: x + width, y } },
				},
			],
		});
		chat.showSession();
		setCommenting(false);
		setSelection(null);
	};
	const pins = (chat?.attachments ?? []).flatMap((attachment) => {
		const card = lineCard(attachment);
		const at = attachment._meta?.[PIN] as { x: number; y: number } | undefined;
		return card && at ? [{ path: card.path, body: card.body, ...at }] : [];
	});

	const run = (action: () => Promise<unknown>) =>
		action().catch((error) =>
			toast({
				title: "Could not change the design",
				description: errorText(error),
				tone: "error",
			}),
		);
	/** Save implicit positions first. Undoing a drag must restore the board to
	 * its old position, even after its neighbours have acquired coordinates. */
	const place = async (moved?: { path: string; x: number; y: number }) => {
		const positioned = await Promise.all(
			boards.map((board) => {
				const { x, y } = declared(board);
				if (x !== undefined && y !== undefined) return true;
				return change(
					board.path,
					(html) =>
						setArtboard(html, {
							...readArtboard(html, board.name),
							x: board.x,
							y: board.y,
						}),
					{ live: true, mode: "placement", version: board.version },
				);
			}),
		);
		if (!positioned.every(Boolean)) return false;
		if (!moved) return true;
		return change(
			moved.path,
			(html) =>
				setArtboard(html, {
					...readArtboard(html, ""),
					x: moved.x,
					y: moved.y,
				}),
			{ live: true },
		);
	};
	const addArtboard = async (format: Format) => {
		if (!boards.length) return onArtboard(format);
		if (!(await place())) return;
		const right = Math.max(...boards.map((board) => board.x + board.width));
		onArtboard(format, {
			x: right + 120,
			y: Math.min(...boards.map((board) => board.y)),
		});
	};
	// Adding a slide leaves the existing pages (and their positions) untouched.
	const addSlide = async () => {
		if (adding || !current) return;
		setAdding(true);
		try {
			await flush();
			const { width, height } = declared(current);
			const created = await onArtboard({
				id: "01-slide",
				label: "Slide",
				width,
				height,
			});
			if (created) {
				chooseBoard(created);
				setView({ single: true });
				root.current?.focus({ preventScroll: true });
			}
		} finally {
			setAdding(false);
		}
	};
	const duplicate = (board: PlacedBoard) =>
		run(async () => {
			await flush();
			if (!(await place())) return;
			const name = unusedName(board.name, pageNames(design!));
			const { width, height } = declared(board);
			await createFile(
				`${path}/${name}.html`,
				setTitle(
					setArtboard(source(board.path), {
						width,
						height,
						x:
							Math.max(
								...boards
									.filter(
										(item) =>
											item.y < board.y + board.height &&
											item.y + item.height > board.y,
									)
									.map((item) => item.x + item.width),
							) + 120,
						y: board.y,
					}),
					`${board.title} copy`,
				),
			);
			await refresh();
		});
	const download = (board?: PlacedBoard) =>
		run(async () => {
			await flush();
			const page = board
				? await standalone(
						setSpeakerNotes(source(board.path), ""),
						readAssets(path),
					)
				: slideDeck(await exportPages());
			const url = URL.createObjectURL(
				new Blob([page], { type: "text/html;charset=utf-8" }),
			);
			const link = document.createElement("a");
			link.href = url;
			link.download = `${board?.name ?? name}.html`;
			link.click();
			window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
		});
	const exportPages = () => {
		const read = readAssets(path);
		return Promise.all(
			loaded.map(async (board) => ({
				html: await standalone(setSpeakerNotes(source(board.path), ""), read),
				width: board.width,
				height: board.height,
			})),
		);
	};
	const print = () =>
		run(async () => {
			await flush();
			await printPage(printable(await exportPages()));
		});

	const boardDrag = useRef<{ x: number; y: number; scale: number } | null>(
		null,
	);
	const moveBoard = {
		down: (event: ReactPointerEvent<HTMLElement>, board: PlacedBoard) => {
			if (event.button !== 0 || tool === "hand") return;
			const frame = event.currentTarget.closest("[data-artboard]")!;
			boardDrag.current = {
				x: event.clientX,
				y: event.clientY,
				scale: frame.getBoundingClientRect().width / board.width,
			};
			event.currentTarget.setPointerCapture(event.pointerId);
		},
		move: (event: ReactPointerEvent, board: PlacedBoard) => {
			const start = boardDrag.current;
			if (!start) return;
			const x = (event.clientX - start.x) / start.scale;
			const y = (event.clientY - start.y) / start.scale;
			if (offset || Math.hypot(x, y) * start.scale > 3)
				setOffset({ path: board.path, x, y });
		},
		up: async (board: PlacedBoard) => {
			boardDrag.current = null;
			if (offset?.path !== board.path) return;
			await place({
				path: board.path,
				x: board.x + offset.x,
				y: board.y + offset.y,
			});
			setOffset(undefined);
		},
	};

	const onKeyDown = (event: KeyboardEvent) => {
		const target = event.target as Element;
		if (
			event.defaultPrevented ||
			event.nativeEvent.isComposing ||
			target.closest(
				"textarea, select, input:not([type=range], [type=color]), [role=menu]",
			) ||
			(target.closest("button, input") && [" ", "Enter"].includes(event.key))
		)
			return;
		const key = event.key.toLowerCase();
		if (event.metaKey || event.ctrlKey) {
			if (slides && current && key === "enter") {
				event.preventDefault();
				setFullScreen(!event.shiftKey);
				setPresenting(event.shiftKey ? boards[0].path : current.path);
				return;
			}
			if (key !== "z") return;
			event.preventDefault();
			void flush().then(event.shiftKey ? redo : undo);
			return;
		}
		if (event.altKey) return;
		const element = selection?.element;
		const arrow = {
			arrowleft: [-1, 0],
			arrowright: [1, 0],
			arrowup: [0, -1],
			arrowdown: [0, 1],
		}[key];
		const chosen = tools.find((item) => item.key === key);
		if (key === " ") setPanning(true);
		else if (key === "l" && current) showLayers();
		else if (key === "escape") {
			if (chosenTool !== "select") setTool("select");
			else clear();
		} else if (
			view.single &&
			!element &&
			!target.closest('[role="tree"]') &&
			(arrow ||
				key === "pageup" ||
				key === "pagedown" ||
				key === "home" ||
				key === "end")
		) {
			const next =
				key === "home"
					? 0
					: key === "end"
						? boards.length - 1
						: index + (key === "pageup" || arrow?.includes(-1) ? -1 : 1);
			if (boards[next]) navigate(boards[next]);
		} else if (element && arrow) {
			const step = event.shiftKey ? 10 : 1;
			void applyStyle(movedBy(element.style, arrow[0] * step, arrow[1] * step));
		} else if (element && (key === "delete" || key === "backspace"))
			void remove();
		else if (element?.text && selectedBoard && key === "enter")
			void editText(selectedBoard, element);
		else if (chosen) {
			if (chosen.id === "rectangle") setShape("Rectangle");
			setTool(chosen.id);
			if (chosen.id === "comment" && element) setCommenting(true);
		} else return;
		event.preventDefault();
	};

	const [menu, setMenu] = useState<
		"designs" | "artboard" | "export" | "view" | "present" | null
	>(null);
	const [menuAnchor, setMenuAnchor] = useState<HTMLElement | null>(null);
	const menuButton = (name: NonNullable<typeof menu>) => ({
		type: "button" as const,
		"aria-haspopup": "menu" as const,
		"aria-expanded": menu === name,
		onClick: (event: { currentTarget: HTMLElement }) => {
			setMenuAnchor(event.currentTarget);
			setMenu(menu === name ? null : name);
		},
	});
	const item = (
		label: string,
		Icon: LucideIcon,
		action: () => void,
		hint?: string,
		disabled = false,
	) => (
		<MenuItem
			key={label}
			icon={<Icon size={15} />}
			label={label}
			hint={hint}
			disabled={disabled}
			onClick={() => {
				setMenu(null);
				action();
			}}
		/>
	);

	if (presenting && boards.length)
		return (
			<Presenter
				audience={audience}
				fullScreen={fullScreen}
				slides={slides}
				showNotes={presentNotes}
				onNotesChange={setPresentNotes}
				boards={loaded}
				path={presenting}
				assets={design!.assets}
				onPath={setPresenting}
				onClose={() => {
					chooseBoard(presenting);
					setPresenting(null);
					setFullScreen(false);
					setAudience(undefined);
				}}
			/>
		);

	const navigation = {
		boards: loaded,
		current,
		assets: design?.assets ?? 0,
		slides,
		onChoose: (board: (typeof loaded)[number]) => {
			const placed = boards.find((item) => item.path === board.path);
			if (placed) {
				navigate(placed);
				if ((root.current?.clientWidth ?? 0) < 480)
					setView({ thumbnails: false });
			}
		},
	};
	const name = path.split("/").pop()!;
	const selectedElement =
		selection &&
		parseElements(selectedBoard?.content ?? "")[selection.element.id];
	const line =
		selectedElement &&
		elementLines(selectedBoard!.content, selectedElement).start;
	const empty = design && !boards.length;
	const data = design ? dataFiles(design) : [];
	const hud = (
		<div
			data-canvas-hud
			className="absolute bottom-3 left-1/2 z-10 flex -translate-x-1/2 items-center gap-0.5 rounded-xl border border-border-strong bg-bg-elevated p-1 shadow-xl @max-[560px]:bottom-14"
		>
			{tools
				.filter(
					({ id }) =>
						!(desktop && current && (id === "rectangle" || id === "comment")),
				)
				.map(({ id, label, key, icon: Icon }) => (
					<button
						key={id}
						type="button"
						className="toolbar-button"
						title={`${label} (${key.toUpperCase()})`}
						aria-label={label}
						aria-pressed={tool === id}
						onClick={() => {
							setTool(id);
							if (id === "comment" && selection) setCommenting(true);
						}}
					>
						<Icon size={16} />
					</button>
				))}
			{desktop && current && (
				<InsertTools
					shape={shape}
					drawing={tool === "rectangle"}
					onShape={(next) => {
						setShape(next);
						setTool("rectangle");
					}}
					onMedia={(files) => void addMedia(files, current)}
					onTable={() => void insert(current, tableMarkup(current), false)}
				/>
			)}
			{!slides && (
				<button
					{...menuButton("artboard")}
					className="toolbar-button"
					title="Add artboard"
					aria-label="Add artboard"
				>
					<Frame size={16} />
				</button>
			)}
			<span className="toolbar-divider" />
			<button
				type="button"
				className="flex h-8 items-center gap-1.5 rounded-lg bg-bg-active px-2.5 text-[13px] whitespace-nowrap text-fg hover:bg-bg-hover"
				onClick={() =>
					selection
						? setCommenting(true)
						: onAsk(undefined, slides ? [current.path] : undefined)
				}
			>
				<Sparkles size={14} />
				<span
					className={desktop ? "@max-[408px]:sr-only" : "@max-[660px]:sr-only"}
				>
					Ask Wingman
				</span>
			</button>
		</div>
	);

	return (
		<div
			ref={root}
			tabIndex={-1}
			data-design-canvas
			data-single-page={view.single || undefined}
			className="@container/design flex h-full flex-col outline-none!"
			onKeyDown={onKeyDown}
			onKeyUp={(event) => event.key === " " && setPanning(false)}
			onBlur={() => setPanning(false)}
			onPointerDown={(event) => {
				if (
					!(event.target as Element).closest("input, textarea, select, button")
				)
					root.current?.focus({ preventScroll: true });
			}}
			onPaste={(event) => {
				const images = imagesIn(event.clipboardData);
				if (!images.length || !current) return;
				event.preventDefault();
				void addImages(images, current);
			}}
			onDrop={(event) => {
				const images = imagesIn(event.dataTransfer);
				const frame = (event.target as Element).closest("[data-artboard]");
				const board =
					boards.find(
						(item) => item.name === frame?.getAttribute("data-artboard"),
					) ?? current;
				if (!images.length || !board) return;
				event.preventDefault();
				event.stopPropagation();
				const rect = frame?.getBoundingClientRect();
				const scale = rect && rect.width / board.width;
				void addImages(
					images,
					board,
					rect && scale
						? {
								x: (event.clientX - rect.left) / scale,
								y: (event.clientY - rect.top) / scale,
							}
						: undefined,
				);
			}}
		>
			<div className="view-toolbar @container/actions @max-[358px]/design:gap-0 @max-[358px]/design:px-1">
				{desktop && current && !renaming && (
					<>
						<button
							{...menuButton("view")}
							className="flex h-7 shrink-0 items-center gap-1 rounded-md px-1.5 text-[13px] hover:bg-bg-hover aria-expanded:bg-bg-hover"
							aria-label="View"
						>
							View <ChevronDown size={13} className="text-fg-dim" />
						</button>
						{slides && !selection && (
							<button
								type="button"
								aria-label="Add slide"
								title="Add slide"
								className="flex h-7 shrink-0 items-center gap-1 rounded-md px-1.5 text-[13px] hover:bg-bg-hover"
								disabled={adding}
								onClick={() => void addSlide()}
							>
								<Plus size={16} />{" "}
								<span className="@max-[440px]/actions:hidden">Add slide</span>
							</button>
						)}
					</>
				)}
				{renaming ? (
					<TextField
						label="Design name"
						value={name}
						className="w-48"
						onCommit={(name) => void flush().then(() => onRename(name))}
						onDone={() => setRenaming(false)}
					/>
				) : (
					<button
						{...menuButton("designs")}
						title={name}
						aria-label={name}
						className={`flex h-7 min-w-12 max-w-[32%] items-center gap-1 rounded-md px-2 hover:bg-bg-hover ${desktop && current ? "text-fg-dim @max-[500px]/actions:min-w-6 @max-[500px]/actions:px-1" : "-ml-2"}`}
					>
						<span
							className={
								desktop && current
									? "truncate @max-[500px]/actions:hidden"
									: "truncate"
							}
						>
							{name}
						</span>
						{desktop && current && (
							<LayoutGrid size={15} className="@min-[500px]/actions:hidden" />
						)}
						<ChevronDown
							size={13}
							className={`shrink-0 text-fg-dim ${desktop && current ? "@max-[500px]/actions:hidden" : ""}`}
						/>
					</button>
				)}
				<div className="flex-1" />
				{selection &&
					selectedBoard &&
					!editing &&
					!commenting &&
					tool === "select" && (
						<>
							<SelectionBar
								key={selection.path + ":" + selection.element.id}
								element={selection.element}
								onEdit={() => void editText(selectedBoard, selection.element)}
								onStyle={(style) => void applyStyle(style)}
								onComment={() => setCommenting(true)}
							/>
							<div className="flex-1" />
						</>
					)}
				<button
					type="button"
					className="toolbar-button"
					title="Present"
					aria-label="Present"
					disabled={!current}
					onClick={() => setPresenting(current.path)}
				>
					<Play size={15} />
				</button>
				{slides && (
					<button
						{...menuButton("present")}
						className="toolbar-button -ml-1 w-4!"
						title="Presentation options"
						aria-label="Presentation options"
					>
						<ChevronDown size={12} />
					</button>
				)}
				<button
					type="button"
					className="toolbar-button"
					title="Layers (L)"
					aria-label="Layers"
					aria-pressed={panel === "layers"}
					disabled={!current}
					onClick={() => (panel === "layers" ? setPanel(null) : showLayers())}
				>
					<LayersIcon size={15} />
				</button>
				<button
					type="button"
					className="toolbar-button"
					title="Controls and properties"
					aria-label="Controls and properties"
					aria-pressed={panel === "properties"}
					onClick={() => setPanel(panel === "properties" ? null : "properties")}
				>
					<SlidersHorizontal size={15} />
				</button>
				{desktop && current && (
					<button
						type="button"
						className="toolbar-button"
						title="Comment (C)"
						aria-label="Comment"
						aria-pressed={chosenTool === "comment"}
						onClick={() => {
							setTool(chosenTool === "comment" ? "select" : "comment");
							if (selection && chosenTool !== "comment") setCommenting(true);
						}}
					>
						<MessageCircle size={15} />
					</button>
				)}
				<button
					{...menuButton("export")}
					className="toolbar-button"
					title="Export"
					aria-label="Export"
					disabled={!current}
				>
					<Upload size={15} />
				</button>
			</div>
			<FloatingMenu
				open={menu !== null && menu !== "view"}
				onOpenChange={(open) => !open && setMenu(null)}
				reference={menuAnchor}
				placement={menu === "artboard" ? "top" : "bottom-start"}
				label="Design actions"
				className={menuClass}
			>
				{menu === "present" && current && (
					<>
						{item("Full screen", Expand, () => {
							setFullScreen(true);
							setPresenting(current.path);
						})}
						{item("This window", Play, () => setPresenting(current.path))}
						{typeof BroadcastChannel !== "undefined" &&
							item(
								"New window",
								AppWindow,
								() =>
									void run(async () => {
										const id = crypto.randomUUID();
										await openNewWindow(id);
										setAudience(id);
										setPresenting(current.path);
									}),
							)}
						<MenuSeparator />
						{item("From the beginning", Play, () =>
							setPresenting(boards[0].path),
						)}
						<MenuSeparator />
						<button
							type="button"
							role="menuitemcheckbox"
							aria-checked={presentNotes}
							className="flex h-8 w-full items-center gap-2.5 rounded-lg px-2.5 text-[13px] hover:bg-bg-hover"
							onClick={() => {
								setPresentNotes(!presentNotes);
								setMenu(null);
							}}
						>
							<StickyNote size={15} /> Speaker notes{" "}
							<span className="ml-auto text-xs text-fg-dim">
								{presentNotes ? "On" : "Off"}
							</span>
						</button>
					</>
				)}
				{menu === "designs" && (
					<>
						{item("All designs", LayoutGrid, onHome)}
						{inDesigns(path) &&
							item(
								"Rename",
								Pencil,
								() => setRenaming(true),
								undefined,
								!current,
							)}
					</>
				)}
				{menu === "artboard" &&
					[...artboardFormats, ...slideFormats].map((format) =>
						item(
							format.label,
							Frame,
							() => void addArtboard(format),
							`${format.width} × ${format.height}`,
						),
					)}
				{menu === "export" && current && (
					<>
						{item(
							"Build in this project",
							Hammer,
							() =>
								onAsk(
									`Build "${current.title}" in this project. Use its own framework, components and tokens.`,
									[current.path],
								),
							current.name,
						)}
						<MenuSeparator />
						{item("Open in browser", ArrowUpRight, () =>
							window.open(workspaceFilePreviewURL(current.path), "_blank"),
						)}
						{slides && (
							<MenuItem
								icon={<Download size={15} />}
								label="Download slide deck"
								hint={`${boards.length} ${boards.length === 1 ? "slide" : "slides"} · HTML`}
								onClick={() => {
									setMenu(null);
									void download();
								}}
							/>
						)}
						<MenuItem
							icon={<Download size={15} />}
							label={slides ? "Download this slide" : "Download HTML"}
							hint={current.name}
							onClick={() => {
								setMenu(null);
								void download(current);
							}}
						/>
						{!window.shell && (
							<MenuItem
								icon={<Printer size={15} />}
								label="Print or save as PDF"
								hint={
									boards.length > 1 ? `${boards.length} artboards` : undefined
								}
								onClick={() => {
									setMenu(null);
									void print();
								}}
							/>
						)}
					</>
				)}
			</FloatingMenu>
			{!!design?.unreadable.length && (
				<p
					role="status"
					className="border-b border-border-subtle px-3 py-1.5 text-xs text-warning"
				>
					Could not open as text (binary or over 16 MB) —{" "}
					{design.unreadable.join(", ")}
				</p>
			)}
			<div className="relative flex min-h-0 flex-1">
				{view.thumbnails && current && (
					<div className="flex w-[160px] shrink-0 overflow-hidden border-r border-border bg-bg-surface @max-[480px]/design:absolute @max-[480px]/design:inset-y-0 @max-[480px]/design:left-0 @max-[480px]/design:z-20 @max-[480px]/design:shadow-lg">
						<Thumbnails {...navigation} />
					</div>
				)}
				<div data-design-stage className="@container relative min-w-0 flex-1">
					{view.single && !view.thumbnails && boards.length > 1 && (
						<SlideRail {...navigation} />
					)}
					{error && !design ? (
						<p role="alert" className="p-6 text-center text-danger">
							{errorText(error)}
						</p>
					) : empty ? (
						<div className="flex h-full flex-col items-center justify-center gap-1 overflow-y-auto p-6 text-center text-[13px]">
							<div>Nothing here yet</div>
							<p className="mb-5 text-fg-dim">
								{data.length
									? `${data.map((file) => file.name).join(", ")} is ready. Say in the chat what to show.`
									: "Describe it in the chat, or choose a first artboard."}
							</p>
							{!data.length && (
								<div className="flex flex-wrap justify-center gap-2">
									<FormatCards
										formats={artboardFormats}
										onChoose={onArtboard}
									/>
								</div>
							)}
						</div>
					) : (
						<PanZoomCanvas
							left={left}
							top={top}
							width={
								focused?.width ??
								Math.max(
									...boards.map((board) => board.x + board.width - left),
									1,
								)
							}
							height={
								focused?.height ??
								Math.max(
									...boards.map((board) => board.y + board.height - top),
									1,
								)
							}
							fitKey={focused?.path ?? boards.length}
							plain={view.single}
							bottomInset={desktop ? 48 : 0}
							rulers={view.rulers}
							controls={
								desktop
									? menu === "view" &&
										menuAnchor && (
											<CanvasViewMenu
												anchor={menuAnchor}
												onClose={() => setMenu(null)}
												slides={slides}
												view={view}
												onView={setView}
											/>
										)
									: undefined
							}
							dragExclude={tool === "hand" ? undefined : "[data-artboard]"}
							onBackgroundClick={clear}
							hud={hud}
						>
							{boards.map((board, index) => {
								if (view.single && current.path !== board.path) return null;
								const moved = offset?.path === board.path ? offset : undefined;
								return (
									<div
										key={board.path}
										data-artboard={board.name}
										className="absolute"
										style={{
											left: board.x + (moved?.x ?? 0),
											top: board.y + (moved?.y ?? 0),
											width: board.width,
											height: board.height,
										}}
									>
										<div
											data-artboard-header
											className="absolute bottom-full left-0 flex h-8 origin-bottom-left items-center text-[12.5px] text-fg-muted"
											style={{
												width: `calc(${board.width}px * var(--canvas-zoom))`,
												transform: "scale(calc(1 / var(--canvas-zoom)))",
											}}
										>
											{naming?.path === board.path ? (
												<TextField
													label="Artboard name"
													value={board.title}
													className="flex-1"
													onCommit={(title) =>
														void change(
															board.path,
															(html) => setTitle(html, title),
															{ live: true, revision: naming.revision },
														)
													}
													onDone={() => setNaming(null)}
												/>
											) : (
												<button
													type="button"
													className="min-w-0 flex-1 cursor-move truncate rounded text-left aria-pressed:text-info"
													aria-label={`Select ${board.title}, artboard ${index + 1} of ${boards.length}`}
													aria-pressed={
														current.path === board.path &&
														!!(selection || active)
													}
													title={`${board.title} · ${board.path}`}
													onClick={(event) => {
														chooseBoard(board.path);
														if (event.detail === 0) showLayers();
													}}
													onDoubleClick={() => setNaming(board)}
													onPointerDown={(event) =>
														moveBoard.down(event, board)
													}
													onPointerMove={(event) =>
														moveBoard.move(event, board)
													}
													onPointerUp={() => void moveBoard.up(board)}
													onPointerCancel={() => {
														boardDrag.current = null;
														setOffset(undefined);
													}}
												>
													{board.title}
												</button>
											)}
											{!!layouts[board.path]?.problems.length && (
												<button
													type="button"
													className="toolbar-button size-7! text-warning!"
													title={`${layouts[board.path].problems.join("\n")}\n\nAsk Wingman to fix this`}
													aria-label={`Problems in ${board.title}`}
													onClick={() =>
														onAsk(
															`Fix these problems in ${board.path.split("/").pop()}:\n${layouts[
																board.path
															].problems
																.map((problem) => `- ${problem}`)
																.join("\n")}`,
															[board.path],
														)
													}
												>
													<TriangleAlert size={13} />
												</button>
											)}
											<button
												type="button"
												className="toolbar-button size-7!"
												title="Present"
												aria-label={`Present ${board.title}`}
												onClick={() => setPresenting(board.path)}
											>
												<Expand size={13} />
											</button>
											<MoreMenu label={`${board.title} actions`}>
												{(close) => (
													<>
														<MenuItem
															icon={<Sparkles size={15} />}
															label="Ask for more options"
															onClick={() => {
																close();
																onAsk(
																	`Make two more options based on "${board.title}".`,
																	[board.path],
																);
															}}
														/>
														<MenuItem
															icon={<ClipboardCheck size={15} />}
															label="Review artboard"
															onClick={() => {
																close();
																onAsk(
																	`Review "${board.title}" against the brief and the project's design system. Check hierarchy, legibility, layout and interactions. Report specific findings and suggested fixes. Leave files unchanged.`,
																	[board.path],
																);
															}}
														/>
														<MenuItem
															icon={<TextCursorInput size={15} />}
															label="Rename"
															onClick={() => {
																close();
																setNaming(board);
															}}
														/>
														<MenuItem
															icon={<Copy size={15} />}
															label="Duplicate"
															onClick={() => {
																close();
																void duplicate(board);
															}}
														/>
														<MenuItem
															icon={<Code2 size={15} />}
															label="Open source"
															onClick={() => {
																close();
																onOpenFile(board.path);
															}}
														/>
														<MenuItem
															icon={<Trash2 size={15} />}
															label="Delete…"
															danger
															onClick={() => {
																close();
																setDeleting(board);
															}}
														/>
													</>
												)}
											</MoreMenu>
										</div>
										<Artboard
											ref={(handle) => {
												if (handle) pages.current.set(board.path, handle);
												return () => void pages.current.delete(board.path);
											}}
											board={declared(board)}
											fixedHeight={slides}
											assets={design?.assets ?? 0}
											editing={editing?.path === board.path}
											onLayout={(layout, loaded) =>
												void onLayout(board, layout, loaded)
											}
											onText={(id, text, changed) => {
												// A page must not save text that nobody edited.
												if (editing?.path !== board.path || editing.id !== id)
													return;
												setEditing(null);
												root.current?.focus({ preventScroll: true });
												if (changed)
													void change(
														board.path,
														(html) =>
															setContent(html, parseElements(html)[id], text),
														{ live: true, version: editing.version },
													);
											}}
										/>
										{tool !== "hand" && editing?.path !== board.path && (
											<Surface
												board={board}
												height={board.height}
												tool={tool}
												page={() => pages.current.get(board.path)}
												selected={
													selection?.path === board.path
														? selection.element
														: undefined
												}
												selectionRef={setAnchor}
												onSelect={(element) => select(board, element)}
												onEditText={(element) => {
													select(board, element);
													void editText(board, element);
												}}
												onStyle={(style) => void applyStyle(style)}
												onInsert={(box, sized) =>
													void insert(
														board,
														sized
															? shapeMarkup(shape, box)
															: `<p style="position: absolute; left: ${Math.round(box.x)}px; top: ${Math.round(box.y)}px; margin: 0; font-size: 24px">Text</p>`,
														!sized,
													)
												}
											/>
										)}
										{pins
											.filter((pin) => pin.path === board.path)
											.map((pin) => (
												<span
													key={`${pin.x}:${pin.y}:${pin.body}`}
													data-design-pin
													title={pin.body}
													className="absolute flex size-6 origin-bottom-left items-center justify-center rounded-full rounded-bl-none bg-info text-bg"
													style={{
														left: pin.x,
														top: pin.y,
														transform:
															"translateY(-100%) scale(calc(1 / var(--canvas-zoom)))",
													}}
												>
													<MessageCircle size={13} />
												</span>
											))}
									</div>
								);
							})}
						</PanZoomCanvas>
					)}
					{empty && hud}
				</div>
				{panel && design && (
					<aside
						aria-label={panel === "layers" ? "Artboard layers" : "Properties"}
						className="w-60 max-w-[55%] shrink-0 overflow-y-auto border-l border-border-subtle"
					>
						{panel === "layers" && current ? (
							<Layers
								key={current.path}
								boards={boards}
								board={current}
								selected={selection?.element.id}
								onBoard={chooseBoard}
								onSelect={(id, edit) => void selectLayer(current, id, edit)}
								onExit={() => {
									setPanel(null);
									root.current?.focus({ preventScroll: true });
								}}
							/>
						) : selection && selectedBoard && line ? (
							<ElementInspector
								element={selection.element}
								location={`${selection.path}:${line}`}
								canSelectParent={parent().tag !== "body"}
								onStyle={(style) => void applyStyle(style)}
								onParent={() => void selectParent()}
								onSource={() => onOpenFile(selection.path, line)}
								onDelete={() => void remove()}
							/>
						) : (
							<DesignInspector
								design={design}
								drafts={tweaks}
								onTweak={applyTweak}
								onAskTweaks={() =>
									onAsk(
										"Add controls for the values that change the look most.",
									)
								}
								onOpenFile={onOpenFile}
								onSystem={onSystem}
								onImport={onImport}
							/>
						)}
					</aside>
				)}
			</div>
			{slides && current && view.notes && (
				<SpeakerNotes
					key={current.path}
					board={current}
					draft={notesDrafts[current.path]}
					setDraft={(next) =>
						setNotesDrafts((prev) => ({ ...prev, [current.path]: next }))
					}
					onSave={(text, revision) =>
						change(current.path, (html) => setSpeakerNotes(html, text), {
							revision,
							live: true,
						})
					}
					onClose={() => setView({ notes: false })}
				/>
			)}
			<Dialog
				open={deleting !== null}
				title="Delete artboard?"
				description={deleting ? `${deleting.path} will be deleted.` : undefined}
				onClose={() => setDeleting(null)}
			>
				<button
					type="button"
					className={dialogButtonClass}
					onClick={() => setDeleting(null)}
				>
					Cancel
				</button>
				<button
					type="button"
					className={`${dialogButtonClass} border-danger/40 text-danger hover:bg-danger/10`}
					onClick={() => {
						const board = deleting!;
						setDeleting(null);
						clear();
						void run(async () => {
							await flush();
							try {
								await deleteArtboard(board);
							} catch (error) {
								if (!isWorkspaceFileConflict(error)) throw error;
								toast({
									title: "The file changed, so the artboard was not deleted.",
								});
							} finally {
								await refresh();
							}
						});
					}}
				>
					Delete
				</button>
			</Dialog>
			{selection && !editing && commenting && (
				<CommentForm
					key={`${selection.path}:${selection.element.id}`}
					anchor={anchor}
					onSubmit={(text) => void comment(text)}
					onClose={() => setCommenting(false)}
				/>
			)}
		</div>
	);
}
