export interface Format {
	id: string;
	label: string;
	width: number;
	height: number;
}
export type DesignKind = "design" | "slides" | "data";

export const artboardFormats: Format[] = [
	{ id: "desktop", label: "Desktop", width: 1440, height: 900 },
	{ id: "phone", label: "Phone", width: 390, height: 844 },
	{ id: "square", label: "Square", width: 1080, height: 1080 },
	{ id: "letter", label: "Letter", width: 816, height: 1056 },
];
export const slideFormats: Format[] = [
	{ id: "01-slide", label: "Widescreen", width: 1920, height: 1080 },
	{ id: "01-slide", label: "Classic", width: 1440, height: 1080 },
];
export const dataFormats = [
	{
		id: "dashboard",
		label: "Dashboard",
		request: "Build a dashboard",
	},
	{
		id: "analysis",
		label: "Visual analysis",
		request: "Write a visual analysis that leads with the main finding",
	},
];

export const starterTokens = `:root {
	--background: #ffffff; /* tweak: Background */
	--text: #171717; /* tweak: Text */
	--accent: #171717; /* tweak: Accent */
	--radius: 8px; /* tweak: Corners, 0..32 */
	--scale: 1; /* tweak: Type size, 0.75..1.5 by 0.05 */
	--font: system-ui, sans-serif;
}
`;

export function starterPage({ label, width, height }: Format) {
	const size = Math.round(Math.min(width, height) / 8);
	const margin = Math.round(width / 12);
	return `<!doctype html>
<html lang="en">
<head>
	<meta charset="utf-8">
	<title>${label}</title>
	<meta name="artboard" content="width=${width}, height=${height}">
	<link rel="stylesheet" href="tokens.css">
	<style>
		body {
			display: flex;
			flex-direction: column;
			justify-content: center;
			align-items: flex-start;
			box-sizing: border-box;
			min-height: ${height}px;
			margin: 0;
			padding: ${margin}px;
			background: var(--background, #ffffff);
			color: var(--text, #171717);
			font-family: var(--font, system-ui, sans-serif);
			font-size: calc(${Math.round(size / 4) + 4}px * var(--scale, 1));
			line-height: 1.4;
		}
		h1 {
			margin: 0;
			font-size: calc(${size}px * var(--scale, 1));
			line-height: 1.1;
			letter-spacing: -0.02em;
		}
		p {
			margin: 0.6em 0 1.2em;
			opacity: 0.7;
		}
		a {
			padding: 0.6em 1.2em;
			border-radius: var(--radius, 8px);
			background: var(--accent, #171717);
			color: var(--background, #ffffff);
			font-weight: 600;
			text-decoration: none;
		}
	</style>
</head>
<body>
	<h1>Heading</h1>
	<p>A line of text</p>
	<a href="#">Button</a>
</body>
</html>
`;
}

/** A numbered HTML page is a common deck format for both the templates and
 * agent-written slides. Leave unnumbered website designs on the canvas. */
export function isSlideDeck(
	boards: { name: string; width: number; height: number }[],
) {
	return (
		boards.length > 0 &&
		boards.every(
			({ name, width, height }) =>
				/^\d+-/.test(name) &&
				(Math.abs(width / height - 16 / 9) < 0.01 ||
					Math.abs(width / height - 4 / 3) < 0.01),
		)
	);
}

export function starterSlide({ width, height }: Format, number: number) {
	const heading = number === 1 ? "Presentation title" : "Slide title";
	const body = number === 1 ? "Add a subtitle" : "Add your main point";
	return `<!doctype html>
<html lang="en">
<head>
	<meta charset="utf-8">
	<title>Slide ${number}</title>
	<meta name="artboard" content="width=${width}, height=${height}">
	<link rel="stylesheet" href="tokens.css">
	<style>
		body {
			box-sizing: border-box;
			margin: 0;
			min-height: ${height}px;
			padding: 8%;
			display: flex;
			flex-direction: column;
			align-items: flex-start;
			justify-content: center;
			background: var(--background, white);
			color: var(--text, #171717);
			font-family: var(--font, system-ui, sans-serif);
			line-height: 1.25;
		}
		h1 {
			margin: 0;
			font-size: calc(${Math.round(width * 0.066)}px * var(--scale, 1));
			letter-spacing: -0.04em;
			line-height: 1.1;
		}
		p {
			margin: 0.65em 0 0;
			font-size: calc(${Math.round(width * 0.031)}px * var(--scale, 1));
			opacity: 0.68;
		}
	</style>
</head>
<body>
	<h1>${heading}</h1>
	<p>${body}</p>
</body>
</html>
`;
}

export const shapeStyles = {
	Rectangle: "",
	"Rounded rectangle": "border-radius: 14%",
	Ellipse: "border-radius: 50%",
	Diamond: "clip-path: polygon(50% 0,100% 50%,50% 100%,0 50%)",
	"Right arrow":
		"clip-path: polygon(0 30%,60% 30%,60% 0,100% 50%,60% 100%,60% 70%,0 70%)",
	"Left arrow":
		"clip-path: polygon(0 50%,40% 0,40% 30%,100% 30%,100% 70%,40% 70%,40% 100%)",
	"Up arrow":
		"clip-path: polygon(50% 0,100% 40%,70% 40%,70% 100%,30% 100%,30% 40%,0 40%)",
	"Down arrow":
		"clip-path: polygon(0 60%,30% 60%,30% 0,70% 0,70% 60%,100% 60%,50% 100%)",
	Line: "clip-path: polygon(0 96%,96% 0,100% 0,100% 4%,4% 100%,0 100%)",
	Triangle: "clip-path: polygon(50% 0,100% 100%,0 100%)",
} as const;
export type Shape = keyof typeof shapeStyles;

export function shapeMarkup(
	shape: Shape,
	box: { x: number; y: number; width: number; height: number },
) {
	const style = shapeStyles[shape];
	return `<div style="position: absolute; left: ${Math.round(box.x)}px; top: ${Math.round(box.y)}px; width: ${Math.max(1, Math.round(box.width))}px; height: ${Math.max(1, Math.round(box.height))}px; background: #d4d4d4${style ? "; " + style : ""}"></div>`;
}

/** A small, editable table using regular HTML cells and the page's text color. */
export function tableMarkup({
	width,
	height,
}: {
	width: number;
	height: number;
}) {
	const font = Math.max(12, Math.round(Math.min(width, height) / 40));
	const rows = Array.from({ length: 3 }, (_, row) => {
		const cell = row ? "td" : "th";
		const cells = Array.from(
			{ length: 3 },
			(_, col) =>
				`<${cell} style="padding: 0.5em; border: 1px solid #9999; text-align: left">${row ? "Value" : "Column " + (col + 1)}</${cell}>`,
		);
		return `<tr>${cells.join("")}</tr>`;
	});
	return `<table style="position: absolute; left: 15%; top: ${Math.round(height * 0.4)}px; width: 70%; background: var(--background, white); border-collapse: collapse; font-size: ${font}px"><thead>${rows[0]}</thead><tbody>${rows.slice(1).join("")}</tbody></table>`;
}
