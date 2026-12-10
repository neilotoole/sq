package ioz

import "os"

// SetPruneRemoveFn sets the func that PruneEmptyDirTree uses to remove a dir,
// and returns a func that restores the default.
func SetPruneRemoveFn(fn func(dir string) error) (restore func()) {
	pruneRemoveFn = fn
	return func() { pruneRemoveFn = os.Remove }
}
