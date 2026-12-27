import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { barY, cell, defineChart } from "@tanstack/charts";
import { Chart } from "@tanstack/charts/react";
import { scaleBand } from "@tanstack/charts/scales/band";
import { scaleLinear } from "@tanstack/charts/scales/linear";
import { scaleOrdinal } from "@tanstack/charts/scales/ordinal";
import { tooltip } from "@tanstack/charts/tooltip";
import {
	type UsageRow,
	formatTokens,
	dayKey,
	addDays,
} from "../../utils/usage";
import { useColorScheme } from "../../hooks/useColorScheme";

// Adapted from Wingman Desktop's usage calendar and daily model charts.

/* Colors, validated for color vision deficiencies against the card surface
   (#f5f5f5 light, #141414 dark). The calendar is one sequential blue ramp
   with an empty step; the models take the first categorical slots in a fixed
   order and the rest fold into a gray "Other". */
const heat = {
	light: ["#e2e2e2", "#b6d5f8", "#6aabf1", "#257de0", "#1757ac"],
	dark: ["#262626", "#0e3d7e", "#1b64be", "#338ced", "#84b9f3"],
};
const series = {
	light: ["#257de0", "#f47230", "#00b894", "#f2a600"],
	dark: ["#338ced", "#e76624", "#00a888", "#d28e05"],
};
const other = { light: "#a3a3a3", dark: "#5c5c5c" };

const otherLabel = "Other";

function useWidth(ref: RefObject<HTMLElement | null>) {
	const [width, setWidth] = useState(0);
	useEffect(() => {
		const el = ref.current;
		if (!el) return;
		const observer = new ResizeObserver(([entry]) =>
			setWidth(Math.floor(entry.contentRect.width)),
		);
		observer.observe(el);
		return () => observer.disconnect();
	}, [ref]);
	return width;
}

/** The locale's first day of the week, 0 for Sunday as Date.getDay counts. */
function firstWeekday(): number {
	try {
		const locale = new Intl.Locale(navigator.language) as Intl.Locale & {
			getWeekInfo?: () => { firstDay: number };
			weekInfo?: { firstDay: number };
		};
		const info = locale.getWeekInfo?.() ?? locale.weekInfo;
		if (info) return info.firstDay % 7;
	} catch {
		// Older engines: fall through.
	}
	return 1;
}

const dayFormat = new Intl.DateTimeFormat(undefined, {
	weekday: "short",
	day: "numeric",
	month: "short",
});
const shortDate = new Intl.DateTimeFormat(undefined, {
	day: "numeric",
	month: "short",
});
const monthFormat = new Intl.DateTimeFormat(undefined, { month: "short" });
const weekdayFormat = new Intl.DateTimeFormat(undefined, { weekday: "short" });

function plural(n: number, word: string) {
	return `${n.toLocaleString()} ${word}${n === 1 ? "" : "s"}`;
}

interface Day {
	key: string;
	date: Date;
	week: number;
	row: number;
	tokens: number;
	requests: number;
	level: number;
}

/** Days of the last `weeks` weeks, a column per week, with usage levels:
 * nothing, then the quartiles of the days that had any. */
function calendar(rows: UsageRow[], weeks: number, first: number, today: Date) {
	const byDay = new Map<string, { tokens: number; requests: number }>();
	for (const r of rows) {
		const d = byDay.get(r.date) ?? { tokens: 0, requests: 0 };
		d.tokens += r.input_tokens + r.output_tokens;
		d.requests += r.requests;
		byDay.set(r.date, d);
	}

	const start = addDays(
		today,
		-((today.getDay() - first + 7) % 7) - (weeks - 1) * 7,
	);

	const days: Day[] = [];
	for (let i = 0; ; i++) {
		const date = addDays(start, i);
		if (date > today) break;
		const key = dayKey(date);
		const u = byDay.get(key);
		days.push({
			key,
			date,
			week: Math.floor(i / 7),
			row: i % 7,
			tokens: u?.tokens ?? 0,
			requests: u?.requests ?? 0,
			level: 0,
		});
	}

	const used = days
		.map((d) => d.tokens)
		.filter((t) => t > 0)
		.sort((a, b) => a - b);
	const q = (p: number) =>
		used[Math.min(used.length - 1, Math.floor(p * used.length))];
	const cuts = used.length ? [q(0.25), q(0.5), q(0.75)] : [];
	for (const d of days) {
		if (d.tokens > 0) d.level = 1 + cuts.filter((c) => d.tokens > c).length;
		else if (d.requests > 0) d.level = 1;
	}

	// A month is named over the first week that starts in it.
	const months = new Map<number, string>();
	for (let w = 1; w < weeks; w++) {
		const d = addDays(start, w * 7);
		if (d.getMonth() !== addDays(d, -7).getMonth())
			months.set(w, monthFormat.format(d));
	}
	const firstLabel = Math.min(...months.keys());
	if (!(firstLabel < 3)) months.set(0, monthFormat.format(start));

	return { days, months };
}

const labelWidth = 30;
const axisHeight = 18;

/** A year of daily tokens as a calendar: a column per week, darker for more. */
export function UsageCalendar({
	rows,
	today,
	unit,
}: {
	rows: UsageRow[];
	today: Date;
	unit: "request" | "turn";
}) {
	const box = useRef<HTMLDivElement>(null);
	const width = useWidth(box);
	const dark = useColorScheme() === "dark";

	// Square cells between 11 and 15 pixels; a narrow window shows fewer weeks.
	const weeks = Math.max(
		1,
		Math.min(53, Math.floor((width - labelWidth) / 11)),
	);
	const pitch = Math.min(15, (width - labelWidth) / weeks);
	const first = useMemo(() => firstWeekday(), []);

	const { days, months } = useMemo(
		() => calendar(rows, weeks, first, today),
		[rows, weeks, first, today],
	);

	const definition = useMemo(() => {
		const colors = dark ? heat.dark : heat.light;
		const weekdayRows = [0, 1, 2, 3, 4, 5, 6].filter((r) =>
			[1, 3, 5].includes((first + r) % 7),
		);
		const weekdayName = (r: number) =>
			weekdayFormat.format(addDays(new Date(2024, 0, 7), (first + r) % 7));

		return defineChart({
			marks: [
				cell(days, {
					x: "week",
					y: "row",
					color: "level",
					key: "key",
					inset: 1.5,
					radius: 2,
					states: [
						{
							when: { focus: "primary" },
							style: { stroke: dark ? "#e6e6e6" : "#171717", strokeWidth: 1.5 },
						},
					],
				}),
			],
			scales: {
				x: {
					scale: scaleBand<number>()
						.domain(Array.from({ length: weeks }, (_, i) => i))
						.padding(0),
					side: "top",
					axis: {
						line: false,
						ticks: {
							values: [...months.keys()],
							size: 0,
							padding: 4,
							format: (w) => months.get(w) ?? "",
						},
						tickLabels: { anchor: "start", dx: -pitch / 2 + 1.5, fontSize: 10 },
					},
				},
				y: {
					scale: scaleBand<number>().domain([0, 1, 2, 3, 4, 5, 6]).padding(0),
					axis: {
						line: false,
						ticks: {
							values: weekdayRows,
							size: 0,
							padding: 6,
							format: weekdayName,
						},
						tickLabels: { fontSize: 10 },
					},
				},
			},
			color: { scale: scaleOrdinal([0, 1, 2, 3, 4], colors) },
			margin: { top: axisHeight, left: labelWidth, right: 0, bottom: 0 },
			focusRing: false,
			tooltip: {
				use: tooltip,
				sticky: false,
				format: (p) => {
					const d = p.datum;
					const usage = d.requests
						? `${formatTokens(d.tokens)} tokens · ${plural(d.requests, unit)}`
						: `No ${unit}s`;
					return `${dayFormat.format(d.date)}\n${usage}`;
				},
			},
		});
	}, [days, months, weeks, pitch, first, dark, unit]);

	const total = days.reduce(
		(t, d) => ({
			tokens: t.tokens + d.tokens,
			requests: t.requests + d.requests,
		}),
		{
			tokens: 0,
			requests: 0,
		},
	);
	const since = days[0]?.date;
	const colors = dark ? heat.dark : heat.light;

	return (
		<div className="flex min-w-0 flex-col gap-2">
			<div className="flex flex-wrap items-baseline justify-between gap-2 text-xs">
				<span className="text-fg-muted">
					<span className="font-semibold text-fg tabular-nums">
						{formatTokens(total.tokens)}
					</span>{" "}
					tokens, {plural(total.requests, unit)}
					{since && (
						<span className="text-fg-dim">
							{" "}
							since {shortDate.format(since)}
						</span>
					)}
				</span>
				<span
					className="flex items-center gap-1 text-[11px] text-fg-dim"
					aria-hidden
				>
					Less
					{colors.map((c) => (
						<span
							key={c}
							className="size-2.5 rounded-[2px]"
							style={{ background: c }}
						/>
					))}
					More
				</span>
			</div>
			<div ref={box} className="usage-chart">
				{width > 0 && (
					<Chart
						definition={definition}
						width={labelWidth + weeks * pitch}
						height={axisHeight + 7 * pitch}
						ariaLabel={`Daily tokens over the last ${weeks} weeks`}
					/>
				)}
			</div>
		</div>
	);
}

interface Bar {
	key: string;
	day: string;
	model: string;
	tokens: number;
	requests: number;
}

/** Daily tokens of the last `days` days, stacked by model: the busiest models
 * by name, the rest summed up. */
export function DailyTokens({
	rows,
	today,
	days: count,
}: {
	rows: UsageRow[];
	today: Date;
	days: number;
}) {
	const dark = useColorScheme() === "dark";

	const { bars, days, models, totals } = useMemo(() => {
		const days = Array.from({ length: count }, (_, i) =>
			dayKey(addDays(today, i - count + 1)),
		);
		const inRange = rows.filter(
			(r) => r.date >= days[0] && r.date <= days[count - 1],
		);

		const perModel = new Map<string, number>();
		for (const r of inRange)
			perModel.set(
				r.model,
				(perModel.get(r.model) ?? 0) + r.input_tokens + r.output_tokens,
			);
		const ranked = [...perModel.entries()]
			.sort((a, b) => b[1] - a[1])
			.map(([m]) => m);
		const named =
			ranked.length <= series.light.length
				? ranked
				: ranked.slice(0, series.light.length - 1);
		const models =
			ranked.length > named.length ? [...named, otherLabel] : named;
		const label = (m: string) => (named.includes(m) ? m : otherLabel);

		const byKey = new Map<string, Bar>();
		const totals = new Map<string, number>();
		for (const r of inRange) {
			const model = label(r.model);
			const key = `${r.date}/${model}`;
			const bar = byKey.get(key) ?? {
				key,
				day: r.date,
				model,
				tokens: 0,
				requests: 0,
			};
			bar.tokens += r.input_tokens + r.output_tokens;
			bar.requests += r.requests;
			byKey.set(key, bar);
			totals.set(
				model,
				(totals.get(model) ?? 0) + r.input_tokens + r.output_tokens,
			);
		}

		return {
			bars: [...byKey.values()].filter((b) => b.tokens > 0),
			days,
			models,
			totals,
		};
	}, [rows, count, today]);

	const colors = useMemo(() => {
		const palette = dark ? series.dark : series.light;
		return models.map((m, i) =>
			m === otherLabel ? (dark ? other.dark : other.light) : palette[i],
		);
	}, [models, dark]);

	const definition = useMemo(
		() =>
			defineChart({
				marks: [
					barY(bars, {
						x: "day",
						y: "tokens",
						color: "model",
						key: "key",
						inset: 1,
						radius: { end: 3 },
						states: [
							{
								when: { focus: "unmatched" },
								style: { opacity: 0.4 },
								transition: { type: "tween", duration: 120 },
							},
						],
					}),
				],
				scales: {
					x: {
						scale: scaleBand<string>().domain(days).padding(0.25),
						axis: {
							line: false,
							ticks: {
								values: days.filter((_, i) => (count - 1 - i) % 7 === 0),
								size: 0,
								format: (d) => shortDate.format(new Date(`${d}T00:00`)),
							},
							tickLabels: { fontSize: 10 },
						},
					},
					y: {
						scale: scaleLinear,
						nice: true,
						grid: { strokeOpacity: 0.12 },
						axis: {
							line: false,
							ticks: { count: 3, size: 0, format: (v) => formatTokens(v) },
							tickLabels: { fontSize: 10 },
						},
					},
				},
				color: { scale: scaleOrdinal(models, colors) },
				focus: "group-x",
				focusRing: false,
				tooltip: {
					use: tooltip,
					sticky: false,
					formatGroup: (points) => {
						const day = points[0]?.datum.day;
						const lines = [...points]
							.sort(
								(a, b) =>
									models.indexOf(a.datum.model) - models.indexOf(b.datum.model),
							)
							.map((p) => `${p.datum.model}  ${formatTokens(p.datum.tokens)}`);
						return [
							day ? dayFormat.format(new Date(`${day}T00:00`)) : "",
							...lines,
						].join("\n");
					},
				},
			}),
		[bars, days, count, models, colors],
	);

	if (bars.length === 0) {
		return (
			<div className="flex h-24 items-center justify-center text-xs text-fg-dim">
				No tokens in the last {count} days
			</div>
		);
	}

	return (
		<div className="flex min-w-0 flex-col gap-2">
			<div className="usage-chart">
				<Chart
					definition={definition}
					height={150}
					ariaLabel={`Daily tokens per model over the last ${count} days`}
				/>
			</div>
			<ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
				{models.map((m, i) => (
					<li key={m} className="flex min-w-0 items-center gap-1.5">
						<span
							className="size-2.5 shrink-0 rounded-[2px]"
							style={{ background: colors[i] }}
						/>
						<span className="truncate" title={m}>
							{m}
						</span>
						<span className="tabular-nums text-fg-dim">
							{formatTokens(totals.get(m) ?? 0)}
						</span>
					</li>
				))}
			</ul>
		</div>
	);
}
