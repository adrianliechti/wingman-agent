import { useEffect, useEffectEvent, useState } from "react";

/** Covers its container while something it accepts is dragged over the page, so
 * that an embedded document cannot take the drop instead.
 */
export function FileDropZone({
	label,
	accepts,
	onDrop,
}: {
	label: string;
	accepts: (data: DataTransfer) => boolean;
	onDrop: (data: DataTransfer) => void;
}) {
	const [active, setActive] = useState(false);
	const [over, setOver] = useState(false);
	const accepted = useEffectEvent(
		(event: DragEvent) => !!event.dataTransfer && accepts(event.dataTransfer),
	);
	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		const end = () => {
			clearTimeout(timer);
			setActive(false);
			setOver(false);
		};
		// Not every canceled drag says so; one that goes on repeats this event.
		const track = (event: DragEvent) => {
			if (!accepted(event)) return;
			clearTimeout(timer);
			timer = setTimeout(end, 1000);
			setActive(true);
		};
		// WebKit can report the end just before the drop.
		const endSoon = () => {
			clearTimeout(timer);
			timer = setTimeout(end, 200);
		};
		const leave = (event: DragEvent) => {
			if (!event.relatedTarget) endSoon();
		};
		window.addEventListener("dragover", track);
		window.addEventListener("dragleave", leave);
		window.addEventListener("drop", end);
		window.addEventListener("dragend", endSoon);
		return () => {
			clearTimeout(timer);
			window.removeEventListener("dragover", track);
			window.removeEventListener("dragleave", leave);
			window.removeEventListener("drop", end);
			window.removeEventListener("dragend", endSoon);
		};
	}, []);
	if (!active) return null;
	return (
		<div
			className="absolute inset-0 z-30 p-2"
			onDragEnter={() => setOver(true)}
			onDragLeave={() => setOver(false)}
			onDragOver={(event) => {
				event.preventDefault();
				event.dataTransfer.dropEffect = "copy";
				setOver(true);
			}}
			onDrop={(event) => {
				event.preventDefault();
				onDrop(event.dataTransfer);
			}}
		>
			{over && (
				<div className="pointer-events-none flex h-full items-center justify-center rounded-lg border-2 border-dashed border-accent bg-accent/5">
					<span className="rounded bg-bg/80 px-3 py-1 text-[12px] text-fg-muted">
						{label}
					</span>
				</div>
			)}
		</div>
	);
}
