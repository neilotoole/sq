package tu

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const (
	ioctlReadTermios  = unix.TCGETS
	ioctlWriteTermios = unix.TCSETS
)

// ptyName unlocks the terminal of the pseudo-terminal master ptmx, and returns
// its path.
func ptyName(ptmx *os.File) (string, error) {
	fd := int(ptmx.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return "", errz.Err(err)
	}
	n, err := unix.IoctlGetUint32(fd, unix.TIOCGPTN)
	if err != nil {
		return "", errz.Err(err)
	}
	return fmt.Sprintf("/dev/pts/%d", n), nil
}
