package termz

import (
	"golang.org/x/sys/windows"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// EchoEnabled returns true if the console input handle fd echoes what's typed.
func EchoEnabled(fd int) (bool, error) {
	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(fd), &mode); err != nil {
		return false, errz.Err(err)
	}
	return mode&windows.ENABLE_ECHO_INPUT != 0, nil
}
