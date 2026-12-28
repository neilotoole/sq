package tu

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const (
	ioctlReadTermios  = unix.TIOCGETA
	ioctlWriteTermios = unix.TIOCSETA
)

// ptyName unlocks the terminal of the pseudo-terminal master ptmx, and returns
// its path.
func ptyName(ptmx *os.File) (string, error) {
	fd := int(ptmx.Fd())
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		return "", errz.Err(err)
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		return "", errz.Err(err)
	}
	// The master and its terminal have the same minor device number.
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return "", errz.Err(err)
	}
	return fmt.Sprintf("/dev/ttys%03d", unix.Minor(uint64(st.Rdev))), nil //nolint:gosec
}
