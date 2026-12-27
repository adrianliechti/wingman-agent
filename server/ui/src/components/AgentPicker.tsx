import { Check, ChevronDown, Loader2 } from "lucide-react";
import { useState } from "react";
import type { ModeOption } from "../api/sessions";
import { useDevices, type Device } from "../api/devices.ts";
import { useWorkspace } from "../state/workspaceContext.ts";
import { workspaceClient } from "../state/workspaceClient.ts";
import { useAgents } from "../hooks/useAgents.ts";
import { formatAgentName } from "../utils/agents";
import { AgentIcon } from "./AgentIcon";
import { ModeMenuItems } from "./ModeMenuItems";
import { FloatingMenu } from "./ui/Floating";

interface Props {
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
export function AgentPicker({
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
	const [open, setOpen] = useState(false);
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const toggleOpen = () => setOpen((value) => !value);
	const here = workspaceClient().scope.device;
	const devices = useDevices(open);
	const others = (devices.data?.devices ?? []).filter(
		(device) =>
			(device.this || device.kind === "computer" || device.kind === "worker") &&
			(device.this ? !!here : device.id !== here?.id),
	);
	const select = (id: string, device = here?.id ?? "") => {
		setOpen(false);
		if (id !== current || device !== (here?.id ?? "")) onSelect(id, device);
	};
	const displayedName = formatAgentName(
		current,
		agents.find((agent) => agent.id === current)?.name,
	);
	const modeName = modes.find((option) => option.id === mode)?.name ?? mode;
	const modeDescription = modeName
		? `Mode: ${modeName}${unattended ? " · Unattended on" : ""}`
		: undefined;

	return (
		<div
			data-composer-harness
			className="relative min-w-0 max-w-[46%] shrink-0"
		>
			<button
				ref={setButton}
				type="button"
				onClick={toggleOpen}
				disabled={disabled}
				className={`picker-control flex h-7 max-w-full cursor-pointer items-center gap-1.5 rounded-md px-1.5 text-xs transition-colors hover:bg-bg-hover disabled:cursor-wait disabled:opacity-70 ${open ? "bg-bg-hover" : ""} ${unattended ? "text-danger" : "text-fg-muted hover:text-fg"}`}
				title={[
					`Harness: ${displayedName}${here ? ` on ${here.name}` : ""}`,
					modeDescription,
				]
					.filter(Boolean)
					.join(" · ")}
				aria-label={`Harness: ${displayedName}${here ? ` on ${here.name}` : ""}`}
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
					<AgentIcon id={current} className="shrink-0" />
				)}
				<span className="truncate">{modeName || displayedName}</span>
				<ChevronDown size={12} aria-hidden="true" className="shrink-0" />
			</button>
			<FloatingMenu
				open={open}
				onOpenChange={setOpen}
				reference={button}
				placement="top-start"
				label="Harness"
				maxHeight={380}
				className="z-[100] w-[248px] overflow-y-auto rounded-lg border border-border bg-bg-elevated p-1 shadow-xl"
			>
				<div role="group" aria-label="Harness">
					<div
						aria-hidden="true"
						className="truncate px-2 py-1 text-[11px] font-medium text-fg-dim"
					>
						{here ? here.name : others.length ? "This computer" : "Harness"}
					</div>
					{agents.map((a) => (
						<button
							type="button"
							role="menuitemradio"
							aria-checked={a.id === current}
							key={a.id}
							className={`picker-control flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-[12px] cursor-pointer transition-colors ${
								a.id === current
									? "text-fg bg-bg-active"
									: "text-fg-muted hover:text-fg hover:bg-bg-hover"
							}`}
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
				{others.map((device) => (
					<DeviceAgents key={device.id} device={device} onSelect={select} />
				))}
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
			</FloatingMenu>
		</div>
	);
}

function DeviceAgents({
	device,
	onSelect,
}: {
	device: Device;
	onSelect: (id: string, device: string) => void;
}) {
	const name = device.this ? "This computer" : device.name;
	const usable = device.this || (device.online && !device.error);
	return (
		<div role="group" aria-label={`Harness on ${name}`}>
			<div role="separator" className="my-1 border-t border-border" />
			<div
				aria-hidden={usable || undefined}
				title={device.error}
				className="truncate px-2 py-1 text-[11px] font-medium text-fg-dim"
			>
				{name}
				{!usable && (device.online ? " · not reachable" : " · offline")}
			</div>
			{usable &&
				device.agents.map((agent) => (
					<button
						type="button"
						role="menuitemradio"
						aria-checked={false}
						aria-label={`${formatAgentName(agent.id, agent.name)} on ${device.this ? "this computer" : name}`}
						key={agent.id}
						className="picker-control flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-[12px] text-fg-muted transition-colors hover:bg-bg-hover hover:text-fg"
						onClick={() => onSelect(agent.id, device.this ? "" : device.id)}
					>
						<AgentIcon id={agent.id} className="shrink-0" />
						<span className="flex-1 truncate">
							{formatAgentName(agent.id, agent.name)}
						</span>
					</button>
				))}
		</div>
	);
}
