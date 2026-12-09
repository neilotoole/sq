package lockfile

// SetAfterOpenHook sets a func that acquire calls after opening the lock file
// and before locking it, and returns a func that clears it.
func SetAfterOpenHook(fn func()) (restore func()) {
	afterOpenHook = fn
	return func() { afterOpenHook = nil }
}
