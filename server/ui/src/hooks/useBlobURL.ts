import { useMemo, useSyncExternalStore } from "react";

// An object URL lives only while the component displays these bytes.
export function useBlobURL(blob?: Blob) {
	const resource = useMemo(() => {
		let url: string | undefined;
		return {
			get: () => url,
			subscribe(notify: () => void) {
				if (!blob) return () => {};
				const src = URL.createObjectURL(blob);
				url = src;
				notify();
				return () => {
					URL.revokeObjectURL(src);
					url = undefined;
				};
			},
		};
	}, [blob]);
	return useSyncExternalStore(resource.subscribe, resource.get);
}
