//go:build !windows

package termz

import (
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// DetectBackground queries the terminal for its background color (OSC 11,
// then DA1), and classifies it as light or dark by perceived lightness (CIE
// L* of 50 or more is light). It talks to the controlling terminal
// (/dev/tty) directly, not stdin, which is often piped data.
//
// The caller decides whether detection should run at all (see the theme
// design: stdout must be a terminal, not during shell completion, and so
// on). DetectBackground itself skips the query, falling back to COLORFGBG
// and then dark, if there's no controlling terminal, sq isn't in the
// terminal's foreground process group (writing to the terminal from a
// background job raises SIGTTOU), or input is already pending on the
// terminal (typeahead would be read and lost). The terminal is restored on
// every exit path. If the user presses Ctrl-C, Ctrl-Z or Ctrl-\ while the
// terminal is in raw mode, the terminal is restored and the matching signal
// is raised.
func DetectBackground(timeout time.Duration) Background {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		bg := FallbackBackground(os.Getenv)
		bg.Skipped = "no controlling terminal"
		return bg
	}
	defer func() { _ = tty.Close() }()

	fd := int(tty.Fd())
	if pgrp, pgrpErr := unix.IoctlGetInt(fd, unix.TIOCGPGRP); pgrpErr != nil || pgrp != unix.Getpgrp() {
		bg := FallbackBackground(os.Getenv)
		bg.Skipped = "not in the terminal's foreground process group"
		return bg
	}
	if pending, pendErr := inputPending(fd); pendErr != nil || pending {
		bg := FallbackBackground(os.Getenv)
		bg.Skipped = "input is pending on the terminal"
		return bg
	}

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		bg := FallbackBackground(os.Getenv)
		bg.Skipped = "can't put the terminal in raw mode"
		bg.Err = err
		return bg
	}

	var restoreOnce sync.Once
	restore := func() {
		restoreOnce.Do(func() { _ = term.Restore(fd, oldState) })
	}
	defer restore()

	// Restore the terminal if a signal arrives during the query, then let
	// the signal take its normal course.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	done := make(chan struct{})
	defer func() {
		signal.Stop(sigs)
		close(done)
	}()
	go func() {
		select {
		case sig := <-sigs:
			restore()
			signal.Stop(sigs)
			if s, ok := sig.(syscall.Signal); ok {
				_ = syscall.Kill(os.Getpid(), s)
			}
		case <-done:
		}
	}()

	bg, interrupt := queryBackground(&unixTTY{f: tty, fd: fd}, time.Now().Add(timeout))
	if interrupt != 0 {
		restore()
		raiseForKey(interrupt)
		fb := FallbackBackground(os.Getenv)
		fb.Err = errInterrupted
		return fb
	}

	if bg.Err != nil || bg.TimedOut {
		fb := FallbackBackground(os.Getenv)
		fb.Reply, fb.Err, fb.TimedOut, fb.Latency = bg.Reply, bg.Err, bg.TimedOut, bg.Latency
		return fb
	}
	return bg
}

// raiseForKey raises the signal for an interrupt key read in raw mode.
func raiseForKey(key byte) {
	sig := syscall.SIGINT
	switch key {
	case 0x1a:
		sig = syscall.SIGTSTP
	case 0x1c:
		sig = syscall.SIGQUIT
	}
	_ = syscall.Kill(os.Getpid(), sig)
}

// inputPending returns true if input is waiting to be read on fd. It uses
// select with a zero timeout: poll doesn't work on terminal devices on
// macOS.
func inputPending(fd int) (bool, error) {
	var set unix.FdSet
	set.Set(fd)
	n, err := unix.Select(fd+1, &set, nil, nil, &unix.Timeval{})
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// unixTTY implements ttyIO for a terminal device.
type unixTTY struct {
	f  *os.File
	fd int
}

func (t *unixTTY) Write(p []byte) (int, error) {
	return t.f.Write(p)
}

// ReadUntil waits for input with select, until deadline, then reads what's
// available.
func (t *unixTTY) ReadUntil(p []byte, deadline time.Time) (int, error) {
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, nil
		}
		var set unix.FdSet
		set.Set(t.fd)
		tv := unix.NsecToTimeval(remaining.Nanoseconds())
		n, err := unix.Select(t.fd+1, &set, nil, nil, &tv)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return 0, err
		}
		if n == 0 {
			return 0, nil
		}
		return unix.Read(t.fd, p)
	}
}
