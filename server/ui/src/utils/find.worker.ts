import { findInFile } from "./findInFile";
import type { FileSearch } from "../api/search";

self.onmessage = ({
	data,
}: MessageEvent<{ content: string; find: FileSearch }>) => {
	self.postMessage(findInFile(data.content, data.find));
};
