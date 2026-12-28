import {
	Blocks,
	ChartNoAxesColumn,
	CodeXml,
	MonitorSmartphone,
	Palette,
	X,
} from "lucide-react";
import { lazy, Suspense, type ReactNode } from "react";
import {
	chatDefaults,
	chatFontSizes,
	codeFontSizes,
	changeChatSettings,
	chatStyle,
	useChatSettings,
} from "../../hooks/useChatSettings";
import { setTheme, useThemePreference } from "../../hooks/useColorScheme";
import {
	changeFileSettings,
	tabSizes,
	useFileSettings,
} from "../../hooks/useFileSettings";
import { useWorkspaceInfo } from "../../hooks/useWorkspaceInfo";
import type { SessionFields } from "../../state/sessionStore";
import { ErrorBoundary } from "../ErrorBoundary";
import { Dialog } from "../ui/Feedback";
import { MCPPanel } from "./MCPPanel";

const UsagePanel = lazy(() => import("./UsagePanel"));
const DevicesPanel = lazy(() => import("./DevicesPanel"));
const sections = {
	Appearance: Palette,
	Usage: ChartNoAxesColumn,
	Code: CodeXml,
	MCP: Blocks,
	Devices: MonitorSmartphone,
};
export type SettingsPage = keyof typeof sections;

export function SettingsDialog({
	page,
	onSelect,
	onClose,
	sessionId,
	usage,
}: {
	page: SettingsPage;
	onSelect: (page: SettingsPage) => void;
	onClose: () => void;
	sessionId: string;
	usage: SessionFields["usage"];
}) {
	const relay = useWorkspaceInfo()?.relay;
	return (
		<Dialog
			open
			title="Settings"
			initialFocus="first"
			onClose={onClose}
			panelClassName="settings-dialog flex max-w-[60rem] flex-col overflow-hidden bg-bg-surface text-sm"
		>
			<div className="flex h-12 shrink-0 items-center justify-between border-b border-border px-4">
				<span aria-hidden className="text-[15px] font-medium">
					Settings
				</span>
				<button
					type="button"
					aria-label="Close settings"
					onClick={onClose}
					className="-mr-2 flex size-9 items-center justify-center rounded-lg text-fg-muted hover:bg-bg-hover hover:text-fg"
				>
					<X size={18} />
				</button>
			</div>
			<div className="flex min-h-0 flex-1 flex-col sm:flex-row">
				<nav
					aria-label="Settings"
					className="flex shrink-0 gap-1 border-b border-border bg-bg p-2 sm:w-48 sm:flex-col sm:border-r sm:border-b-0 sm:p-3"
				>
					{(Object.keys(sections) as SettingsPage[]).map((name) => {
						if (name === "Devices" && !(window.shell && relay)) return null;
						const Icon = sections[name];
						return (
							<button
								key={name}
								type="button"
								aria-current={page === name ? "page" : undefined}
								onClick={() => onSelect(name)}
								className="flex h-10 flex-1 items-center justify-center gap-2 rounded-lg px-1 text-[13px] text-fg-muted hover:bg-bg-hover aria-[current=page]:bg-bg-active aria-[current=page]:text-fg sm:h-9 sm:flex-none sm:justify-start sm:px-3 sm:text-sm"
							>
								<Icon size={16} className="hidden shrink-0 sm:block" />
								{name}
							</button>
						);
					})}
				</nav>
				<section
					key={page}
					aria-label={page}
					className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-4 py-5 sm:p-7"
				>
					{page === "Appearance" && <Appearance />}
					{page === "Code" && <Code />}
					{page === "MCP" && <MCPPanel />}
					{page === "Devices" && (
						<ErrorBoundary
							fallback={() => (
								<p role="alert">
									Couldn’t open Devices. Reload the window to try again.
								</p>
							)}
						>
							<Suspense fallback={<p role="status">Loading devices…</p>}>
								<DevicesPanel />
							</Suspense>
						</ErrorBoundary>
					)}
					{page === "Usage" && (
						<ErrorBoundary
							fallback={() => (
								<p role="alert">
									Couldn’t open Usage. Reload the window to try again.
								</p>
							)}
						>
							<Suspense fallback={<p role="status">Loading usage…</p>}>
								<UsagePanel sessionId={sessionId} usage={usage} />
							</Suspense>
						</ErrorBoundary>
					)}
				</section>
			</div>
		</Dialog>
	);
}

function Row({
	label,
	description,
	children,
}: {
	label: string;
	description?: string;
	children: ReactNode;
}) {
	return (
		<label className="flex items-center justify-between gap-3 border-b border-border py-3.5 last:border-b-0">
			<span className="min-w-0">
				<span className="block">{label}</span>
				{description && (
					<span className="mt-1 block text-[13px] leading-5 text-fg-dim">
						{description}
					</span>
				)}
			</span>
			{children}
		</label>
	);
}

function Toggle({
	label,
	description,
	checked,
	change,
}: {
	label: string;
	description?: string;
	checked: boolean;
	change: (checked: boolean) => void;
}) {
	return (
		<Row label={label} description={description}>
			<input
				type="checkbox"
				role="switch"
				aria-label={label}
				checked={checked}
				onChange={(e) => change(e.target.checked)}
				className="settings-switch"
			/>
		</Row>
	);
}

function FontSize({
	label,
	sizes,
	value,
	defaultValue,
	change,
}: {
	label: string;
	sizes: number[];
	value: number;
	defaultValue: number;
	change: (n: number) => void;
}) {
	return (
		<Row label={label}>
			<select
				className="settings-control"
				aria-label={label}
				value={value}
				onChange={(e) => change(Number(e.target.value))}
			>
				{sizes.map((n) => (
					<option key={n} value={n}>
						{n === defaultValue ? "Default · " : ""}
						{n} px
					</option>
				))}
			</select>
		</Row>
	);
}

function Appearance() {
	const settings = useChatSettings();
	const theme = useThemePreference();
	return (
		<>
			<div className="flex items-center justify-between">
				<h3 className="font-semibold">Appearance</h3>
				<button
					type="button"
					className="text-[13px] text-fg-dim hover:text-fg"
					onClick={() => {
						changeChatSettings(chatDefaults);
						setTheme("system");
					}}
				>
					Restore defaults
				</button>
			</div>
			<Row label="Theme">
				<select
					className="settings-control"
					aria-label="Theme"
					value={theme}
					onChange={(e) => setTheme(e.target.value as typeof theme)}
				>
					<option value="system">System</option>
					<option value="light">Light</option>
					<option value="dark">Dark</option>
				</select>
			</Row>
			<FontSize
				label="Chat font size"
				sizes={chatFontSizes}
				value={settings.chatFontSize}
				defaultValue={chatDefaults.chatFontSize}
				change={(chatFontSize) => changeChatSettings({ chatFontSize })}
			/>
			<Row label="Code font" description="Use a font installed on this device.">
				<input
					type="text"
					className="settings-control"
					placeholder="System monospace"
					maxLength={80}
					aria-label="Code font"
					value={settings.codeFont}
					onChange={(e) => changeChatSettings({ codeFont: e.target.value })}
				/>
			</Row>
			<FontSize
				label="Code font size"
				sizes={codeFontSizes}
				value={settings.codeFontSize}
				defaultValue={chatDefaults.codeFontSize}
				change={(codeFontSize) => changeChatSettings({ codeFontSize })}
			/>
			<div
				className="mt-4 overflow-hidden rounded-lg border border-border bg-bg p-4"
				style={chatStyle(settings)}
			>
				<p className="chat-prose">
					The tests passed. Here’s the updated function.
				</p>
				<pre className="chat-code mt-2 overflow-x-auto rounded-md bg-bg-surface px-3 py-2">
					<span className="text-code-keyword">func</span>{" "}
					<span className="text-code-function">greet</span>() {"{\n    "}
					<span className="text-code-function">println</span>(
					<span className="text-code-string">"Hello!"</span>){"\n}"}
				</pre>
			</div>
			<h3 className="mt-6 font-semibold">Conversations</h3>
			<Toggle
				label="Scroll to the bottom on send"
				description="Turn off to keep your place when sending from earlier in a chat."
				checked={settings.scrollOnSend}
				change={(scrollOnSend) => changeChatSettings({ scrollOnSend })}
			/>
			<Toggle
				label="Virtualize long chats"
				description="Render nearby messages for faster scrolling. Turn off to make every message available to screen readers and browser search."
				checked={settings.virtualize}
				change={(virtualize) => changeChatSettings({ virtualize })}
			/>
		</>
	);
}

function Code() {
	const settings = useFileSettings();
	return (
		<>
			<h3 className="font-semibold">File viewer</h3>
			<p className="mt-1 mb-3 text-[13px] text-fg-dim">
				These settings apply to files in your workspace.
			</p>
			<Row label="Tab size">
				<select
					className="settings-control"
					aria-label="Tab size"
					value={settings.tabSize}
					onChange={(e) =>
						changeFileSettings({ tabSize: Number(e.target.value) })
					}
				>
					{tabSizes.map((n) => (
						<option key={n} value={n}>
							{n} spaces
						</option>
					))}
				</select>
			</Row>
			{(
				[
					["wordWrap", "Word wrap"],
					["previewTabs", "Preview tabs"],
					["indentGuides", "Indent guides"],
					["showWhitespace", "Show whitespace"],
					["scrollPastEnd", "Scroll past the end of files"],
				] as const
			).map(([key, label]) => (
				<Toggle
					key={key}
					label={label}
					checked={settings[key]}
					change={(value) => changeFileSettings({ [key]: value })}
				/>
			))}
		</>
	);
}
