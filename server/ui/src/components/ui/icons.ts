import { createLucideIcon } from "lucide-react";

/** A plus over a minus in a square, which Lucide does not have. */
export const SquareDiff = createLucideIcon("square-diff", [
	["rect", { width: "18", height: "18", x: "3", y: "3", rx: "3", key: "box" }],
	["path", { d: "M12 7v6", key: "plus-v" }],
	["path", { d: "M9 10h6", key: "plus-h" }],
	["path", { d: "M9 16.5h6", key: "minus" }],
]);
