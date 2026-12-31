import {
	ArrowDown,
	ArrowLeft,
	ArrowRight,
	ArrowUp,
	ChevronDown,
	Circle,
	Diamond,
	Image,
	Minus,
	Square,
	SquareRoundCorner,
	Table,
	Triangle,
	Video,
} from "lucide-react";
import { useRef, useState } from "react";
import { shapeStyles, type Shape } from "../../state/designTemplates";
import { FloatingMenu, menuClass, MenuItem } from "../ui/Floating";

const icons = {
	Rectangle: Square,
	"Rounded rectangle": SquareRoundCorner,
	Ellipse: Circle,
	Diamond,
	Triangle,
	"Right arrow": ArrowRight,
	"Left arrow": ArrowLeft,
	"Up arrow": ArrowUp,
	"Down arrow": ArrowDown,
	Line: Minus,
};

export function InsertTools({
	shape,
	drawing,
	onShape,
	onTable,
	onMedia,
}: {
	shape: Shape;
	drawing: boolean;
	onShape: (next: Shape) => void;
	onTable: () => void;
	onMedia: (files: File[]) => void;
}) {
	const [menu, setMenu] = useState<{
		type: "shapes" | "media";
		anchor: HTMLButtonElement;
	}>();
	const file = useRef<HTMLInputElement>(null);
	const pick = (accept: string) => {
		setMenu(undefined);
		if (file.current) {
			file.current.accept = accept;
			file.current.click();
		}
	};
	const trigger = (type: "shapes" | "media", label: string) => ({
		"aria-label": label,
		title: label,
		"aria-expanded": menu?.type === type,
		"aria-haspopup": "menu" as const,
		onClick: (event: React.MouseEvent<HTMLButtonElement>) =>
			setMenu(
				menu?.type === type ? undefined : { type, anchor: event.currentTarget },
			),
	});
	const Icon = icons[shape];
	return (
		<>
			<input
				type="file"
				ref={file}
				multiple
				hidden
				aria-label="Insert media file"
				onChange={(event) => {
					const files = [...(event.target.files ?? [])];
					event.target.value = "";
					if (files.length) onMedia(files);
				}}
			/>
			<button
				type="button"
				className="toolbar-button w-10!"
				{...trigger("media", "Insert media")}
			>
				<Image size={16} />
				<ChevronDown size={11} />
			</button>
			<button
				type="button"
				className="toolbar-button"
				aria-label="Insert table"
				title="Insert table"
				onClick={onTable}
			>
				<Table size={16} />
			</button>
			<div className="flex">
				<button
					type="button"
					aria-pressed={drawing}
					aria-label={shape}
					title={`Draw ${shape.toLowerCase()}`}
					className="toolbar-button"
					onClick={() => onShape(shape)}
				>
					<Icon size={16} />
				</button>
				<button
					type="button"
					className="toolbar-button w-4!"
					{...trigger("shapes", "Shapes")}
				>
					<ChevronDown size={11} />
				</button>
			</div>
			{menu && (
				<FloatingMenu
					open
					onOpenChange={(open) => !open && setMenu(undefined)}
					label={menu.type === "media" ? "Insert media" : "Shapes"}
					placement="top"
					reference={menu.anchor}
					className={
						menu.type === "media"
							? menuClass
							: "z-[100] grid grid-cols-4 gap-1 rounded-xl border border-border-strong bg-bg-elevated p-1 shadow-xl"
					}
				>
					{menu.type === "media" ? (
						<>
							<MenuItem
								icon={<Image size={15} />}
								label="Image"
								onClick={() => pick("image/*")}
							/>
							<MenuItem
								icon={<Video size={15} />}
								label="Video"
								onClick={() => pick("video/*")}
							/>
						</>
					) : (
						(Object.keys(shapeStyles) as Shape[]).map((name) => {
							const Glyph = icons[name];
							return (
								<button
									type="button"
									key={name}
									className="toolbar-button aria-checked:bg-bg-active"
									role="menuitemradio"
									aria-checked={shape === name}
									aria-label={name}
									title={name}
									onClick={() => {
										setMenu(undefined);
										onShape(name);
									}}
								>
									<Glyph
										size={17}
										className={name === "Line" ? "-rotate-45" : ""}
									/>
								</button>
							);
						})
					)}
				</FloatingMenu>
			)}
		</>
	);
}
