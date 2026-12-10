//go:build unix && !aix && !linux

package oslock

import "os"

// isCIFS reports whether f is on a Linux CIFS (SMB) mount. It's always
// false on this platform.
func isCIFS(*os.File) bool {
	return false
}
