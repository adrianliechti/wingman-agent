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
