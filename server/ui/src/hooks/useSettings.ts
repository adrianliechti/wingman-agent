import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo } from "react";
import { patchSettings, settingsQuery } from "../api/settings.ts";
import { useToast } from "../components/ui/Feedback.tsx";
import { errorText } from "../utils/errorText.ts";

/** A feature owns one key and supplies its defaults when reading. Save just
 * the fields that changed, using null to forget an override. */
export function useSettings<T>(key: string, parse: (saved: unknown) => T) {
	const queries = useQueryClient();
	const toast = useToast();
	const { data, isPending } = useQuery(settingsQuery);
	const saved = data?.[key];
	const value = useMemo(() => parse(saved), [parse, saved]);
	const { mutate: save } = useMutation({
		// Preserve the order of quick changes even across menu remounts.
		scope: { id: "settings" },
		mutationFn: (patch: unknown) => patchSettings({ [key]: patch }),
		onSuccess: (updated) => {
			queries.setQueryData(settingsQuery.queryKey, updated);
		},
		onError: (error) =>
			toast({
				title: "Could not save settings",
				description: errorText(error),
				tone: "error",
			}),
	});
	return { value, save, isPending };
}
