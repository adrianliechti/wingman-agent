//go:build !unix && !windows && !js

package vfs

import (
	"errors"
	"os"
)

// ReadFlags open a file to read it.
const ReadFlags = os.O_RDONLY

// Directory pruning is optional on hosts without a rooted directory-only removal.
func removeEmptyDir(_ *os.File, _ string) error { return errors.ErrUnsupported }
