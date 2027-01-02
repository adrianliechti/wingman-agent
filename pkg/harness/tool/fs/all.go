package fs

import (
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type Options struct {
	// AllowedReadRoots confines reads to the workspace and these roots; empty allows ordinary local files outside the workspace.
	AllowedReadRoots []string
	// AllowedWriteRoots are writable besides the workspace; empty means the workspace only.
	AllowedWriteRoots []string
	Freshness         *Freshness

	// MaxReadFileBytes switches larger files to bounded streaming reads.
	// Zero uses MaxReadFileBytes; a negative value loads files without a size limit.
	MaxReadFileBytes int64
}

func Tools(root *vfs.Root, opts *Options) []tool.Tool {
	if opts == nil {
		opts = &Options{}
	}
	return []tool.Tool{
		readTool(root, opts.Freshness, opts.MaxReadFileBytes, opts.AllowedReadRoots, opts.AllowedWriteRoots),
		batchEditTool(root, opts.Freshness, opts.AllowedWriteRoots...),
		deleteTool(root, opts.Freshness, opts.AllowedWriteRoots...),
		GrepTool(root, opts.AllowedReadRoots...),
		GlobTool(root, opts.AllowedReadRoots...),
	}
}
