import { createContext } from "react";
import type { TurnReview } from "../../api/turnReviews";

export const visibleFiles = 3;

export const TurnReviewsContext = createContext<{
	session: string;
	reviews: Map<string, TurnReview>;
	available: boolean;
	active: boolean;
	onOpenChanges?: (turnId: string, path?: string) => void;
}>({ session: "", reviews: new Map(), available: false, active: false });
