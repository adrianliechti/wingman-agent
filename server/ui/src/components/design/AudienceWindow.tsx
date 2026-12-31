import { useEffect, useRef, useState } from "react";

type Slide = { html: string; width: number; height: number };

/** A second screen never opens a chat or reads the project. It receives
 * only the current page, with its assets embedded and speaker notes removed. */
export function AudienceWindow({ id }: { id: string }) {
	const [slide, setSlide] = useState<Slide>();
	const [message, setMessage] = useState("Waiting for the presentation…");
	const [size, setSize] = useState({ width: innerWidth, height: innerHeight });
	const channel = useRef<BroadcastChannel | null>(null);
	useEffect(() => {
		const bus = new BroadcastChannel("wingman-audience-" + id);
		channel.current = bus;
		const resize = () => setSize({ width: innerWidth, height: innerHeight });
		const key = (event: KeyboardEvent) => {
			if (event.ctrlKey || event.metaKey || event.altKey || event.isComposing)
				return;
			if (
				[
					"ArrowRight",
					"ArrowLeft",
					"PageDown",
					"PageUp",
					"Home",
					"End",
					" ",
					"Escape",
				].includes(event.key)
			) {
				event.preventDefault();
				bus.postMessage({ key: event.key });
			}
		};
		window.addEventListener("resize", resize);
		window.addEventListener("keydown", key);
		// The native launcher can finish opening this window before the
		// presenter mounts. Repeat the handshake until a slide is available.
		const request = () => bus.postMessage("ready");
		const timer = window.setInterval(request, 500);
		const timeout = window.setTimeout(() => {
			clearInterval(timer);
			setMessage("The presentation is unavailable.");
		}, 12000);
		bus.onmessage = ({ data }) => {
			clearInterval(timer);
			clearTimeout(timeout);
			if (data === "end" || data === "error") {
				setSlide(undefined);
				setMessage(
					data === "end"
						? "Presentation ended"
						: "Could not display this slide.",
				);
			} else if (data?.html) setSlide(data);
		};
		request();
		return () => {
			window.removeEventListener("resize", resize);
			window.removeEventListener("keydown", key);
			clearInterval(timer);
			clearTimeout(timeout);
			bus.close();
			channel.current = null;
		};
	}, [id]);
	return (
		<main
			className="relative flex h-dvh items-center justify-center overflow-hidden bg-black text-sm text-white/70"
			aria-label="Audience window"
		>
			{slide ? (
				<button
					type="button"
					className="flex h-full w-full items-center justify-center"
					aria-label="Advance slide"
					onClick={() => channel.current?.postMessage({ key: "ArrowRight" })}
				>
					<iframe
						sandbox="allow-scripts"
						referrerPolicy="no-referrer"
						title="Audience slide"
						tabIndex={-1}
						className="pointer-events-none shrink-0 border-0 bg-white"
						srcDoc={slide.html}
						style={{
							width: slide.width,
							height: slide.height,
							colorScheme: "light",
							transform:
								"scale(" +
								Math.min(size.width / slide.width, size.height / slide.height) +
								")",
						}}
					/>
				</button>
			) : (
				<p role="status">{message}</p>
			)}
			<div className="window-titlebar absolute inset-x-0 top-0" aria-hidden />
		</main>
	);
}
