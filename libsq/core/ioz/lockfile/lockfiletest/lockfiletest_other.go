//go:build !windows

package lockfiletest

// isRemovingOpen reports whether err, from opening a lock file, can mean that
// a releasing holder is removing the file. Elsewhere than Windows, no open
// error means that.
func isRemovingOpen(error) bool {
	return false
}
