import type { ServerMessage } from "../types/protocol";
import type { TabDisposition } from "../types/tabs";
import type { WorkspaceEditEnvelope } from "../workspaceEdit";
import { FileTree } from "./FileTree";
import { SearchPanel } from "./SearchPanel";

interface Props {
	currentPath?: string;
	searching: boolean;
	searchFocusKey: number;
	onCloseSearch: () => void;
	onFileSelect: (path: string, disposition?: TabDisposition) => void;
	onFileMove: (from: string, to: string) => void;
	onOpenSearchResult: (
		path: string,
		line: number,
		column: number,
		disposition?: TabDisposition,
	) => void;
	onApplyWorkspaceEdit: (
		envelope: WorkspaceEditEnvelope,
		label: string,
	) => Promise<boolean>;
	platform?: string;
	subscribe?: (handler: (message: ServerMessage) => void) => () => void;
}

export function WorkspaceFilesPanel({
	currentPath,
	searching,
	searchFocusKey,
	onCloseSearch,
	onFileSelect,
	onFileMove,
	onOpenSearchResult,
	onApplyWorkspaceEdit,
	platform,
	subscribe,
}: Props) {
	return (
		<div className="flex h-full min-h-0 flex-col overflow-hidden">
			<div className={searching ? "hidden" : "flex min-h-0 flex-1 flex-col"}>
				<FileTree
					currentPath={currentPath}
					onFileSelect={onFileSelect}
					onFileMove={onFileMove}
					platform={platform}
				/>
			</div>
			<div className={searching ? "min-h-0 flex-1" : "hidden"}>
				<SearchPanel
					active={searching}
					focusKey={searchFocusKey}
					onClose={onCloseSearch}
					onOpenFile={onOpenSearchResult}
					onApplyWorkspaceEdit={onApplyWorkspaceEdit}
					subscribe={subscribe}
				/>
			</div>
		</div>
	);
}
