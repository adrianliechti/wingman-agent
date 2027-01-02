// The part of node:zlib that the shell uses for gzip, gunzip and zcat.

import { gunzipSync as gunzip, gzipSync as gzip } from "fflate";

export const constants = { Z_BEST_SPEED: 1, Z_BEST_COMPRESSION: 9, Z_DEFAULT_COMPRESSION: -1 };

export const gzipSync = (data, { level = -1 } = {}) => gzip(data, { level: level < 0 ? 6 : level });

export function gunzipSync(data, { maxOutputLength = Infinity } = {}) {
	const result = gunzip(data);
	if (result.length > maxOutputLength) {
		throw Object.assign(new RangeError("output is too large"), { code: "ERR_BUFFER_TOO_LARGE" });
	}
	return result;
}
