import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	ChevronDown,
	ChevronRight,
	ClipboardCopy,
	ClipboardPaste,
	Copy,
	FileText,
	Folder,
	FolderPlus,
	FolderSearch,
	Pencil,
	Scissors,
	Trash2,
} from "lucide-react";
import {
	useCallback,
	useEffect,
	useImperativeHandle,
	useMemo,
	useRef,
	useState,
	type Ref,
} from "react";
import {
	copyWorkspaceFile,
	createWorkspaceFile,
	deleteWorkspaceFile,
	getAbsoluteWorkspacePath,
	isWorkspaceFileConflict,
	fileQueries,
	moveWorkspaceFile,
	revealWorkspaceFile,
} from "../api/files";
import { gitStatusQuery } from "../api/git";
import { queryKeys } from "../api/query";
import type { FileEntry, GitFileStatus } from "../types/protocol";
import type { TabDisposition } from "../types/tabs";
import { useAddFiles } from "../hooks/useAddFiles";
import { workspaceClient } from "../state/workspaceClient";
import { beginFileDrag, bringsFiles, droppedItems } from "../utils/fileDrag";
import { Dialog, dialogButtonClass, useToast } from "./ui/Feedback";
import { FileIcon } from "./ui/FileIcon";
import {
	FloatingMenu,
	menuClass,
	MenuItem,
	MenuSeparator,
} from "./ui/Floating";

export interface FileTreeHandle {
	collapseAll: () => void;
}

interface Props {
	ref?: Ref<FileTreeHandle>;
	sessionDirectory?: string;
	currentPath?: string;
	onFileSelect: (path: string, disposition?: TabDisposition) => void;
	onFileMove?: (from: string, to: string) => void;
	platform?: string;
}

interface TreeNode extends FileEntry {
	children?: TreeNode[];
	expanded?: boolean;
	loaded?: boolean;
}

interface MenuState {
	x: number;
	y: number;
	node: TreeNode | null;
}

interface CreateState {
	parent: string;
}

interface FileClipboard {
	path: string;
	directory: boolean;
	operation: "copy" | "cut";
}

const dropTargetClass =
	"bg-accent/10 outline-2 -outline-offset-2 outline-dashed outline-accent";

async function pasteClipboard(
	clipboard: FileClipboard,
	parent: string,
	initialTo: string,
) {
	const sourceName = baseName(clipboard.path);
	let destination = initialTo;
	for (let attempt = 0; attempt <= 50; attempt++) {
		if (clipboard.operation === "copy" && attempt > 0) {
			const name = copiedName(sourceName, clipboard.directory, attempt);
			destination = parent ? `${parent}/${name}` : name;
		}
		try {
			await (clipboard.operation === "cut"
				? moveWorkspaceFile(clipboard.path, destination)
				: copyWorkspaceFile(clipboard.path, destination));
			return destination;
		} catch (error) {
			if (
				clipboard.operation !== "copy" ||
				!isWorkspaceFileConflict(error) ||
				attempt >= 50
			)
				throw error;
		}
	}
	return destination;
}

export function FileTree({
	ref,
	sessionDirectory,
	currentPath,
	onFileSelect,
	onFileMove,
	platform,
}: Props) {
	const toast = useToast();
	const queryClient = useQueryClient();
	const [nodes, setNodes] = useState<TreeNode[]>([]);
	const [menu, setMenu] = useState<MenuState | null>(null);
	const [renaming, setRenaming] = useState<string | null>(null);
	const [renameValue, setRenameValue] = useState("");
	const [creating, setCreating] = useState<CreateState | null>(null);
	const [createValue, setCreateValue] = useState("");
	const [fileClipboard, setFileClipboard] = useState<FileClipboard | null>(
		null,
	);
	const [focusedPath, setFocusedPath] = useState<string | null>(null);
	const [deleteTarget, setDeleteTarget] = useState<TreeNode | null>(null);
	const [dropFolder, setDropFolder] = useState<string | null>(null);
	const addFiles = useAddFiles();
	const nodesRef = useRef(nodes);
	const refreshRef = useRef(0);
	const renameSubmittingRef = useRef(false);
	const renameCanceledRef = useRef(false);
	const createSubmittingRef = useRef(false);
	const createCanceledRef = useRef(false);
	useEffect(() => {
		nodesRef.current = nodes;
	});

	const rootQuery = useQuery(fileQueries.tree("", sessionDirectory));
	const changed = useQuery({ ...gitStatusQuery, enabled: !sessionDirectory })
		.data?.files;
	const colors = useMemo(() => gitColors(changed ?? []), [changed]);
	useImperativeHandle(ref, () => ({
		collapseAll: () => {
			refreshRef.current++;
			setNodes(collapseNodes);
		},
	}));

	const asTreeNodes = useCallback((files: FileEntry[]): TreeNode[] => {
		return [...files]
			.sort((a, b) => {
				if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1;
				return a.name.localeCompare(b.name);
			})
			.map((f) => ({ ...f, expanded: false, loaded: false }));
	}, []);
	const loadDir = useCallback(
		async (dirPath: string): Promise<TreeNode[]> =>
			asTreeNodes(
				await queryClient.fetchQuery(
					fileQueries.tree(dirPath, sessionDirectory),
				),
			),
		[asTreeNodes, queryClient, sessionDirectory],
	);

	const rebuild = useCallback(
		async (root: TreeNode[]) => {
			const request = ++refreshRef.current;
			const refreshLevel = async (
				fresh: TreeNode[],
				prev: TreeNode[],
			): Promise<TreeNode[]> => {
				const prevByPath = new Map(prev.map((n) => [n.path, n]));
				const result: TreeNode[] = [];
				for (const f of fresh) {
					const old = prevByPath.get(f.path);
					if (old?.is_dir && old.expanded && old.loaded && old.children) {
						const newChildren = await refreshLevel(
							await loadDir(f.path),
							old.children,
						);
						result.push({
							...f,
							expanded: true,
							loaded: true,
							children: newChildren,
						});
					} else {
						result.push({ ...f, expanded: false, loaded: false });
					}
				}
				return result;
			};
			try {
				const next = await refreshLevel(root, nodesRef.current);
				if (refreshRef.current === request) setNodes(next);
			} catch (error) {
				if (refreshRef.current !== request) return;
				toast({
					title: "Could not refresh files",
					description: String(error),
					tone: "error",
				});
			}
		},
		[loadDir, toast],
	);

	useEffect(() => {
		if (!rootQuery.data) return;
		void rebuild(asTreeNodes(rootQuery.data));
	}, [asTreeNodes, rebuild, rootQuery.data, rootQuery.dataUpdatedAt]);
	useEffect(() => {
		if (!rootQuery.error) return;
		toast({
			title: "Could not refresh files",
			description:
				rootQuery.error instanceof Error
					? rootQuery.error.message
					: String(rootQuery.error),
			tone: "error",
		});
	}, [rootQuery.error, toast]);

	const refresh = async () => {
		await queryClient.invalidateQueries({ queryKey: queryKeys.files.all });
	};

	const toggleDir = async (path: string) => {
		refreshRef.current++;
		const target = findNode(nodesRef.current, path);
		if (!target?.is_dir) return;
		if (target.loaded) {
			setNodes((current) =>
				updateNode(current, path, (node) => ({
					...node,
					expanded: !node.expanded,
				})),
			);
			return;
		}

		let children: TreeNode[];
		try {
			children = await loadDir(path);
		} catch (error) {
			toast({
				title: "Could not open folder",
				description: String(error),
				tone: "error",
			});
			return;
		}
		setNodes((current) =>
			updateNode(current, path, (node) =>
				node.loaded
					? { ...node, expanded: true }
					: { ...node, expanded: true, loaded: true, children },
			),
		);
	};

	const beginRename = (node: TreeNode) => {
		setMenu(null);
		requestAnimationFrame(() => {
			renameCanceledRef.current = false;
			setRenaming(node.path);
			setRenameValue(node.name);
		});
	};

	const commitRename = async (node: TreeNode) => {
		if (renameSubmittingRef.current) return;
		if (renameCanceledRef.current) {
			renameCanceledRef.current = false;
			return;
		}
		const newName = renameValue.trim();
		setRenaming(null);
		if (!newName || newName === node.name) return;
		if (newName.includes("/") || newName.includes("\\")) return;

		const parent = node.path.includes("/")
			? node.path.slice(0, node.path.lastIndexOf("/"))
			: "";
		const to = parent ? `${parent}/${newName}` : newName;

		renameSubmittingRef.current = true;
		try {
			await moveWorkspaceFile(node.path, to);
			setFileClipboard((current) =>
				current
					? { ...current, path: movePath(current.path, node.path, to) }
					: current,
			);
			if (onFileMove) onFileMove(node.path, to);
			await refresh();
		} catch (error) {
			toast({
				title: "Rename failed",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
		}
		renameSubmittingRef.current = false;
	};

	const beginCreate = async (node: TreeNode | null) => {
		setMenu(null);
		const parent = containingDirectory(node);

		const expandPath = node?.is_dir && !node.expanded ? node.path : null;
		try {
			if (expandPath !== null) await toggleDir(expandPath);
		} catch (error) {
			toast({
				title: "Could not load folder",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
			return;
		}

		requestAnimationFrame(() => {
			setCreateValue("");
			createCanceledRef.current = false;
			setCreating({ parent });
		});
	};

	const commitCreate = async (target: CreateState) => {
		if (createSubmittingRef.current) return;
		if (createCanceledRef.current) {
			createCanceledRef.current = false;
			return;
		}
		const name = createValue.trim();
		if (!name) {
			setCreating(null);
			return;
		}
		if (
			name === "." ||
			name === ".." ||
			name.includes("/") ||
			name.includes("\\")
		) {
			toast({
				title: `Invalid folder name`,
				description: "Enter a name without path separators.",
				tone: "error",
			});
			return;
		}

		const filePath = target.parent ? `${target.parent}/${name}` : name;
		createSubmittingRef.current = true;
		try {
			await createWorkspaceFile(filePath, { directory: true });
			setCreating(null);
			await refresh();
		} catch (error) {
			toast({
				title: `Could not create folder`,
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
		}
		createSubmittingRef.current = false;
	};

	const requestDelete = (node: TreeNode) => {
		setMenu(null);
		setDeleteTarget(node);
	};

	const confirmDelete = async () => {
		const node = deleteTarget;
		if (!node) return;
		try {
			await deleteWorkspaceFile(node.path);
		} catch (error) {
			toast({
				title: "Delete failed",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
			return;
		}
		setFileClipboard((current) =>
			current && isSameOrChild(current.path, node.path) ? null : current,
		);
		setDeleteTarget(null);
		await refresh();
	};

	const handleDuplicate = async (node: TreeNode) => {
		setMenu(null);
		const dot = node.is_dir ? -1 : node.name.lastIndexOf(".");
		const stem = dot > 0 ? node.name.slice(0, dot) : node.name;
		const ext = dot > 0 ? node.name.slice(dot) : "";
		const parent = node.path.includes("/")
			? node.path.slice(0, node.path.lastIndexOf("/"))
			: "";

		for (let i = 1; i <= 50; i++) {
			const suffix = i === 1 ? " copy" : ` copy ${i}`;
			const candidate = `${stem}${suffix}${ext}`;
			const to = parent ? `${parent}/${candidate}` : candidate;
			try {
				await copyWorkspaceFile(node.path, to);
				await refresh();
				return;
			} catch (error) {
				if (isWorkspaceFileConflict(error)) continue;
				toast({
					title: "Duplicate failed",
					description: error instanceof Error ? error.message : String(error),
					tone: "error",
				});
				return;
			}
		}
		toast({
			title: "Duplicate failed",
			description: "Too many copies already exist.",
			tone: "error",
		});
	};

	const handleCopyPath = async (node: TreeNode, relative: boolean) => {
		setMenu(null);
		try {
			let value = node.path;
			if (!relative) {
				value = await getAbsoluteWorkspacePath(node.path);
			}
			await navigator.clipboard.writeText(value);
		} catch (error) {
			toast({
				title: "Copy path failed",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
		}
	};

	const handleReveal = async (node: TreeNode) => {
		setMenu(null);
		try {
			await revealWorkspaceFile(node.path);
		} catch (error) {
			toast({
				title: "Could not reveal path",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
		}
	};

	const handleCut = (node: TreeNode) => {
		setMenu(null);
		setFileClipboard({
			path: node.path,
			directory: node.is_dir,
			operation: "cut",
		});
	};

	const handleCopy = (node: TreeNode) => {
		setMenu(null);
		setFileClipboard({
			path: node.path,
			directory: node.is_dir,
			operation: "copy",
		});
	};

	const handlePaste = async (node: TreeNode | null) => {
		setMenu(null);
		const clipboard = fileClipboard;
		if (!clipboard) return;

		const parent = containingDirectory(node);
		const sourcePath = clipboard.path;
		const sourceName = baseName(sourcePath);
		const initialTo = parent ? `${parent}/${sourceName}` : sourceName;
		if (clipboard.operation === "cut" && initialTo === sourcePath) {
			setFileClipboard(null);
			return;
		}
		if (clipboard.directory && isSameOrChild(parent, sourcePath)) {
			toast({
				title: "Paste failed",
				description: `A folder cannot be ${clipboard.operation === "cut" ? "moved" : "copied"} into itself.`,
				tone: "error",
			});
			return;
		}

		try {
			const destination = await pasteClipboard(clipboard, parent, initialTo);
			if (clipboard.operation === "cut") {
				if (onFileMove) onFileMove(sourcePath, destination);
				setFileClipboard(null);
			}
			await refresh();
		} catch (error) {
			toast({
				title: "Paste failed",
				description: error instanceof Error ? error.message : String(error),
				tone: "error",
			});
		}
	};

	const folderAt = (target: EventTarget) => {
		const row = (target as Element).closest<HTMLElement>("[data-tree-path]");
		return containingDirectory(
			findNode(nodes, row?.dataset.treePath ?? "") ?? null,
		);
	};

	const handleDrop = async (event: React.DragEvent) => {
		setDropFolder(null);
		if (!bringsFiles(event.dataTransfer)) return;
		event.preventDefault();
		const folder = folderAt(event.target);
		const items = droppedItems(event.dataTransfer);
		const node = findNode(nodes, folder);
		// Open the folder first: a tree that is being refreshed drops the result.
		if (node && !node.expanded) await toggleDir(folder).catch(() => {});
		const added = await addFiles(items, folder);
		if (added.length === 1 && !items[0].entry?.isDirectory)
			onFileSelect(added[0]);
	};

	const focusTreePath = (path: string) => {
		setFocusedPath(path);
		requestAnimationFrame(() =>
			document
				.querySelector<HTMLElement>(`[data-tree-path="${CSS.escape(path)}"]`)
				?.focus(),
		);
	};

	const handleTreeKey = (event: React.KeyboardEvent, node: TreeNode) => {
		if (event.target !== event.currentTarget || event.nativeEvent.isComposing)
			return;
		const visible = flattenVisible(nodes);
		const index = visible.findIndex((item) => item.node.path === node.path);
		if (event.key === "ArrowDown" || event.key === "ArrowUp") {
			event.preventDefault();
			const offset = event.key === "ArrowDown" ? 1 : -1;
			const next =
				visible[Math.max(0, Math.min(visible.length - 1, index + offset))];
			if (next) focusTreePath(next.node.path);
			return;
		}
		if (event.key === "ArrowRight" && node.is_dir) {
			event.preventDefault();
			if (!node.expanded) void toggleDir(node.path);
			else if (node.children?.[0]) focusTreePath(node.children[0].path);
			return;
		}
		if (event.key === "ArrowLeft") {
			event.preventDefault();
			if (node.is_dir && node.expanded) void toggleDir(node.path);
			else {
				const current = visible[index];
				const parent = [...visible.slice(0, index)]
					.reverse()
					.find((item) => item.depth === current.depth - 1);
				if (parent) focusTreePath(parent.node.path);
			}
			return;
		}
		if (event.key === "Enter" || event.key === " ") {
			event.preventDefault();
			if (node.is_dir) void toggleDir(node.path);
			else
				onFileSelect(
					node.path,
					event.ctrlKey || event.metaKey ? "keep" : "preview",
				);
			return;
		}
		if (sessionDirectory) return;
		if (
			event.key === "ContextMenu" ||
			(event.shiftKey && event.key === "F10")
		) {
			event.preventDefault();
			const rect = event.currentTarget.getBoundingClientRect();
			setMenu({ x: rect.left + 24, y: rect.bottom, node });
		}
	};

	const renderCreateInput = (target: CreateState, depth: number) => (
		<div
			className="flex h-7 items-center gap-2 pr-2 text-[13px]"
			style={{ paddingLeft: 8 + depth * 16 }}
			role="treeitem"
			aria-level={depth + 1}
		>
			<span className="flex w-3.5 shrink-0 justify-center text-fg-dim">
				<Folder size={14} />
			</span>
			<input
				autoFocus
				autoCapitalize="none"
				autoComplete="off"
				autoCorrect="off"
				spellCheck={false}
				value={createValue}
				onChange={(event) => setCreateValue(event.target.value)}
				onKeyDown={(event) => {
					if (event.nativeEvent.isComposing) return;
					if (event.key === "Enter") void commitCreate(target);
					else if (event.key === "Escape") {
						createCanceledRef.current = true;
						setCreating(null);
					}
				}}
				onBlur={() => void commitCreate(target)}
				aria-label={`New folder name${target.parent ? ` in ${target.parent}` : " in workspace"}`}
				className="min-w-0 flex-1 rounded border border-border-strong bg-bg-surface px-1 text-[13px] text-fg outline-none"
			/>
		</div>
	);

	const renderNodes = (items: TreeNode[], depth: number) => {
		return items.map((node, index) => {
			const isRenaming = renaming === node.path;
			const color = colors.get(node.path);
			return (
				<div key={node.path}>
					<div
						className={`flex h-7 cursor-pointer items-center gap-2 rounded-lg pr-2 text-[13px] whitespace-nowrap text-fg select-none hover:bg-bg-surface aria-selected:bg-bg-hover ${fileClipboard?.operation === "cut" && fileClipboard.path === node.path ? "opacity-50" : ""} ${dropFolder === node.path ? dropTargetClass : ""}`}
						style={{ paddingLeft: 8 + depth * 16 }}
						draggable={!sessionDirectory && !node.is_dir && !isRenaming}
						onDragStart={(e) => {
							if (sessionDirectory) return e.preventDefault();
							beginFileDrag(e.dataTransfer, node.path);
						}}
						onClick={() => {
							if (isRenaming) return;
							if (node.is_dir) {
								toggleDir(node.path);
							} else {
								onFileSelect(node.path);
							}
						}}
						onDoubleClick={() => {
							if (!isRenaming && !node.is_dir) {
								onFileSelect(node.path, "keep");
							}
						}}
						onContextMenu={(e) => {
							e.preventDefault();
							e.stopPropagation();
							if (sessionDirectory) return;
							setMenu({ x: e.clientX, y: e.clientY, node });
						}}
						title={node.name}
						role="treeitem"
						aria-level={depth + 1}
						aria-selected={node.path === currentPath}
						aria-expanded={node.is_dir ? !!node.expanded : undefined}
						tabIndex={
							focusedPath === node.path ||
							(!focusedPath && depth === 0 && index === 0)
								? 0
								: -1
						}
						data-tree-path={node.path}
						onFocus={() => setFocusedPath(node.path)}
						onKeyDown={(event) => handleTreeKey(event, node)}
					>
						{node.is_dir ? (
							node.expanded ? (
								<ChevronDown size={14} className="shrink-0 text-fg-muted" />
							) : (
								<ChevronRight size={14} className="shrink-0 text-fg-muted" />
							)
						) : (
							<FileIcon path={node.path} />
						)}
						{isRenaming ? (
							<input
								autoFocus
								autoCapitalize="none"
								autoComplete="off"
								autoCorrect="off"
								spellCheck={false}
								value={renameValue}
								aria-label={`Rename ${node.name}`}
								onChange={(e) => setRenameValue(e.target.value)}
								onClick={(e) => e.stopPropagation()}
								onKeyDown={(e) => {
									if (e.nativeEvent.isComposing) return;
									if (e.key === "Enter") commitRename(node);
									else if (e.key === "Escape") {
										renameCanceledRef.current = true;
										setRenaming(null);
									}
								}}
								onBlur={() => commitRename(node)}
								className="min-w-0 flex-1 rounded border border-border-strong bg-bg-surface px-1 text-[13px] text-fg outline-none"
							/>
						) : (
							<span className={`min-w-0 flex-1 truncate ${color ?? ""}`}>
								{node.name}
							</span>
						)}
						{node.is_dir && color && (
							<span
								aria-hidden="true"
								className={`size-1.5 shrink-0 rounded-full bg-current ${color}`}
							/>
						)}
					</div>
					{node.expanded && node.children && (
						<div role="group">
							{creating?.parent === node.path &&
								renderCreateInput(creating, depth + 1)}
							{renderNodes(node.children, depth + 1)}
						</div>
					)}
				</div>
			);
		});
	};

	return (
		<div
			className={`relative min-h-0 flex-1 overflow-y-auto rounded-lg px-1.5 pb-1.5 ${dropFolder === "" ? dropTargetClass : ""}`}
			role="tree"
			aria-label="Workspace files"
			onDragOver={(event) => {
				if (sessionDirectory || !bringsFiles(event.dataTransfer)) return;
				event.preventDefault();
				event.dataTransfer.dropEffect = "copy";
				setDropFolder(folderAt(event.target));
			}}
			onDragLeave={(event) => {
				if (!event.currentTarget.contains(event.relatedTarget as Node))
					setDropFolder(null);
			}}
			onDrop={sessionDirectory ? undefined : (event) => void handleDrop(event)}
			onContextMenu={(event) => {
				if ((event.target as Element).closest("[data-tree-path]")) return;
				event.preventDefault();
				if (sessionDirectory) return;
				setMenu({ x: event.clientX, y: event.clientY, node: null });
			}}
		>
			{sessionDirectory && !rootQuery.data?.length && (
				<div role="status" className="px-2 py-3 text-[13px] text-fg-muted">
					{rootQuery.isPending
						? "Loading files…"
						: rootQuery.error
							? "Folder unavailable"
							: "Empty folder"}
				</div>
			)}
			{creating?.parent === "" && renderCreateInput(creating, 0)}
			{renderNodes(nodes, 0)}
			{!sessionDirectory && menu && (
				<ContextMenu
					menu={menu}
					onClose={() => setMenu(null)}
					onOpen={() => {
						setMenu(null);
						if (menu.node) onFileSelect(menu.node.path, "keep");
					}}
					onNewFolder={() => void beginCreate(menu.node)}
					onRename={() => menu.node && beginRename(menu.node)}
					onDuplicate={() => menu.node && handleDuplicate(menu.node)}
					onCopyPath={() => menu.node && void handleCopyPath(menu.node, false)}
					onCopyRelativePath={() =>
						menu.node && void handleCopyPath(menu.node, true)
					}
					onReveal={() => menu.node && void handleReveal(menu.node)}
					platform={platform}
					onCut={() => menu.node && handleCut(menu.node)}
					onCopy={() => menu.node && handleCopy(menu.node)}
					onPaste={() => void handlePaste(menu.node)}
					canPaste={fileClipboard !== null}
					onDelete={() => menu.node && requestDelete(menu.node)}
				/>
			)}
			<Dialog
				open={deleteTarget !== null}
				title={`Delete ${deleteTarget?.is_dir ? "folder" : "file"}?`}
				description={
					deleteTarget
						? `“${deleteTarget.name}” will be permanently deleted.`
						: undefined
				}
				onClose={() => setDeleteTarget(null)}
			>
				<button
					type="button"
					className={dialogButtonClass}
					onClick={() => setDeleteTarget(null)}
				>
					Cancel
				</button>
				<button
					type="button"
					className={`${dialogButtonClass} border-danger/40 text-danger hover:bg-danger/10`}
					onClick={() => void confirmDelete()}
				>
					Delete
				</button>
			</Dialog>
		</div>
	);
}

function gitColors(files: GitFileStatus[]): Map<string, string> {
	const colors = new Map<string, string>();
	for (const file of files) {
		const added =
			!file.conflict &&
			(file.worktree_status === "?" || file.index_status === "A");
		const color = added ? "text-git-added" : "text-git-modified";
		colors.set(file.path, color);
		// A folder looks new only while everything that changed in it is.
		for (
			let slash = file.path.lastIndexOf("/");
			slash > 0;
			slash = file.path.lastIndexOf("/", slash - 1)
		) {
			const folder = file.path.slice(0, slash);
			if (!added || !colors.has(folder)) colors.set(folder, color);
		}
	}
	return colors;
}

function collapseNodes(nodes: TreeNode[]): TreeNode[] {
	return nodes.map((node) =>
		node.is_dir
			? {
					...node,
					expanded: false,
					children: node.children && collapseNodes(node.children),
				}
			: node,
	);
}

function flattenVisible(
	nodes: TreeNode[],
	depth = 0,
): Array<{ node: TreeNode; depth: number }> {
	const result: Array<{ node: TreeNode; depth: number }> = [];
	for (const node of nodes) {
		result.push({ node, depth });
		if (node.is_dir && node.expanded && node.children) {
			result.push(...flattenVisible(node.children, depth + 1));
		}
	}
	return result;
}

function findNode(nodes: TreeNode[], path: string): TreeNode | undefined {
	for (const node of nodes) {
		if (node.path === path) return node;
		const child = node.children && findNode(node.children, path);
		if (child) return child;
	}
}

function updateNode(
	nodes: TreeNode[],
	path: string,
	update: (node: TreeNode) => TreeNode,
): TreeNode[] {
	return nodes.map((node) => {
		if (node.path === path) return update(node);
		return node.children
			? { ...node, children: updateNode(node.children, path, update) }
			: node;
	});
}

function containingDirectory(node: TreeNode | null): string {
	if (node?.is_dir) return node.path;
	if (!node) return "";
	const slash = node.path.lastIndexOf("/");
	return slash < 0 ? "" : node.path.slice(0, slash);
}

function baseName(path: string): string {
	return path.slice(path.lastIndexOf("/") + 1);
}

function isSameOrChild(path: string, parent: string): boolean {
	return path === parent || path.startsWith(`${parent}/`);
}

function movePath(path: string, from: string, to: string): string {
	return isSameOrChild(path, from) ? `${to}${path.slice(from.length)}` : path;
}

function copiedName(name: string, directory: boolean, attempt: number): string {
	const dot = directory ? -1 : name.lastIndexOf(".");
	const stem = dot > 0 ? name.slice(0, dot) : name;
	const extension = dot > 0 ? name.slice(dot) : "";
	const suffix = attempt === 1 ? " copy" : ` copy ${attempt}`;
	return `${stem}${suffix}${extension}`;
}

function revealLabel(platform?: string): string {
	const value = (platform || navigator.platform).toLowerCase();
	if (value.includes("darwin") || value.includes("mac")) {
		return "Reveal in Finder";
	}
	if (value.includes("win")) return "Reveal in Explorer";
	return "Reveal in File Manager";
}

interface ContextMenuProps {
	menu: MenuState;
	onClose: () => void;
	onOpen: () => void;
	onNewFolder: () => void;
	onRename: () => void;
	onDuplicate: () => void;
	onCopyPath: () => void;
	onCopyRelativePath: () => void;
	onReveal: () => void;
	platform?: string;
	onCut: () => void;
	onCopy: () => void;
	onPaste: () => void;
	canPaste: boolean;
	onDelete: () => void;
}

function ContextMenu({
	menu,
	onClose,
	onOpen,
	onNewFolder,
	onRename,
	onDuplicate,
	onCopyPath,
	onCopyRelativePath,
	onReveal,
	platform,
	onCut,
	onCopy,
	onPaste,
	canPaste,
	onDelete,
}: ContextMenuProps) {
	const isDir = menu.node?.is_dir ?? true;
	return (
		<FloatingMenu
			open
			onOpenChange={(open) => !open && onClose()}
			reference={{ x: menu.x, y: menu.y }}
			label={menu.node ? `Actions for ${menu.node.name}` : "Workspace actions"}
			className={menuClass}
		>
			{menu.node && !isDir && (
				<MenuItem icon={<FileText size={15} />} label="Open" onClick={onOpen} />
			)}
			{isDir && (
				<>
					<MenuItem
						icon={<FolderPlus size={15} />}
						label="New Folder…"
						onClick={onNewFolder}
					/>
				</>
			)}
			<MenuSeparator />
			{menu.node && (
				<MenuItem icon={<Scissors size={15} />} label="Cut" onClick={onCut} />
			)}
			{menu.node && (
				<MenuItem
					icon={<ClipboardCopy size={15} />}
					label="Copy"
					onClick={onCopy}
				/>
			)}
			<MenuItem
				icon={<ClipboardPaste size={15} />}
				label="Paste"
				onClick={onPaste}
				disabled={!canPaste}
			/>
			{menu.node && (
				<MenuItem
					icon={<Copy size={15} />}
					label="Duplicate"
					onClick={onDuplicate}
				/>
			)}
			{menu.node && (
				<MenuItem
					icon={<Copy size={15} />}
					label="Copy Path"
					onClick={onCopyPath}
				/>
			)}
			{menu.node && (
				<MenuItem
					icon={<Copy size={15} />}
					label="Copy Relative Path"
					onClick={onCopyRelativePath}
				/>
			)}
			{menu.node && !workspaceClient().scope.device && (
				<MenuItem
					icon={<FolderSearch size={15} />}
					label={revealLabel(platform)}
					onClick={onReveal}
				/>
			)}
			{menu.node && (
				<MenuItem
					icon={<Pencil size={15} />}
					label="Rename"
					onClick={onRename}
				/>
			)}
			{menu.node && (
				<>
					<MenuSeparator />
					<MenuItem
						icon={<Trash2 size={15} />}
						label="Delete"
						onClick={onDelete}
						danger
					/>
				</>
			)}
		</FloatingMenu>
	);
}
