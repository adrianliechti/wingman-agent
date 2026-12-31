import { ArrowUpRight, Camera, ChevronRight, Link } from "lucide-react";
import { useSubmenu } from "../hooks/useSubmenu";
import { useToast } from "./ui/Feedback";
import { MenuItem, MenuSeparator, MoreMenu, menuClass } from "./ui/Floating";
import { MenuToggle, optionRow } from "./ui/MenuOptions";

export type BrowserSize = { width: number; height: number; label: string };
const sizes: BrowserSize[] = [
	{ label: "Mobile", width: 375, height: 812 },
	{ label: "Tablet", width: 768, height: 1024 },
	{ label: "Standard", width: 1024, height: 768 },
	{ label: "Widescreen", width: 1280, height: 800 },
];
interface Props {
	url: string;
	size?: BrowserSize;
	onSize: (size?: BrowserSize) => void;
	muted: boolean;
	onMute: () => void;
	onSave?: () => void;
}

export function BrowserMenu(props: Props) {
	return (
		<MoreMenu label="Browser settings">
			{(close) => <Options {...props} close={close} />}
		</MoreMenu>
	);
}

function Options({
	url,
	size,
	onSize,
	onSave,
	muted,
	onMute,
	close,
}: Props & { close: () => void }) {
	const submenu = useSubmenu("left-start");
	const toast = useToast();
	const copy = async () => {
		close();
		try {
			await navigator.clipboard.writeText(url);
			toast({ title: "Link copied", tone: "success" });
		} catch {
			toast({ title: "Could not copy the link", tone: "error" });
		}
	};
	return (
		<div className="w-56" {...submenu.area}>
			<MenuItem
				label="Copy link"
				icon={<Link size={14} />}
				disabled={!url}
				onClick={() => void copy()}
			/>
			<MenuItem
				label="Save screenshot"
				icon={<Camera size={14} />}
				disabled={!onSave}
				onClick={() => {
					onSave?.();
					close();
				}}
			/>
			<MenuToggle label="Mute tab" checked={muted} onClick={onMute} />
			<MenuItem
				label="Open in browser"
				icon={<ArrowUpRight size={14} />}
				disabled={!/^https?:\/\//i.test(url)}
				onClick={() => {
					close();
					window.open(url, "_blank", "noopener,noreferrer");
				}}
			/>
			<MenuSeparator />
			<button
				{...submenu.row("viewport")}
				className={optionRow}
				aria-label="Viewport"
			>
				<span className="flex-1">Viewport</span>
				<span className="text-fg-dim">{size?.label ?? "Responsive"}</span>
				<ChevronRight size={13} className="text-fg-dim" />
			</button>
			{submenu.menu(
				"Viewport",
				menuClass,
				[undefined, ...sizes].map((item) => (
					<button
						key={item?.label ?? "responsive"}
						type="button"
						role="menuitemradio"
						aria-checked={item === size}
						className={optionRow + " aria-checked:bg-bg-hover"}
						onClick={() => {
							onSize(item);
							close();
						}}
					>
						<span className="flex-1">{item?.label ?? "Responsive"}</span>
						{item && (
							<span className="text-fg-dim">
								{item.width} × {item.height}
							</span>
						)}
						<span className="w-3 text-info">{item === size ? "✓" : ""}</span>
					</button>
				)),
			)}
		</div>
	);
}
