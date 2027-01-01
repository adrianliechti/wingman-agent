import { useQuery } from "@tanstack/react-query";
import { getGitBranches } from "../api/git";
import { queryKeys } from "../api/query";

export function useLocalBranches(enabled = true) {
	const query = useQuery({
		queryKey: queryKeys.git.branches,
		queryFn: ({ signal }) => getGitBranches(signal),
		enabled,
		staleTime: 0,
		retry: false,
	});
	const names =
		query.data?.branches
			.filter((branch) => !branch.remote)
			.map((branch) => branch.name) ?? [];
	return {
		names,
		error: query.error,
		loading: query.isFetching,
		ready: !!query.data,
	};
}
