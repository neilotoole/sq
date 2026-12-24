//go:build unix && !aix && !netbsd

package oslock

// isNoFollowOS reports whether err is this OS's own error for opening a
// symlink with O_NOFOLLOW, beyond ELOOP and EMLINK. There is none here.
func isNoFollowOS(error) bool {
	return false
}
