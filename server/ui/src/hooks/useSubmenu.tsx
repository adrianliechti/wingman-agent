import type { Placement } from "@floating-ui/react";
import {
	type KeyboardEvent,
	type MouseEvent,
	type PointerEvent,
	type ReactNode,
	useState,
} from "react";
import { FloatingMenu } from "../components/ui/Floating";

/** Rows of a menu that open another menu beside it, one at a time. */
export function useSubmenu<T extends string>(placement: Placement, gap = 5) {
	const [child, setChild] = useState<{
		anchor: HTMLElement;
		id: T;
		focus: boolean;
	}>();
	const close = () => setChild(undefined);
	const back = () => {
		child?.anchor.focus();
		close();
	};
	return {
		id: child?.id,
		close,
		back,
		/** For the element around all rows: another row closes the submenu. */
		area: {
			onPointerMove: (event: PointerEvent<HTMLElement>) => {
				if (
					child &&
					event.target instanceof Element &&
					event.target
						.closest('[role^="menuitem"]')
						?.getAttribute("aria-haspopup") !== "menu" &&
					event.currentTarget.contains(event.target)
				)
					close();
			},
		},
		row: (id: T) => ({
			type: "button" as const,
			role: "menuitem",
			"aria-haspopup": "menu" as const,
			"aria-expanded": child?.id === id,
			onPointerEnter: (event: PointerEvent<HTMLElement>) => {
				if (event.pointerType === "mouse")
					setChild({ anchor: event.currentTarget, id, focus: false });
			},
			onClick: (event: MouseEvent<HTMLElement>) =>
				setChild({ anchor: event.currentTarget, id, focus: true }),
			onKeyDown: (event: KeyboardEvent<HTMLElement>) => {
				if (event.key !== "ArrowRight") return;
				event.preventDefault();
				setChild({ anchor: event.currentTarget, id, focus: true });
			},
		}),
		menu: (label: string, className: string, children: ReactNode) =>
			child && (
				<FloatingMenu
					open
					reference={child.anchor}
					placement={placement}
					gap={gap}
					label={label}
					key={child.id + child.focus}
					focusOnOpen={child.focus}
					className={className}
					onOpenChange={(open) => {
						if (!open) close();
					}}
				>
					<div
						onKeyDown={(event) => {
							if (event.key !== "ArrowLeft" && event.key !== "Escape") return;
							event.preventDefault();
							event.stopPropagation();
							back();
						}}
					>
						{children}
					</div>
				</FloatingMenu>
			),
	};
}
