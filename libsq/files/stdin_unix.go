//go:build unix && !aix

package files

import (
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// prepareStdin lets Close interrupt a blocked Read on an inherited pipe
// where supported. Go registers os.Pipe with its poller, but a shell
// usually passes stdin as a blocking descriptor which bypasses the poller.
func prepareStdin(f *os.File) (*os.File, func() error, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, nil, errz.Err(err)
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		return f, f.Close, nil
	}

	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		// Go keeps named FIFOs off kqueue because closing the last writer
		// may not signal EOF (go.dev/issue/24164). NewFile on a nonblocking
		// descriptor bypasses that safeguard. Only register anonymous
		// pipes, for which Darwin's pipe_stat leaves both device and link
		// count zero. An unlinked FIFO still has a filesystem device.
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Dev != 0 || st.Nlink != 0 {
			// As before gh1486, interrupting a blocking FIFO read after a
			// database write failure may have to wait for input or EOF.
			return f, f.Close, nil
		}
	}

	// Inspect the descriptor via SyscallConn. Calling Fd on an os.Pipe
	// would itself switch the pipe to blocking mode.
	rc, err := f.SyscallConn()
	if err != nil {
		return nil, nil, errz.Err(err)
	}
	fd := -1
	var opErr error
	if err = rc.Control(func(orig uintptr) {
		var flags int
		flags, opErr = unix.FcntlInt(orig, unix.F_GETFL, 0)
		if opErr == nil && flags&unix.O_NONBLOCK == 0 {
			fd, opErr = unix.FcntlInt(orig, unix.F_DUPFD_CLOEXEC, 0)
		}
	}); err != nil {
		return nil, nil, errz.Err(err)
	}
	if opErr != nil {
		return nil, nil, errz.Err(opErr)
	}
	if fd < 0 {
		return f, f.Close, nil
	}

	// NewFile registers a nonblocking descriptor with the poller. Give
	// it a separate descriptor so each os.File owns the one it closes.
	if err = unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, nil, errz.Err(err)
	}
	in := os.NewFile(uintptr(fd), f.Name())
	return in, func() error {
		// O_NONBLOCK is shared with the original descriptor and any
		// copies still held by the parent process.
		closeErr := in.Close()
		restoreErr := unix.SetNonblock(int(f.Fd()), false)
		return errz.Combine(errz.Err(closeErr), errz.Err(restoreErr), errz.Err(f.Close()))
	}, nil
}
