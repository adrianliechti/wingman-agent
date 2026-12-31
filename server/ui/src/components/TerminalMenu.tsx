import { ChevronRight } from "lucide-react";
import {
	cursorShapes,
	historySizes,
	terminalSettings,
} from "../hooks/useTerminalConfig";
import { useSubmenu } from "../hooks/useSubmenu";
import { IS_MAC } from "../utils/platform";
import { MoreMenu, MenuSeparator, menuClass } from "./ui/Floating";
import { MenuToggle, optionRow } from "./ui/MenuOptions";

type Props = { onFind: () => void; onClear: () => void };
type Submenu = "Cursor style" | "Scrollback";

function Options({ onFind, onClear, close }: Props & { close: () => void }) {
	const settings = terminalSettings.use();
	const submenu = useSubmenu<Submenu>("left-start");
	const branch = (label: Submenu, hint: string) => (
		<button {...submenu.row(label)} className={optionRow} aria-label={label}>
			<span className="flex-1">{label}</span>
			<span className="text-fg-dim">{hint}</span>
			<ChevronRight size={13} className="text-fg-dim" />
		</button>
	);
	const lines = (count: number) => count.toLocaleString("en-US") + " lines";
	return (
		<div className="w-56" {...submenu.area}>
			<button
				type="button"
				role="menuitem"
				className={optionRow}
				onClick={() => {
					close();
					requestAnimationFrame(onFind);
				}}
			>
				<span className="flex-1">Find in terminal</span>
				{IS_MAC && <span className="text-fg-dim">⌘F</span>}
			</button>
			<MenuSeparator />
			{branch("Cursor style", settings.cursor)}
			<MenuToggle
				label="Blink cursor"
				checked={settings.blink}
				onClick={() =>
					terminalSettings.set({ ...settings, blink: !settings.blink })
				}
			/>
			<MenuToggle
				label="Copy on select"
				checked={settings.copy}
				onClick={() =>
					terminalSettings.set({ ...settings, copy: !settings.copy })
				}
			/>
			{branch("Scrollback", lines(settings.lines))}
			<MenuSeparator />
			<button
				type="button"
				role="menuitem"
				className={optionRow}
				onClick={() => {
					close();
					requestAnimationFrame(onClear);
				}}
			>
				Clear terminal
			</button>
			{submenu.id &&
				submenu.menu(
					submenu.id,
					menuClass,
					submenu.id === "Cursor style"
						? cursorShapes.map((cursor) => (
								<MenuToggle
									key={cursor}
									label={cursor}
									checked={settings.cursor === cursor}
									radio
									onClick={() => {
										terminalSettings.set({ ...settings, cursor });
										submenu.back();
									}}
								/>
							))
						: historySizes.map((count) => (
								<MenuToggle
									key={count}
									label={lines(count)}
									checked={settings.lines === count}
									radio
									onClick={() => {
										terminalSettings.set({ ...settings, lines: count });
										submenu.back();
									}}
								/>
							)),
				)}
		</div>
	);
}

export function TerminalMenu(props: Props) {
	return (
		<MoreMenu label="Terminal settings">
			{(close) => <Options {...props} close={close} />}
		</MoreMenu>
	);
}
