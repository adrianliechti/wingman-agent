import {
	Check,
	ChevronDown,
	ChevronRight,
	Loader2,
	MonitorSmartphone,
} from "lucide-react";
import { useState } from "react";
import type { ModeOption } from "../api/sessions";
import { useDevices } from "../api/devices.ts";
import { useWorkspace } from "../state/workspaceContext.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { useAgents } from "../hooks/useAgents.ts";
import { useSubmenu } from "../hooks/useSubmenu.tsx";
import { formatAgentName } from "../utils/agents";
import { AgentIcon } from "./AgentIcon";
import { ModeMenuItems } from "./ModeMenuItems";
import { FloatingMenu } from "./ui/Floating";

interface Props {
	desktop?: boolean;
	/** The device is the computer the agent is on, "" for this one. */
	onSelect: (id: string, device: string) => void | Promise<void>;
	onSelectMode: (id: string) => void;
	onUnattendedChange: (enabled: boolean) => void;
	currentId?: string;
	newChat?: boolean;
	disabled?: boolean;
	loading?: boolean;
	modes: ModeOption[];
	mode: string;
	unattended?: boolean;
}

const menuClass =
	"z-[100] overflow-y-auto rounded-lg border border-border bg-bg-elevated p-1 shadow-xl";
const rowClass =
	"picker-control flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-[12px] transition-colors";
const idleClass =
	"text-fg-muted hover:bg-bg-hover hover:text-fg aria-expanded:bg-bg-hover aria-expanded:text-fg";
const headingClass = "truncate px-2 py-1 text-[11px] font-medium text-fg-dim";

export function AgentPicker({
	desktop,
	onSelect,
	onSelectMode,
	onUnattendedChange,
	currentId,
	newChat,
	disabled,
	loading,
	modes,
	mode,
	unattended,
}: Props) {
	const { backend } = useWorkspace();
	const current = currentId ?? backend;
	const agents = useAgents();
	const [open, setOpenState] = useState(false);
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const submenu = useSubmenu<string>("right-start");
	const setOpen = (value: boolean) => {
		setOpenState(value);
		submenu.close();
	};
	const here = workspaceClient().scope.device;
	const devices = useDevices(open);
	const others = (devices.data?.devices ?? []).filter((device) =>
		device.this
			? here
			: device.id !== here?.id &&
				device.online &&
				!device.error &&
				device.agents.length > 0,
	);
	const other = others.find((device) => device.id === submenu.id);
	const otherName = other?.this ? "this device" : other?.name;
	const devicesHeading = here ? "Devices" : "Other devices";
	const select = (id: string, device = here?.id ?? "") => {
		setOpen(false);
		if (id !== current || device !== (here?.id ?? "")) onSelect(id, device);
	};
	const displayedName = formatAgentName(
		current,
		agents.find((agent) => agent.id === current)?.name,
	);
	const modeName = modes.find((option) => option.id === mode)?.name ?? mode;
	const shownMode =
		desktop && modeName && modeName !== displayedName ? modeName : "";
	const harness = `Harness: ${displayedName}${shownMode ? " · " + shownMode : ""}${here ? " on " + here.name : ""}`;
	const modeDescription =
		[
			!shownMode && modeName && "Mode: " + modeName,
			unattended && "Unattended on",
		]
			.filter(Boolean)
			.join(" · ") || undefined;

	return (
		<div
			data-composer-harness
			className="relative min-w-0 max-w-[46%] shrink-0"
		>
			<button
				ref={setButton}
				type="button"
				onClick={() => setOpen(!open)}
				disabled={disabled}
				className={`picker-control flex h-7 max-w-full cursor-pointer items-center gap-1.5 rounded-md px-1.5 text-xs transition-colors hover:bg-bg-hover disabled:cursor-wait disabled:opacity-70 ${open ? "bg-bg-hover" : ""} ${unattended ? "text-danger" : "text-fg-muted hover:text-fg"}`}
				title={[harness, modeDescription].filter(Boolean).join(" · ")}
				aria-label={harness}
				aria-busy={loading || undefined}
				aria-description={modeDescription}
				aria-haspopup="menu"
				aria-expanded={open}
			>
				{loading ? (
					<Loader2
						size={14}
						className="shrink-0 animate-spin"
						aria-hidden="true"
					/>
				) : (
					<AgentIcon
						id={current}
						size={desktop ? 18 : 14}
						className="shrink-0"
					/>
				)}
				<span className="truncate">
					{desktop ? displayedName : modeName || displayedName}
				</span>
				{shownMode && (
					<span className="composer-mode truncate text-fg-dim">
						{" "}
						{shownMode}
					</span>
				)}
				<ChevronDown size={12} aria-hidden="true" className="shrink-0" />
			</button>
			<FloatingMenu
				open={open}
				onOpenChange={setOpen}
				reference={button}
				placement="top-start"
				label="Harness"
				maxHeight={560}
				className={`w-[248px] ${menuClass}`}
			>
				<div {...submenu.area}>
					<div role="group" aria-label="Harness">
						<div aria-hidden="true" className={headingClass}>
							{here ? here.name : others.length ? "This device" : "Harness"}
						</div>
						{agents.map((a) => (
							<button
								type="button"
								role="menuitemradio"
								aria-checked={a.id === current}
								key={a.id}
								className={`${rowClass} ${a.id === current ? "text-fg bg-bg-active" : idleClass}`}
								onClick={() => select(a.id)}
							>
								<AgentIcon id={a.id} className="shrink-0" />
								<span className="flex-1 truncate">
									{formatAgentName(a.id, a.name)}
								</span>
								{a.id === current && <Check size={12} className="shrink-0" />}
							</button>
						))}
					</div>
					{others.length > 0 && (
						<div role="group" aria-label={devicesHeading}>
							<div role="separator" className="my-1 border-t border-border" />
							<div aria-hidden="true" className={headingClass}>
								{devicesHeading}
							</div>
							{others.map((device) => (
								<button
									key={device.id}
									className={`${rowClass} ${idleClass}`}
									{...submenu.row(device.id)}
								>
									<MonitorSmartphone
										size={14}
										aria-hidden="true"
										className="shrink-0"
									/>
									<span className="flex-1 truncate">
										{device.this ? "This device" : device.name}
									</span>
									<ChevronRight
										size={12}
										aria-hidden="true"
										className="shrink-0"
									/>
								</button>
							))}
						</div>
					)}
					{other &&
						submenu.menu(
							`Harness on ${otherName}`,
							`min-w-[180px] ${menuClass}`,
							other.agents.map((agent) => (
								<button
									type="button"
									role="menuitemradio"
									aria-checked={false}
									aria-label={`${formatAgentName(agent.id, agent.name)} on ${otherName}`}
									key={agent.id}
									className={`${rowClass} ${idleClass}`}
									onClick={() => select(agent.id, other.this ? "" : other.id)}
								>
									<AgentIcon id={agent.id} className="shrink-0" />
									<span className="flex-1 truncate">
										{formatAgentName(agent.id, agent.name)}
									</span>
								</button>
							)),
						)}
					{newChat && agents.length > 1 && (
						<div className="px-2 py-1.5 text-[11px] text-fg-dim">
							Switching harness opens a new session.
						</div>
					)}
					{!loading && modes.length > 0 && (
						<>
							<div role="separator" className="my-1 border-t border-border" />
							<ModeMenuItems
								modes={modes}
								current={mode}
								unattended={unattended}
								onSelect={(id) => {
									setOpen(false);
									if (id !== mode) onSelectMode(id);
								}}
								onUnattendedChange={onUnattendedChange}
							/>
						</>
					)}
				</div>
			</FloatingMenu>
		</div>
	);
}
