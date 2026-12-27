import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, Copy } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import {
	devicesQuery,
	joinDevices,
	newDevicePassword,
	removeDevice,
	useDevices,
	type Device,
	type Devices,
} from "../../api/devices";

const primary =
	"h-8 shrink-0 rounded-lg bg-fg px-3 text-[13px] font-medium text-bg disabled:opacity-30";
const secondary =
	"h-8 shrink-0 rounded-lg px-3 text-[13px] text-fg-muted hover:bg-bg-hover hover:text-fg disabled:opacity-50";
const field = "settings-control min-w-0 !flex-1";

export default function DevicesPanel() {
	const { data, error } = useDevices(true, 3000);
	const [password, setPassword] = useState("");
	return (
		<>
			<h3 className="font-semibold">Environments</h3>
			{error && !data ? (
				<p role="alert" className="mt-3 text-danger">
					{error.message}
				</p>
			) : !data ? (
				<p role="status" className="mt-3 text-fg-dim">
					Loading environments…
				</p>
			) : data.joined ? (
				<Joined state={data} password={password} />
			) : (
				<Join name={data.name} onPassword={setPassword} />
			)}
		</>
	);
}

function useUpdate<T>(change: (value: T) => Promise<Devices>) {
	const client = useQueryClient();
	return useMutation({
		mutationFn: change,
		onSuccess: (state) => client.setQueryData(devicesQuery.queryKey, state),
	});
}

function Field({
	label,
	note,
	children,
}: {
	label: string;
	note?: string;
	children: ReactNode;
}) {
	return (
		<label className="mt-4 block">
			<span className="block">{label}</span>
			<span className="mt-1.5 flex items-center gap-2">{children}</span>
			{note && (
				<span className="mt-1.5 block text-[13px] leading-5 text-fg-dim">
					{note}
				</span>
			)}
		</label>
	);
}

function Join({
	name: suggested,
	onPassword,
}: {
	name: string;
	onPassword: (password: string) => void;
}) {
	const [relay, setRelay] = useState("");
	const [password, setPassword] = useState("");
	const [made, setMade] = useState(false);
	const [name, setName] = useState(suggested);
	const [shared, setShared] = useState(true);
	const make = useMutation({
		mutationFn: newDevicePassword,
		onSuccess: ({ password }) => {
			setPassword(password);
			setMade(true);
		},
	});
	const join = useUpdate(joinDevices);
	const submit = (event: FormEvent) => {
		event.preventDefault();
		if (made) onPassword(password);
		join.mutate({ relay, password, name, client: !shared });
	};
	return (
		<form onSubmit={submit}>
			<p className="mt-1 text-[13px] leading-5 text-fg-dim">
				Run agents on your other computers and containers from here, and on this
				computer from there. Join each of them with the same relay and password.
			</p>
			<Field label="Relay">
				<input
					type="url"
					required
					className={field}
					placeholder="https://relay.example.com"
					value={relay}
					onChange={(e) => setRelay(e.target.value)}
				/>
			</Field>
			<Field
				label="Password"
				note={
					made
						? "Save it now. You need it on your other computers, and Wingman does not keep it."
						: "Generate one on your first computer and use it on the others."
				}
			>
				<input
					type={made ? "text" : "password"}
					required
					autoComplete="off"
					spellCheck={false}
					className={`${field} ${made ? "font-mono" : ""}`}
					value={password}
					onChange={(e) => {
						setPassword(e.target.value);
						setMade(false);
					}}
				/>
				{made ? (
					<CopyButton text={password} />
				) : (
					<button
						type="button"
						className={secondary}
						disabled={make.isPending}
						onClick={() => make.mutate()}
					>
						Generate
					</button>
				)}
			</Field>
			<Field label="Name of this computer">
				<input
					type="text"
					required
					maxLength={64}
					className={field}
					value={name}
					onChange={(e) => setName(e.target.value)}
				/>
			</Field>
			<label className="mt-4 flex items-center justify-between gap-3">
				<span className="min-w-0">
					<span className="block">Let my other computers use this one</span>
					<span className="mt-1 block text-[13px] leading-5 text-fg-dim">
						They can run commands and change files here. Wingman then keeps
						running when you close its windows.
					</span>
				</span>
				<input
					type="checkbox"
					role="switch"
					aria-label="Let my other computers use this one"
					checked={shared}
					onChange={(e) => setShared(e.target.checked)}
					className="settings-switch"
				/>
			</label>
			<div className="mt-5 flex items-center gap-3">
				<button type="submit" className={primary} disabled={join.isPending}>
					{join.isPending ? "Joining…" : "Join"}
				</button>
				{(join.error ?? make.error) && (
					<p role="alert" className="min-w-0 text-[13px] text-danger">
						{(join.error ?? make.error)!.message}
					</p>
				)}
			</div>
		</form>
	);
}

function CopyButton({ text }: { text: string }) {
	const [copied, setCopied] = useState(false);
	return (
		<button
			type="button"
			className={`${secondary} flex items-center gap-1.5`}
			onClick={() =>
				void navigator.clipboard.writeText(text).then(() => setCopied(true))
			}
		>
			{copied ? <Check size={14} /> : <Copy size={14} />}
			{copied ? "Copied" : "Copy"}
		</button>
	);
}

function Joined({ state, password }: { state: Devices; password: string }) {
	const [removing, setRemoving] = useState("");
	return (
		<>
			<p className="mt-1 text-[13px] leading-5 text-fg-dim">
				Joined {state.relay?.replace(/^https?:\/\//, "")} as {state.name}.{" "}
				{state.client
					? "Your other computers cannot use this one."
					: "Your other computers can use this one, also when no window is open."}
			</p>
			{password && (
				<div className="mt-4 rounded-lg border border-border bg-bg p-3">
					<div className="flex items-center gap-2">
						<code className="min-w-0 flex-1 break-all select-text">
							{password}
						</code>
						<CopyButton text={password} />
					</div>
					<p className="mt-1.5 text-[13px] leading-5 text-fg-dim">
						Save this password now. You need it on your other computers, and
						Wingman does not keep it.
					</p>
				</div>
			)}
			{state.error && (
				<p role="alert" className="mt-3 text-[13px] text-danger">
					{state.error}
				</p>
			)}
			<ul aria-label="Your environments" className="mt-3">
				{state.devices.map((device) => (
					<li
						key={device.id}
						className="border-b border-border py-3 last:border-b-0"
					>
						<div className="flex items-center justify-between gap-3">
							<span className="min-w-0">
								<span className="block truncate">
									{device.name}
									{device.this && (
										<span className="text-fg-dim"> · this computer</span>
									)}
								</span>
								<span className="mt-0.5 block text-[13px] leading-5 text-fg-dim">
									{describe(device)}
								</span>
							</span>
							{removing !== device.id && (
								<button
									type="button"
									className={secondary}
									aria-label={
										device.this
											? "Leave with this computer"
											: `Remove ${device.name}`
									}
									onClick={() => setRemoving(device.id)}
								>
									{device.this ? "Leave" : "Remove"}
								</button>
							)}
						</div>
						{removing === device.id && (
							<Remove device={device} onClose={() => setRemoving("")} />
						)}
					</li>
				))}
			</ul>
			{state.devices.length === 1 && (
				<p className="mt-2 text-[13px] leading-5 text-fg-dim">
					Join your other computers in the same way. Their agents then appear in
					the harness menu of a new session.
				</p>
			)}
		</>
	);
}

function describe(device: Device): string {
	if (device.kind === "client") return "Uses the others only";
	if (device.kind === "key") return "Key for containers";
	if (device.this && device.error === "connecting") return "Connecting…";
	const state = device.online ? "Online" : "Offline";
	if (device.error) return `${state} · ${device.error}`;
	const kind = device.kind === "worker" ? "Container" : "";
	return [state, kind].filter(Boolean).join(" · ");
}

function Remove({ device, onClose }: { device: Device; onClose: () => void }) {
	const [password, setPassword] = useState("");
	const remove = useUpdate((password: string) =>
		removeDevice(device.id, password),
	);
	return (
		<form
			className="mt-2"
			onSubmit={(event) => {
				event.preventDefault();
				remove.mutate(password, { onSuccess: onClose });
			}}
		>
			<p className="text-[13px] leading-5 text-fg-dim">
				{device.this
					? "Your other computers can no longer use this one, and it no longer sees them."
					: "It loses access to your environments. If someone else has the password, use a new one on all of them."}
			</p>
			<div className="mt-2 flex items-center gap-2">
				{!device.this && (
					<input
						type="password"
						required
						autoComplete="off"
						aria-label="Password"
						placeholder="Password"
						className={field}
						value={password}
						onChange={(e) => setPassword(e.target.value)}
					/>
				)}
				<button type="submit" className={primary} disabled={remove.isPending}>
					{device.this ? "Leave" : "Remove"}
				</button>
				<button type="button" className={secondary} onClick={onClose}>
					Cancel
				</button>
			</div>
			{remove.error && (
				<p role="alert" className="mt-2 text-[13px] text-danger">
					{remove.error.message}
				</p>
			)}
		</form>
	);
}
