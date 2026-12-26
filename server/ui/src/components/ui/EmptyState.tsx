import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";

export function PanelEmptyState({
	icon: Icon,
	iconClassName = "text-fg-dim",
	title,
	hint,
	children,
}: {
	icon: LucideIcon;
	iconClassName?: string;
	title: string;
	hint?: ReactNode;
	children?: ReactNode;
}) {
	return (
		<div className="flex h-full flex-1 flex-col items-center justify-center px-6 py-8 text-center">
			<Icon size={26} strokeWidth={1.4} className={iconClassName} />
			<div className="mt-4 text-[13px] text-fg">{title}</div>
			{hint && (
				<div className="mt-1.5 max-w-60 text-[12.5px] leading-snug text-balance text-fg-dim">
					{hint}
				</div>
			)}
			{children && <div className="mt-4">{children}</div>}
		</div>
	);
}
