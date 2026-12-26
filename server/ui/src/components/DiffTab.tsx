import { SingleDiff } from "./ChangeDiff";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useEffectEvent, useRef } from "react";
import { listDiffs } from "../api/diffs";
import { queryKeys } from "../api/query";
import type { DiffLayer } from "../types/protocol";

interface Props {
	path: string;
	layer?: DiffLayer;
	onDeleted?: () => void;
}

export function DiffTab({ path, layer, onDeleted }: Props) {
	const query = useQuery({
		queryKey: queryKeys.diffs.list(layer, path),
		queryFn: ({ signal }) => listDiffs({ layer, path, signal }),
	});
	const diff = query.data?.find((entry) => entry.path === path) ?? null;
	const loading = query.isPending;
	const error = query.error ? String(query.error) : null;

	const handleDeleted = useEffectEvent(() => onDeleted?.());
	const hadDiffRef = useRef(false);

	useEffect(() => {
		hadDiffRef.current = false;
	}, [layer, path]);

	useEffect(() => {
		if (diff) {
			hadDiffRef.current = true;
		} else if (query.data && hadDiffRef.current && !query.isFetching) {
			handleDeleted();
		}
	}, [diff, query.data, query.isFetching]);

	if (loading) {
		return (
			<div className="h-full flex items-center justify-center text-fg-dim text-[12px]">
				Loading…
			</div>
		);
	}
	if (error) {
		return (
			<div className="h-full flex items-center justify-center text-danger text-[12px]">
				{error}
			</div>
		);
	}
	if (!diff) {
		return (
			<div className="h-full flex items-center justify-center text-fg-dim text-[12px]">
				No changes for {path}
			</div>
		);
	}

	return <SingleDiff file={diff} source={layer ?? "working tree"} />;
}
