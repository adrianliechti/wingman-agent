import {
	useMutation,
	useMutationState,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { Pencil, Plus, RefreshCw, Trash2, X } from "lucide-react";
import { type ReactNode, useState } from "react";
import {
	enableMCPServer,
	listMCPServers,
	loginMCPServer,
	type MCPScope,
	type MCPServer,
	type MCPTransport,
	reloadMCPServers,
	removeMCPServer,
	saveMCPServer,
} from "../../api/mcp";
import { queryKeys } from "../../api/query";
import { errorText } from "../../utils/errorText";
import { dialogButtonClass, dialogPrimaryButtonClass } from "../ui/Feedback";

const states: Record<MCPServer["state"], [label: string, dot: string]> = {
	pending: ["Not started", "bg-fg-dim"],
	connecting: ["Connecting…", "bg-fg-dim animate-pulse"],
	connected: ["Connected", "bg-success"],
	failed: ["Failed", "bg-danger"],
	unapproved: ["Needs approval", "bg-warning"],
	login_required: ["Sign-in required", "bg-warning"],
	disconnected: ["Disconnected", "bg-danger"],
	disabled: ["Off", "bg-fg-dim"],
	stopped: ["Stopped", "bg-fg-dim"],
};
const scopes = {
	global: "All projects",
	project: "This project",
	plugin: "Plugin",
};
const inputClass =
	"h-9 w-full min-w-0 rounded-md border border-border bg-bg px-2.5 text-base text-fg outline-none placeholder:text-fg-dim focus:border-focus disabled:opacity-60 sm:text-[13px]";
const iconButton =
	"flex size-8 shrink-0 items-center justify-center rounded-md text-fg-muted hover:bg-bg-hover hover:text-fg disabled:opacity-40";

const loginKey = ["mcp-login"];
type Login = { name: string; controller: AbortController };

export function MCPPanel() {
	const client = useQueryClient();
	const servers = useQuery({
		queryKey: queryKeys.mcp,
		queryFn: ({ signal }) => listMCPServers(signal),
	});
	const [editing, setEditing] = useState<MCPServer | "new" | null>(null);
	// The button that opened the form gets the focus back.
	const [returnTo, setReturnTo] = useState("");
	const [busy, setBusy] = useState(false);
	const [failure, setFailure] = useState("");
	const refresh = () =>
		void client.invalidateQueries({ queryKey: queryKeys.mcp });

	// A sign-in continues in the browser while this page is closed.
	const signIn = useMutation({
		mutationKey: loginKey,
		mutationFn: ({ name, controller }: Login) =>
			loginMCPServer(name, controller.signal),
		onError: (error, { controller }) => {
			if (!controller.signal.aborted) setFailure(errorText(error));
		},
		onSettled: refresh,
	});
	const login = useMutationState({
		filters: { mutationKey: loginKey, status: "pending" },
		select: (mutation) => mutation.state.variables as Login,
	})[0];

	const run = async (action: () => Promise<unknown>) => {
		setBusy(true);
		setFailure("");
		try {
			await action();
		} catch (error) {
			setFailure(errorText(error));
		}
		setBusy(false);
		refresh();
	};
	const edit = (server: MCPServer | "new") => {
		setFailure("");
		setReturnTo(server === "new" ? "new" : `edit ${server.name}`);
		setEditing(server);
	};

	if (editing)
		return (
			<ServerForm
				server={editing === "new" ? undefined : editing}
				onClose={() => {
					setEditing(null);
					refresh();
				}}
			/>
		);

	const error = failure || (servers.error && errorText(servers.error));
	return (
		<>
			<div className="flex flex-wrap items-center gap-2">
				<h3 className="mr-auto font-semibold">MCP servers</h3>
				<button
					type="button"
					className={dialogButtonClass}
					disabled={busy}
					title="Read mcp.json again and retry failed servers"
					onClick={() => void run(reloadMCPServers)}
				>
					<RefreshCw size={13} className={busy ? "animate-spin" : ""} /> Reload
				</button>
				<button
					type="button"
					autoFocus={returnTo === "new"}
					className={dialogPrimaryButtonClass}
					onClick={() => edit("new")}
				>
					<Plus size={14} /> Add server
				</button>
			</div>
			<p className="mt-1 mb-3 text-[13px] leading-5 text-fg-dim">
				Give the Wingman agent more tools. Other agents use their own MCP
				settings.
			</p>
			{error && <Problem>{error}</Problem>}
			{servers.isPending && <p role="status">Loading servers…</p>}
			{servers.data?.length === 0 && (
				<p className="border-t border-border py-6 text-center text-fg-muted">
					No MCP servers yet.
				</p>
			)}
			<ul>
				{servers.data?.map((server) => (
					<ServerRow
						key={server.name}
						server={server}
						busy={busy}
						login={login}
						focusEdit={returnTo === `edit ${server.name}`}
						onSignIn={() => {
							setFailure("");
							signIn.mutate({
								name: server.name,
								controller: new AbortController(),
							});
						}}
						onEnable={(enabled) =>
							void run(() => enableMCPServer(server.name, enabled))
						}
						onEdit={() => edit(server)}
						onRemove={(scope) =>
							void run(() => removeMCPServer(server.name, scope))
						}
					/>
				))}
			</ul>
		</>
	);
}

function ServerRow({
	server,
	busy,
	login,
	focusEdit,
	onSignIn,
	onEnable,
	onEdit,
	onRemove,
}: {
	server: MCPServer;
	busy: boolean;
	login?: Login;
	focusEdit: boolean;
	onSignIn: () => void;
	onEnable: (enabled: boolean) => void;
	onEdit: () => void;
	onRemove: (scope: MCPScope) => void;
}) {
	const [removing, setRemoving] = useState(false);
	const [label, dot] = states[server.state];
	const { name, scope } = server;
	const signingIn = login?.name === name;
	// Servers of a plugin belong to the plugin.
	const editable = server.config && scope !== "plugin" ? scope : undefined;

	let note: ReactNode = null;
	if (signingIn)
		note = (
			<p role="status" className="mt-2 text-[13px] text-fg-muted">
				Finish signing in in your browser.
			</p>
		);
	else if (server.state === "unapproved")
		note = (
			<p className="mt-2 text-[13px] text-fg-muted">
				Wingman asks for approval when you send your next message.
			</p>
		);
	else if (server.error && server.state !== "login_required")
		note = (
			<p className="mt-2 max-h-32 overflow-auto text-[13px] break-words whitespace-pre-wrap text-danger">
				{server.error}
			</p>
		);

	return (
		<li aria-label={name} className="border-t border-border py-3.5">
			<div className="flex flex-wrap items-center gap-2">
				<div className="min-w-0 flex-[1_1_12rem]">
					<div className="flex items-center gap-2">
						<span
							aria-hidden
							className={`size-2 shrink-0 rounded-full ${dot}`}
						/>
						<span className="truncate font-medium">{name}</span>
						<span className="shrink-0 text-[13px] text-fg-muted">{label}</span>
					</div>
					<div
						className="mt-1 truncate text-[13px] text-fg-dim"
						title={server.target}
					>
						{scope && `${scopes[scope]} · `}
						{server.target}
					</div>
				</div>
				{signingIn ? (
					<button
						type="button"
						className={dialogButtonClass}
						onClick={() => login.controller.abort()}
					>
						Cancel sign-in
					</button>
				) : (
					server.state === "login_required" && (
						<button
							type="button"
							className={dialogPrimaryButtonClass}
							disabled={!!login}
							onClick={onSignIn}
						>
							Sign in
						</button>
					)
				)}
				<input
					type="checkbox"
					role="switch"
					className="settings-switch"
					aria-label={`Use ${name} in this project`}
					title="Use in this project"
					disabled={busy}
					checked={server.state !== "disabled"}
					onChange={(event) => onEnable(event.target.checked)}
				/>
				{editable && (
					<>
						<button
							type="button"
							autoFocus={focusEdit}
							className={iconButton}
							aria-label={`Edit ${name}`}
							title="Edit"
							disabled={busy}
							onClick={onEdit}
						>
							<Pencil size={14} />
						</button>
						<button
							type="button"
							className={`${iconButton} hover:text-danger`}
							aria-label={`Remove ${name}`}
							title="Remove"
							disabled={busy}
							onClick={() => setRemoving(true)}
						>
							<Trash2 size={14} />
						</button>
					</>
				)}
			</div>
			{note}
			{server.tools.length > 0 && (
				<details className="mt-2 text-[13px]">
					<summary className="w-fit cursor-pointer text-fg-muted hover:text-fg">
						{server.tools.length} {server.tools.length === 1 ? "tool" : "tools"}
					</summary>
					<ul className="mt-2 space-y-1.5 pl-4">
						{server.tools.map((tool) => (
							<li key={tool.name} className="break-words">
								<code>{tool.name}</code>
								{tool.description && (
									<span className="line-clamp-2 text-fg-dim">
										{tool.description}
									</span>
								)}
							</li>
						))}
					</ul>
				</details>
			)}
			{removing && editable && (
				<div
					role="alertdialog"
					aria-label={`Remove ${name}?`}
					className="mt-3 flex flex-wrap items-center gap-2 rounded-lg bg-bg p-3"
				>
					<span className="min-w-0 flex-[1_1_12rem] text-[13px]">
						{editable === "global"
							? "Remove it from all projects?"
							: "Remove it from this project’s mcp.json?"}
					</span>
					<button
						type="button"
						className={dialogButtonClass}
						disabled={busy}
						onClick={() => setRemoving(false)}
					>
						Cancel
					</button>
					<button
						type="button"
						className={`${dialogButtonClass} border-danger/40 text-danger! hover:bg-danger/10`}
						disabled={busy}
						onClick={() => onRemove(editable)}
					>
						Remove server
					</button>
				</div>
			)}
		</li>
	);
}

function Problem({ children }: { children: ReactNode }) {
	return (
		<p
			role="alert"
			className="mb-3 rounded-lg bg-danger/10 px-3 py-2 text-[13px] break-words whitespace-pre-wrap text-danger"
		>
			{children}
		</p>
	);
}

function Field({ label, children }: { label: string; children: ReactNode }) {
	return (
		<label className="block">
			<span className="mb-1.5 block text-[13px] text-fg-muted">{label}</span>
			{children}
		</label>
	);
}

type Pair = { id: number; name: string; value: string; stored: boolean };

function pairsOf(names: string[] = []): Pair[] {
	return names.map((name, id) => ({ id, name, value: "", stored: true }));
}

// A stored value never reaches the browser; leaving it blank keeps it.
function valuesOf(pairs: Pair[]) {
	return Object.fromEntries(
		pairs
			.filter((pair) => pair.name.trim())
			.map(({ name, value, stored }) => [
				name.trim(),
				stored && !value ? null : value,
			]),
	);
}

function ServerForm({
	server,
	onClose,
}: {
	server?: MCPServer;
	onClose: () => void;
}) {
	const config = server?.config;
	const [name, setName] = useState(server?.name ?? "");
	const [scope, setScope] = useState<MCPScope>(
		server?.scope === "project" ? "project" : "global",
	);
	const [transport, setTransport] = useState<MCPTransport>(
		server?.transport ?? "http",
	);
	const [url, setURL] = useState(config?.url ?? "");
	const [command, setCommand] = useState(config?.command ?? "");
	const [args, setArgs] = useState(config?.args?.join("\n") ?? "");
	const [headers, setHeaders] = useState(() => pairsOf(config?.headers));
	const [env, setEnv] = useState(() => pairsOf(config?.env));
	const [busy, setBusy] = useState(false);
	const [failure, setFailure] = useState("");
	const local = transport === "stdio";

	const save = async () => {
		setBusy(true);
		setFailure("");
		try {
			await saveMCPServer({
				name: name.trim(),
				scope,
				create: !server,
				transport,
				...(local
					? {
							command,
							args: args.split("\n").filter((arg) => arg.trim()),
							env: valuesOf(env),
						}
					: { url, headers: valuesOf(headers) }),
			});
			onClose();
		} catch (error) {
			setFailure(errorText(error));
			setBusy(false);
		}
	};

	return (
		<form
			aria-label={server ? `Edit ${server.name}` : "Add server"}
			className="space-y-4"
			onSubmit={(event) => {
				event.preventDefault();
				void save();
			}}
			onKeyDown={(event) => {
				// Escape leaves the form, not the whole dialog.
				if (event.key !== "Escape" || event.nativeEvent.isComposing) return;
				event.stopPropagation();
				if (!busy) onClose();
			}}
		>
			<h3 className="font-semibold">
				{server ? `Edit ${server.name}` : "Add server"}
			</h3>
			{failure && <Problem>{failure}</Problem>}
			{!server && (
				<>
					<Field label="Name">
						<input
							autoFocus
							required
							className={inputClass}
							autoComplete="off"
							spellCheck={false}
							pattern="[^\s\/\\]+"
							title="Use a name without spaces or slashes"
							placeholder="docs"
							value={name}
							onChange={(event) => setName(event.target.value)}
						/>
					</Field>
					<Field label="Available in">
						<select
							className={inputClass}
							value={scope}
							onChange={(event) => setScope(event.target.value as MCPScope)}
						>
							<option value="global">All projects</option>
							<option value="project">
								This project (mcp.json, shared with the repository)
							</option>
						</select>
					</Field>
				</>
			)}
			<Field label="Type">
				<select
					autoFocus={!!server}
					className={inputClass}
					value={transport}
					onChange={(event) => setTransport(event.target.value as MCPTransport)}
				>
					<option value="http">Remote (HTTP)</option>
					<option value="sse">Remote (SSE)</option>
					<option value="stdio">Local command</option>
				</select>
			</Field>
			{local ? (
				<>
					<Field label="Command">
						<input
							required
							className={`${inputClass} font-mono`}
							autoComplete="off"
							spellCheck={false}
							placeholder="npx"
							value={command}
							onChange={(event) => setCommand(event.target.value)}
						/>
					</Field>
					<Field label="Arguments, one per line">
						<textarea
							className={`${inputClass} h-auto py-2 font-mono`}
							rows={3}
							spellCheck={false}
							placeholder={"-y\n@modelcontextprotocol/server-filesystem\n."}
							value={args}
							onChange={(event) => setArgs(event.target.value)}
						/>
					</Field>
					<Pairs
						label="Environment variable"
						pairs={env}
						onChange={setEnv}
						disabled={busy}
					/>
				</>
			) : (
				<>
					<Field label="URL">
						<input
							required
							type="url"
							className={inputClass}
							autoComplete="off"
							spellCheck={false}
							placeholder="https://mcp.example.com/mcp"
							value={url}
							onChange={(event) => setURL(event.target.value)}
						/>
					</Field>
					<Pairs
						label="Header"
						pairs={headers}
						onChange={setHeaders}
						disabled={busy}
					/>
				</>
			)}
			{scope === "project" && (local ? env : headers).length > 0 && (
				<p className="text-[13px] text-warning">
					These values are saved in the project’s mcp.json. Don’t commit
					secrets.
				</p>
			)}
			<div className="flex justify-end gap-2 border-t border-border pt-4">
				<button
					type="button"
					className={dialogButtonClass}
					disabled={busy}
					onClick={onClose}
				>
					Cancel
				</button>
				<button className={dialogPrimaryButtonClass} disabled={busy}>
					{busy ? "Saving…" : server ? "Save" : "Add server"}
				</button>
			</div>
		</form>
	);
}

function Pairs({
	label,
	pairs,
	onChange,
	disabled,
}: {
	label: string;
	pairs: Pair[];
	onChange: (pairs: Pair[]) => void;
	disabled: boolean;
}) {
	const change = (id: number, update: Partial<Pair>) =>
		onChange(
			pairs.map((pair) => (pair.id === id ? { ...pair, ...update } : pair)),
		);
	return (
		<fieldset disabled={disabled}>
			<legend className="mb-1.5 text-[13px] text-fg-muted">{label}s</legend>
			{pairs.map((pair) => (
				<div key={pair.id} className="mb-2 flex items-center gap-2">
					<input
						className={`${inputClass} flex-1`}
						aria-label={`${label} name`}
						autoComplete="off"
						spellCheck={false}
						placeholder="Name"
						readOnly={pair.stored}
						value={pair.name}
						onChange={(event) => change(pair.id, { name: event.target.value })}
					/>
					<input
						type="password"
						className={`${inputClass} flex-1`}
						aria-label={`${label} value`}
						autoComplete="new-password"
						placeholder={pair.stored ? "Saved, blank keeps it" : "Value"}
						value={pair.value}
						onChange={(event) => change(pair.id, { value: event.target.value })}
					/>
					<button
						type="button"
						className={iconButton}
						aria-label={`Remove ${label.toLowerCase()} ${pair.name}`.trim()}
						onClick={() => onChange(pairs.filter(({ id }) => id !== pair.id))}
					>
						<X size={14} />
					</button>
				</div>
			))}
			<button
				type="button"
				className={dialogButtonClass}
				onClick={() =>
					onChange([
						...pairs,
						{
							id: Math.max(-1, ...pairs.map(({ id }) => id)) + 1,
							name: "",
							value: "",
							stored: false,
						},
					])
				}
			>
				<Plus size={13} /> Add {label.toLowerCase()}
			</button>
		</fieldset>
	);
}
