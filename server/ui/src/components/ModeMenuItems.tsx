import { Check, Compass, Wrench, Zap } from "lucide-react";
import { useId } from "react";
import type { ModeOption } from "../api/sessions";

function isPlanLike(id: string): boolean {
	return /plan|read|only/i.test(id);
}

function modeColor(id: string): string {
	if (id.toLowerCase() === "unattended") return "text-danger";
	return "";
}

interface Props {
	modes: ModeOption[];
	current: string;
	onSelect: (id: string) => void;
	unattended?: boolean;
	onUnattendedChange?: (enabled: boolean) => void;
}

export function ModeMenuItems({
	modes,
	current,
	onSelect,
	unattended,
	onUnattendedChange,
}: Props) {
	const id = useId();

	return (
		<>
			<div role="group" aria-label="Mode">
				<div
					aria-hidden="true"
					className="px-2 py-1 text-[11px] font-medium text-fg-dim"
				>
					Mode
				</div>
				{modes.map((opt) => {
					const isActive = opt.id === current;
					const OptIcon = isPlanLike(opt.id) ? Compass : Wrench;
					return (
						<button
							type="button"
							role="menuitemradio"
							aria-checked={isActive}
							aria-label={opt.name}
							aria-describedby={opt.description ? `${id}-${opt.id}` : undefined}
							key={opt.id}
							onClick={() => onSelect(opt.id)}
							className={`picker-control w-full flex items-center gap-2 rounded px-2 py-1.5 text-left cursor-pointer transition-colors focus-visible:bg-bg-hover ${
								isActive
									? "text-fg"
									: "text-fg-muted hover:bg-bg-hover hover:text-fg"
							}`}
						>
							<OptIcon
								size={13}
								className={`shrink-0 ${modeColor(opt.id) || "text-fg-dim"}`}
								aria-hidden="true"
							/>
							<div className="min-w-0 flex-1">
								<div className="text-[12px] leading-tight">{opt.name}</div>
								{opt.description && (
									<div
										id={`${id}-${opt.id}`}
										className="text-[10.5px] text-fg-dim leading-snug truncate"
										title={opt.description}
									>
										{opt.description}
									</div>
								)}
							</div>
							<Check
								size={12}
								className={`shrink-0 ${isActive ? "opacity-100" : "opacity-0"}`}
								aria-hidden="true"
							/>
						</button>
					);
				})}
			</div>
			{unattended !== undefined && onUnattendedChange && (
				<>
					<div role="separator" className="border-t border-border my-1 mx-1" />
					<button
						type="button"
						role="menuitemcheckbox"
						aria-checked={unattended}
						aria-label="Unattended"
						aria-describedby={`${id}-unattended`}
						onClick={() => onUnattendedChange(!unattended)}
						className="picker-control flex w-full items-center gap-2 rounded px-2 py-1.5 text-left cursor-pointer transition-colors hover:bg-bg-hover focus-visible:bg-bg-hover"
					>
						<Zap
							size={13}
							className={`shrink-0 ${unattended ? "text-danger" : "text-fg-dim"}`}
							aria-hidden="true"
						/>
						<div className="min-w-0 flex-1">
							<div
								className={`text-[12px] leading-tight ${unattended ? "text-danger" : "text-fg-muted"}`}
							>
								Unattended
							</div>
							<div
								id={`${id}-unattended`}
								className="text-[10.5px] text-fg-dim leading-snug"
							>
								Auto-approve, no questions.
							</div>
						</div>
						<span
							className={`flex h-3.5 w-6 shrink-0 items-center rounded-full p-0.5 transition-colors ${unattended ? "bg-danger" : "bg-fg-dim/30"}`}
							aria-hidden="true"
						>
							<span
								className={`size-2.5 rounded-full bg-bg-elevated shadow-sm transition-transform ${unattended ? "translate-x-2.5" : "translate-x-0"}`}
							/>
						</span>
					</button>
				</>
			)}
		</>
	);
}
