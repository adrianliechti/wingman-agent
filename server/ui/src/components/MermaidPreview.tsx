import { Loader2 } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { useColorScheme } from "../hooks/useColorScheme";
import { PanZoomCanvas } from "./PanZoomCanvas";

export function MermaidPreview({ text, path }: { text: string; path: string }) {
	const scheme = useColorScheme();
	const reactId = useId();
	const [preview, setPreview] = useState<{
		url: string;
		width: number;
		height: number;
	} | null>(null);
	const [error, setError] = useState<string | null>(null);

	const [previousInput, setPreviousInput] = useState({ text, scheme });
	if (previousInput.text !== text || previousInput.scheme !== scheme) {
		setPreviousInput({ text, scheme });
		setPreview(null);
		setError(null);
	}

	useEffect(() => {
		let active = true;
		let nextURL: string | null = null;

		void import("@mermaid-js/mermaid-max")
			.then(async ({ default: mermaid }) => {
				if (!active) return;
				const renderId = `mermaid-${reactId.replace(/[^a-zA-Z0-9_-]/g, "")}`;
				const { svg, width, height } = await mermaid.render(renderId, text, {
					config: {
						securityLevel: "strict",
						layout: "elk",
						theme: scheme === "dark" ? "redux-dark-color" : "redux-color",
					},
				});
				if (!active) return;
				nextURL = URL.createObjectURL(
					new Blob([svg], { type: "image/svg+xml;charset=utf-8" }),
				);
				setPreview({ url: nextURL, width, height });
			})
			.catch((reason: unknown) => {
				if (!active) return;
				setError(reason instanceof Error ? reason.message : String(reason));
			});

		return () => {
			active = false;
			if (nextURL) URL.revokeObjectURL(nextURL);
		};
	}, [reactId, scheme, text]);

	if (error) {
		return (
			<div
				role="alert"
				className="m-6 rounded-md border border-danger/30 bg-danger/5 p-4 text-[12px] text-danger"
			>
				Could not preview {path}: {error}
			</div>
		);
	}

	if (!preview) {
		return (
			<div className="flex h-full items-center justify-center text-fg-dim">
				<Loader2
					size={15}
					className="animate-spin"
					aria-label="Rendering diagram"
				/>
			</div>
		);
	}

	return (
		<div data-mermaid-preview className="h-full min-h-0 w-full">
			<PanZoomCanvas
				width={preview.width}
				height={preview.height}
				fitKey={preview.url}
				wheelMode="zoom-only"
			>
				<img
					src={preview.url}
					alt={`Preview of ${path}`}
					draggable={false}
					onError={() => setError(`Could not load the rendered ${path}`)}
					className="absolute top-0 left-0 max-w-none"
					style={{ width: preview.width, height: preview.height }}
				/>
			</PanZoomCanvas>
		</div>
	);
}
