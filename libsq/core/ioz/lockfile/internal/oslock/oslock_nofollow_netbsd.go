//go:build netbsd

package oslock

import (
	"errors"

	"golang.org/x/sys/unix"
)

// isNoFollowOS reports whether err is NetBSD's error for opening a symlink
// with O_NOFOLLOW (EFTYPE).
func isNoFollowOS(err error) bool {
	return errors.Is(err, unix.EFTYPE)
}
