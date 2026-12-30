import { useQuery } from "@tanstack/react-query";
import { missingLogin } from "../api/agents.ts";
import { queryKeys } from "../api/query.ts";

/** The sign-ins to offer for an agent that says it is signed out. */
export const useMissingLogin = (agent?: string) =>
	useQuery({
		queryKey: queryKeys.missingLogin(agent ?? ""),
		queryFn: ({ signal }) => missingLogin(agent ?? "", signal),
		enabled: !!agent,
		// The user can also sign in or out in a terminal.
		staleTime: 0,
	});
