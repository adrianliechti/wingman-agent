import {
	toggleTerminalSetting,
	useTerminalSettings,
} from "../hooks/useTerminalConfig";
import { IS_MAC } from "../utils/platform";
import { MoreMenu, MenuSeparator } from "./ui/Floating";
import { MenuToggle, optionRow } from "./ui/MenuOptions";

type Props = { onFind: () => void; onClear: () => void };

function Options({ onFind, onClear, close }: Props & { close: () => void }) {
	const { blink, copy } = useTerminalSettings();
	return (
		<div className="w-56">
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
			<MenuToggle
				label="Blink cursor"
				checked={blink}
				onClick={() => toggleTerminalSetting("blink")}
			/>
			<MenuToggle
				label="Copy on select"
				checked={copy}
				onClick={() => toggleTerminalSetting("copy")}
			/>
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
