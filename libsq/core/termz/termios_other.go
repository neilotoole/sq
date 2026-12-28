//go:build aix || linux || solaris || zos

package termz

import "golang.org/x/sys/unix"

const ioctlReadTermios = unix.TCGETS
