package filelock

import "os"

// Lock does nothing: a browser page has its files to itself.
func Lock(*os.File, bool) (func(), error) { return func() {}, nil }
