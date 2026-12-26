//go:build !windows

package termz

import (
	"golang.org/x/sys/unix"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// EchoEnabled returns true if the terminal fd echoes what's typed.
func EchoEnabled(fd int) (bool, error) {
	tio, err := unix.IoctlGetTermios(fd, ioctlReadTermios)
	if err != nil {
		return false, errz.Err(err)
	}
	return tio.Lflag&unix.ECHO != 0, nil
}
