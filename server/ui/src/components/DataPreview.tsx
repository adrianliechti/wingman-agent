import { ChevronRight, ListTree, Table2, Waypoints } from "lucide-react";
import { type ReactNode, useMemo, useState } from "react";
import { parse as parseToml } from "smol-toml";
import { parse as parseYaml } from "yaml";

import {
	delimitedSource,
	delimitedTable,
	jsonLines,
	parseJSONC,
	separators,
} from "../utils/dataTable";
import {
	collectionEntries,
	collectionSize,
	collectionSummary,
	formatScalar,
	scalarClass,
} from "../utils/dataValue";
import { isDelimited, type DataFormat } from "../utils/filePreview";
import { DataGraph } from "./DataGraph";
import { IndexedTable, RecordTable } from "./PagedTable";
import { TablePreview } from "./TablePreview";

type StructuredView = "tree" | "graph" | "table";
const MAX_TREE_CHILDREN = 500;

function parseData(
	text: string,
	format: DataFormat,
	partial: boolean,
): { value?: unknown; error?: string; truncated?: boolean } {
	text = text.replace(/^\uFEFF/, "");
	try {
		if (format === "jsonl") return jsonLines(text, partial);
		return {
			value:
				format === "json"
					? JSON.parse(text)
					: format === "jsonc"
						? parseJSONC(text)
						: format === "toml"
							? parseToml(text)
							: format === "xml"
								? parseXml(text)
								: parseYaml(text, { maxAliasCount: 100 }),
		};
	} catch (error) {
		return {
			error: error instanceof Error ? error.message : String(error),
		};
	}
}

interface DataProps {
	text: string;
	format: DataFormat;
	path: string;
	partial?: boolean;
	session?: boolean;
	revision: string;
}

export function DataPreview(props: DataProps) {
	if (isDelimited(props.format))
		return <DelimitedPreview {...props} format={props.format} />;
	return <StructuredPreview {...props} />;
}

function DataError({ message }: { message: string }) {
	return (
		<p
			role="alert"
			className="m-5 rounded-md border border-danger/30 bg-danger/5 p-4 text-[12px] text-danger"
		>
			{message} Switch to Code to inspect the source.
		</p>
	);
}

function DelimitedPreview({
	text,
	format,
	path,
	partial,
	session,
	revision,
}: DataProps & { format: "csv" | "tsv" | "psv" }) {
	const [override, setOverride] = useState("");
	const [header, setHeader] = useState(true);
	const source = useMemo(() => delimitedSource(text, format), [text, format]);
	const selected = override || source.separator;
	const result = useMemo(() => {
		try {
			return delimitedTable(source.text, selected, header, partial);
		} catch (error) {
			return (error as Error).message;
		}
	}, [source, selected, header, partial]);
	return (
		<div className="flex h-full min-h-0 flex-col">
			<div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-border-subtle px-3 py-1.5 text-[11px] text-fg-muted">
				<label className="flex items-center gap-1.5">
					Separator
					<select
						className="rounded bg-bg-surface px-1.5 py-1 text-fg"
						value={override}
						onChange={(event) => setOverride(event.target.value)}
					>
						<option value="">
							Auto ({separators.find(([key]) => key === source.separator)?.[1]})
						</option>
						{separators.map(([key, label]) => (
							<option key={key} value={key}>
								{label}
							</option>
						))}
					</select>
				</label>
				<label className="flex items-center gap-1.5">
					<input
						type="checkbox"
						checked={header}
						onChange={(event) => setHeader(event.target.checked)}
						className="accent-accent"
					/>
					First row as header
				</label>
			</div>
			<div className="min-h-0 flex-1">
				{typeof result === "string" ? (
					<DataError message={result} />
				) : result.paged ? (
					<IndexedTable
						key={selected + header}
						path={path}
						revision={revision}
						upload={session ? text : undefined}
						separator={selected}
						header={header}
					/>
				) : (
					<TablePreview key={selected + header} data={result} path={path} />
				)}
			</div>
		</div>
	);
}

function StructuredPreview({
	text,
	format,
	path,
	partial = false,
	session,
	revision,
}: DataProps) {
	const [view, setView] = useState<StructuredView>();
	const result = useMemo(
		() => parseData(text, format, partial),
		[text, format, partial],
	);
	if (result.error) return <DataError message={result.error} />;
	const { value } = result;
	const table =
		Array.isArray(value) &&
		(format === "jsonl" || format === "json" || format === "jsonc");
	const active = table
		? (view ?? "table")
		: view === "graph"
			? "graph"
			: "tree";
	return (
		<div
			aria-label={active === "table" ? undefined : `Preview of ${path}`}
			className="flex h-full min-h-0 flex-col overflow-hidden"
		>
			<div className="flex shrink-0 items-center gap-0.5 overflow-auto border-b border-border-subtle px-2 py-1.5">
				{table && (
					<ViewToggleButton
						label="Table"
						icon={<Table2 size={12} />}
						active={active === "table"}
						onClick={() => setView("table")}
					/>
				)}
				<ViewToggleButton
					label="Tree"
					icon={<ListTree size={12} />}
					active={active === "tree"}
					onClick={() => setView("tree")}
				/>
				<ViewToggleButton
					label="Graph"
					icon={<Waypoints size={12} />}
					active={active === "graph"}
					onClick={() => setView("graph")}
				/>
				{active !== "table" && result.truncated && Array.isArray(value) && (
					<span className="ml-2 text-[11px] text-warning">
						Showing the first {value.length.toLocaleString()} records
					</span>
				)}
			</div>
			<div className="relative min-h-0 flex-1">
				{active === "graph" ? (
					<DataGraph value={value} />
				) : active === "table" && Array.isArray(value) ? (
					result.truncated ? (
						<IndexedTable
							path={path}
							revision={revision}
							upload={session ? text : undefined}
						/>
					) : (
						<RecordTable value={value} path={path} revision={revision} />
					)
				) : (
					<div
						data-structured-preview
						className="h-full overflow-auto px-5 py-4 font-mono text-[12px] select-text"
					>
						<DataNode value={value} depth={0} ancestors={[]} />
					</div>
				)}
			</div>
		</div>
	);
}

function ViewToggleButton({
	label,
	icon,
	active,
	onClick,
}: {
	label: string;
	icon: ReactNode;
	active: boolean;
	onClick: () => void;
}) {
	return (
		<button
			type="button"
			aria-pressed={active}
			onClick={onClick}
			className={`flex h-6 items-center gap-1.5 rounded px-2 text-[11px] ${
				active ? "bg-bg-active text-fg" : "text-fg-dim hover:text-fg"
			}`}
		>
			{icon}
			{label}
		</button>
	);
}

function parseXml(text: string): unknown {
	const document = new DOMParser().parseFromString(text, "application/xml");
	const parseError = document.querySelector("parsererror");
	if (parseError) {
		throw new Error(parseError.textContent?.trim() || "Invalid XML document");
	}
	if (!document.documentElement) throw new Error("Empty XML document");
	return {
		[document.documentElement.tagName]: xmlElementValue(
			document.documentElement,
		),
	};
}

function xmlElementValue(element: Element): unknown {
	const value: Record<string, unknown> = {};
	for (const attribute of element.attributes) {
		value[`@${attribute.name}`] = attribute.value;
	}

	const childElements = Array.from(element.children);
	const text = Array.from(element.childNodes)
		.filter(
			(node) =>
				node.nodeType === Node.TEXT_NODE ||
				node.nodeType === Node.CDATA_SECTION_NODE,
		)
		.map((node) => node.textContent ?? "")
		.join("")
		.trim();
	if (text) value["#text"] = text;

	for (const child of childElements) {
		const childValue = xmlElementValue(child);
		const existing = value[child.tagName];
		if (existing === undefined) value[child.tagName] = childValue;
		else if (Array.isArray(existing)) existing.push(childValue);
		else value[child.tagName] = [existing, childValue];
	}

	const keys = Object.keys(value);
	if (keys.length === 0) return "";
	if (keys.length === 1 && keys[0] === "#text") return value["#text"];
	return value;
}

function DataNode({
	name,
	value,
	depth,
	ancestors,
}: {
	name?: string;
	value: unknown;
	depth: number;
	ancestors: object[];
}) {
	const [open, setOpen] = useState(depth < 2);
	const [limit, setLimit] = useState(MAX_TREE_CHILDREN);
	const collection = value !== null && typeof value === "object";
	const circular = collection && ancestors.includes(value);
	const size = circular ? 0 : collectionSize(value);
	const expandable = size > 0;
	const paddingLeft = depth * 16;

	if (!expandable) {
		return (
			<div
				className="flex min-h-6 items-start gap-2 py-0.5"
				style={{ paddingLeft }}
			>
				{name !== undefined && <DataKey name={name} />}
				<span className={scalarClass(value)}>
					{circular ? "[Circular]" : formatScalar(value)}
				</span>
			</div>
		);
	}

	const visibleEntries = open ? collectionEntries(value, limit) : [];
	const nextAncestors = collection ? [...ancestors, value] : ancestors;
	return (
		<div>
			<button
				type="button"
				aria-expanded={open}
				onClick={() => setOpen((current) => !current)}
				className="flex min-h-6 w-full items-center gap-1 rounded py-0.5 text-left hover:bg-bg-hover"
				style={{ paddingLeft }}
			>
				<ChevronRight
					size={12}
					className={`shrink-0 text-fg-dim transition-transform ${open ? "rotate-90" : ""}`}
				/>
				{name !== undefined && <DataKey name={name} />}
				<span className="text-fg-dim">{collectionSummary(value)}</span>
			</button>
			{open && (
				<div>
					{visibleEntries.map(([key, child], index) => (
						<DataNode
							key={`${key}:${index}`}
							name={key}
							value={child}
							depth={depth + 1}
							ancestors={nextAncestors}
						/>
					))}
					{size > visibleEntries.length && (
						<button
							type="button"
							onClick={() => setLimit(limit + MAX_TREE_CHILDREN)}
							className="py-1 text-fg-dim hover:text-fg"
							style={{ paddingLeft: (depth + 1) * 16 }}
						>
							Show {Math.min(size - visibleEntries.length, MAX_TREE_CHILDREN)}{" "}
							more entries
						</button>
					)}
				</div>
			)}
		</div>
	);
}

function DataKey({ name }: { name: string }) {
	return <span className="shrink-0 text-accent">{name}:</span>;
}
