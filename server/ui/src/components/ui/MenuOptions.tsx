import { Check } from "lucide-react";
export const optionRow =
	"flex h-8 w-full items-center gap-3 rounded-lg px-2.5 text-left text-[13px] text-fg enabled:hover:bg-bg-active focus-visible:bg-bg-active aria-expanded:bg-bg-active disabled:opacity-40";
export function MenuToggle({
	label,
	checked,
	onClick,
	radio,
	disabled,
}: {
	label: string;
	checked: boolean;
	onClick: () => void;
	radio?: boolean;
	disabled?: boolean;
}) {
	return (
		<button
			type="button"
			role={radio ? "menuitemradio" : "menuitemcheckbox"}
			aria-checked={checked}
			className={optionRow}
			onClick={onClick}
			disabled={disabled}
		>
			<span className="flex-1">{label}</span>
			{checked && <Check size={16} />}
		</button>
	);
}
