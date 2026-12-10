package ioz

// SetPruneBeforeRemoveHook sets a func that PruneEmptyDirTree calls just
// before it removes a dir, and returns a func that clears it.
func SetPruneBeforeRemoveHook(fn func(dir string)) (restore func()) {
	pruneBeforeRemoveHook = fn
	return func() { pruneBeforeRemoveHook = nil }
}
