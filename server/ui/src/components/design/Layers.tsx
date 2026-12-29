import { ChevronDown, ChevronRight, Image, Square, Type } from "lucide-react";
import { useRef, useState, type KeyboardEvent } from "react";
import type { Board } from "../../state/designFolder";
import { layers, type Layer } from "../../state/designSource";

/** A single Tab stop. Arrow keys explore the hierarchy without changing the
 * selection, so users can compare layer names before choosing one. */
export function Layers({
	boards,
	board,
	selected,
	onBoard,
	onSelect,
	onExit,
}: {
	boards: Board[];
	board: Board;
	selected?: number;
	onBoard: (path: string) => void;
	onSelect: (id: number, edit: boolean) => void;
	onExit: () => void;
}) {
	const tree = useRef<HTMLDivElement>(null);
	const [cursor, setCursor] = useState<number>();
	const [collapsed, setCollapsed] = useState(new Set<number>());
	const hidden = new Set<number>();
	const rows = layers(board.content).filter((layer) => {
		if (hidden.has(layer.parent) || collapsed.has(layer.parent)) {
			hidden.add(layer.id);
			return false;
		}
		return true;
	});
	const current =
		rows.find((row) => row.id === cursor) ??
		rows.find((row) => row.id === selected) ??
		rows[0];
	const toggle = (id: number) => {
		const next = new Set(collapsed);
		if (next.has(id)) next.delete(id);
		else next.add(id);
		setCollapsed(next);
	};
	const move = (event: KeyboardEvent, layer: Layer, index: number) => {
		const open = layer.children && !collapsed.has(layer.id);
		let next: Layer | undefined;
		switch (event.key) {
			case "Home":
				next = rows[0];
				break;
			case "End":
				next = rows.at(-1);
				break;
			case "ArrowUp":
				next = rows[index - 1];
				break;
			case "ArrowDown":
				next = rows[index + 1];
				break;
			case "ArrowRight":
				if (open) next = rows[index + 1];
				else if (layer.children) toggle(layer.id);
				break;
			case "ArrowLeft":
				if (open) toggle(layer.id);
				else next = rows.find((row) => row.id === layer.parent);
				break;
			case "Escape":
				onExit();
				break;
			case " ":
			case "Enter":
				onSelect(layer.id, event.key === "Enter" && selected === layer.id);
				break;
			default:
				return;
		}
		event.preventDefault();
		event.stopPropagation();
		if (next)
			tree.current
				?.querySelector<HTMLElement>(`[data-layer="${next.id}"]`)
				?.focus();
	};
	return (
		<>
			<div className="flex h-10 items-center gap-2 border-b border-border-subtle px-3 text-[12.5px]">
				<h3 className="font-medium text-fg-dim">Layers</h3>
				{boards.length > 1 ? (
					<select
						aria-label="Artboard"
						className="min-w-0 flex-1 truncate bg-transparent text-right"
						value={board.path}
						onChange={(event) => onBoard(event.target.value)}
					>
						{boards.map(({ path, title }, index) => (
							<option key={path} value={path}>
								{index + 1}. {title}
							</option>
						))}
					</select>
				) : (
					<span className="ml-auto truncate">{board.title}</span>
				)}
			</div>
			{rows.length ? (
				<div ref={tree} role="tree" aria-label="Layers" className="p-1.5">
					{rows.map((row, index) => {
						const { tag, id, label } = row;
						const Icon =
							tag === "img" || tag === "svg"
								? Image
								: /^(h[1-6]|p|span|label|a|em|strong|b|small)$/.test(tag)
									? Type
									: Square;
						const Arrow = collapsed.has(id) ? ChevronRight : ChevronDown;
						return (
							<button
								type="button"
								key={id}
								data-layer={id}
								role="treeitem"
								aria-level={row.depth + 1}
								aria-expanded={row.children ? !collapsed.has(id) : undefined}
								aria-selected={selected === id}
								aria-label={label}
								title={`<${tag}> ${label}`}
								tabIndex={current.id === id ? 0 : -1}
								className="flex h-8 w-full items-center gap-1.5 rounded-md pr-2 text-left text-[12.5px] text-fg-muted hover:bg-bg-hover focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-info aria-selected:bg-bg-active aria-selected:text-fg"
								style={{ paddingLeft: 4 + Math.min(row.depth, 8) * 12 }}
								onFocus={() => setCursor(id)}
								onKeyDown={(event) => move(event, row, index)}
								onClick={(event) => {
									if (
										row.children &&
										(event.target as Element).closest("[data-toggle]")
									)
										toggle(id);
									else onSelect(id, event.detail === 2);
								}}
							>
								<span
									data-toggle
									className="flex size-4 shrink-0 items-center justify-center"
								>
									{row.children && <Arrow size={13} />}
								</span>
								<Icon size={13} className="shrink-0 text-fg-dim" />
								<span className="truncate">{label}</span>
							</button>
						);
					})}
				</div>
			) : (
				<p className="p-3 text-[13px] text-fg-muted">No editable layers</p>
			)}
		</>
	);
}
