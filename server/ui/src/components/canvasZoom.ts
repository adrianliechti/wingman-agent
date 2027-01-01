import { createContext } from "react";

type CanvasZoom = {
	scale: number;
	zoomBy: (factor: number) => void;
	fit: () => void;
};

export const CanvasZoomContext = createContext<CanvasZoom | null>(null);
