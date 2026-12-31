import {
	ArrowRight,
	Check,
	ChevronDown,
	ChevronRight,
	GitBranch,
} from "lucide-react";
import { useState } from "react";
import { useSubmenu } from "../hooks/useSubmenu";
import { FloatingMenu, menuClass, MenuSeparator } from "./ui/Floating";
import { optionRow } from "./ui/MenuOptions";

interface Props {
	head: string;
	name: string;
	defaultName?: string;
	all: boolean;
	names: string[];
	open: boolean;
	loading: boolean;
	error?: string;
	setOpen: (open: boolean) => void;
	select: (all: boolean, branch?: string) => void;
}
export function ChangeScope({
	head,
	name,
	all,
	names,
	defaultName,
	open,
	loading,
	error,
	setOpen,
	select,
}: Props) {
	const [button, setButton] = useState<HTMLButtonElement | null>(null);
	const [filter, setFilter] = useState("");
	const branches = useSubmenu<"Compare against">("right-start");
	const change = (next: boolean) => {
		setOpen(next);
		branches.close();
		setFilter("");
	};
	const close = (all: boolean, branch?: string) => {
		change(false);
		select(all, branch);
	};
	const matches = [...new Set([defaultName, ...names])].filter(
		(branch): branch is string =>
			!!branch && branch.toLowerCase().includes(filter.trim().toLowerCase()),
	);
	const label = all ? name + " → " + head : "Uncommitted changes";
	return (
		<>
			<button
				type="button"
				className="flex h-7 min-w-0 items-center gap-1.5 rounded-md px-1.5 text-[13px] text-fg hover:bg-bg-hover aria-expanded:bg-bg-hover"
				title={label}
				aria-label={"Change scope: " + (all ? "All vs " : "") + label}
				ref={setButton}
				aria-haspopup="menu"
				aria-expanded={open}
				onClick={() => change(!open)}
			>
				{all ? (
					<span className="flex min-w-0 items-center gap-1.5 @max-[330px]/review:hidden">
						<span className="max-w-[38%] shrink-0 truncate">{name}</span>{" "}
						<ArrowRight size={13} className="shrink-0 text-fg-dim" />
						<span className="min-w-0 truncate">{head}</span>
					</span>
				) : (
					<span className="truncate @max-[330px]/review:hidden">{label}</span>
				)}
				<span className="truncate @min-[330px]/review:hidden">
					{all ? "All vs " + name : "Uncommitted"}
				</span>
				<ChevronDown size={14} className="shrink-0 text-fg-dim" />
			</button>
			<FloatingMenu
				open={open}
				onOpenChange={change}
				reference={button}
				label="Change scope"
				className={`${menuClass} w-[242px]`}
			>
				<div {...branches.area}>
					<button
						type="button"
						role="menuitemradio"
						aria-checked={all}
						className={optionRow}
						disabled={!name}
						onClick={() => close(true)}
					>
						<span className="shrink-0">All changes</span>
						{all && <Check size={14} className="shrink-0" />}
						<span className="ml-auto truncate text-xs text-fg-dim" title={name}>
							{name && "vs " + name}
						</span>
					</button>
					<button
						type="button"
						role="menuitemradio"
						aria-checked={!all}
						className={optionRow}
						onClick={() => close(false)}
					>
						Uncommitted changes{" "}
						{!all && <Check size={14} className="ml-auto" />}
					</button>
					<MenuSeparator />
					<button className={optionRow} {...branches.row("Compare against")}>
						<span className="shrink-0">Compare against</span>
						<span className="ml-auto truncate text-xs text-fg-dim">{name}</span>
						<ChevronRight size={14} className="shrink-0 text-fg-dim" />
					</button>
					{branches.menu(
						"Compare against",
						menuClass + " w-[275px]",
						<>
							<input
								className="h-8 w-full px-2 text-[13px]"
								placeholder="Search branches"
								aria-label="Search branches"
								spellCheck={false}
								value={filter}
								onChange={(e) => setFilter(e.target.value)}
								onKeyDown={(e) => {
									if (["Home", "End", "ArrowLeft"].includes(e.key))
										e.stopPropagation();
								}}
							/>
							<MenuSeparator />
							{error && (
								<p className="p-2 text-xs text-danger" role="alert">
									{error}
								</p>
							)}
							<div className="max-h-64 overflow-y-auto">
								{matches.map((branch) => (
									<button
										type="button"
										key={branch}
										title={branch}
										className={optionRow}
										role="menuitemradio"
										aria-checked={name === branch}
										onClick={() =>
											close(true, branch === defaultName ? "" : branch)
										}
									>
										<GitBranch size={14} className="shrink-0 text-fg-dim" />
										<span className="min-w-0 flex-1 truncate">{branch}</span>
										{name === branch && (
											<Check size={14} className="shrink-0" />
										)}
										{branch === defaultName && (
											<span className="text-xs text-fg-dim">default</span>
										)}
									</button>
								))}
								{!matches.length && (
									<p className="p-2 text-xs text-fg-muted">
										{loading ? "Loading…" : "No matching local branches"}
									</p>
								)}
							</div>
						</>,
					)}
				</div>
			</FloatingMenu>
		</>
	);
}
