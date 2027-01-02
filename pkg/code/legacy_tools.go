package code

import (
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// RemoveLegacyTools deletes the language servers and debuggers earlier versions installed.
func RemoveLegacyTools() error {
	root, err := layout.WingmanPath("tools")
	if err != nil {
		return err
	}
	return vfs.RemoveAll(vfs.Host, root)
}
